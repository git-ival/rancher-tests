// Command tag-diff writes diff-facts/v1: a deterministic, structured diff of two
// rancher/rancher tags by commit, file, component, exported Go symbol and dependency.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const defaultComponentMap = "validation/pipeline/releaseqa/components/rancher-paths.yaml"

type Ref struct {
	Repo string `json:"repo,omitempty"`
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
}

type Provenance struct {
	Schema   string `json:"schema"`
	Producer struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"producer"`
	Sources []Ref `json:"sources"`
	Inputs  []struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
	} `json:"inputs"`
	Model     any    `json:"model"`
	CreatedAt string `json:"created_at"`
}

type Component struct {
	ID         string   `json:"id"`
	Files      int      `json:"files"`
	Additions  int      `json:"additions"`
	Deletions  int      `json:"deletions"`
	HighSignal []string `json:"high_signal"`
}

type Summary struct {
	Commits              int     `json:"commits"`
	Files                int     `json:"files"`
	Additions            int     `json:"additions"`
	Deletions            int     `json:"deletions"`
	UnclassifiedLinesPct float64 `json:"unclassified_lines_pct"`
}

type Facts struct {
	Provenance   Provenance   `json:"provenance"`
	Repo         string       `json:"repo"`
	Base         Ref          `json:"base"`
	Head         Ref          `json:"head"`
	Commits      []Commit     `json:"commits"`
	Files        []File       `json:"files"`
	Symbols      []Symbol     `json:"symbols"`
	Dependencies []Dependency `json:"dependencies"`
	Components   []Component  `json:"components"`
	Summary      Summary      `json:"summary"`
}

func main() {
	repo := flag.String("repo", "", "path to a rancher/rancher clone (read only)")
	base := flag.String("base", "", "base tag")
	head := flag.String("head", "", "head tag")
	out := flag.String("out", "", "output file for diff-facts JSON")
	compMap := flag.String("component-map", "", "component path map (default: "+defaultComponentMap+" in this checkout)")
	flag.Parse()
	if *repo == "" || *base == "" || *head == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	start := time.Now()
	toplevel, _ := git(".", "rev-parse", "--show-toplevel")
	toplevel = strings.TrimSpace(toplevel)
	if *compMap == "" {
		*compMap = filepath.Join(toplevel, defaultComponentMap)
	}
	facts, err := build(*repo, *base, *head, *compMap, producerVersion(toplevel))
	if err == nil {
		err = writeJSON(*out, facts)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "tag-diff:", err)
		os.Exit(1)
	}
	s := facts.Summary
	fmt.Fprintf(os.Stderr, "tag-diff: %s..%s: %d commits, %d files, +%d -%d, %d symbols, %d deps, unclassified %.2f%% (%s)\n",
		*base, *head, s.Commits, s.Files, s.Additions, s.Deletions, len(facts.Symbols), len(facts.Dependencies), s.UnclassifiedLinesPct, time.Since(start).Round(time.Millisecond))
}

func producerVersion(toplevel string) string {
	if toplevel == "" {
		return "dev"
	}
	sha, err := git(toplevel, "rev-parse", "HEAD")
	if err != nil {
		return "dev"
	}
	return strings.TrimSpace(sha)
}

func writeJSON(file string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(b, '\n'), 0o644)
}

func createdAt() (string, error) {
	if s := os.Getenv("SOURCE_DATE_EPOCH"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return "", fmt.Errorf("SOURCE_DATE_EPOCH: %w", err)
		}
		return time.Unix(n, 0).UTC().Format(time.RFC3339), nil
	}
	return time.Now().UTC().Format(time.RFC3339), nil
}

func resolve(repo, ref string) (string, error) {
	sha, err := git(repo, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	return strings.TrimSpace(sha), err
}

// show returns a file at a commit, or "" when path is empty.
func show(repo, sha, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	return git(repo, "show", sha+":"+path)
}

func build(repo, baseRef, headRef, compMap, version string) (*Facts, error) {
	rules, mapData, err := loadComponentMap(compMap)
	if err != nil {
		return nil, err
	}
	baseSHA, err := resolve(repo, baseRef)
	if err != nil {
		return nil, err
	}
	headSHA, err := resolve(repo, headRef)
	if err != nil {
		return nil, err
	}
	if _, err := git(repo, "merge-base", "--is-ancestor", baseSHA, headSHA); err != nil {
		fmt.Fprintf(os.Stderr, "tag-diff: note: %s is not an ancestor of %s; commits are those in %s not in %s (from their merge-base), files are the tree diff\n", baseRef, headRef, headRef, baseRef)
	}
	created, err := createdAt()
	if err != nil {
		return nil, err
	}

	f := &Facts{
		Repo:         "rancher/rancher",
		Base:         Ref{Ref: baseRef, SHA: baseSHA},
		Head:         Ref{Ref: headRef, SHA: headSHA},
		Symbols:      []Symbol{},
		Dependencies: []Dependency{},
		Components:   []Component{},
	}
	p := &f.Provenance
	p.Schema = "diff-facts/v1"
	p.Producer.Name, p.Producer.Version = "tag-diff", version
	p.Sources = []Ref{{Repo: f.Repo, Ref: baseRef, SHA: baseSHA}, {Repo: f.Repo, Ref: headRef, SHA: headSHA}}
	sum := sha256.Sum256(mapData)
	p.Inputs = append(p.Inputs, struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
	}{filepath.Base(compMap), hex.EncodeToString(sum[:])})
	p.CreatedAt = created

	if f.Commits, err = listCommits(repo, baseSHA, headSHA); err != nil {
		return nil, err
	}
	order := map[string]int{}
	for i, c := range f.Commits {
		order[c.SHA] = i
	}
	touched, err := fileCommits(repo, baseSHA, headSHA, order)
	if err != nil {
		return nil, err
	}
	if f.Files, err = diffFiles(repo, baseSHA, headSHA); err != nil {
		return nil, err
	}

	for i := range f.Files {
		file := &f.Files[i]
		file.Component = classify(rules, file.Path)
		file.HighSignal = highSignal(file.Path)
		file.Generated = matchAny(generatedPaths, file.Path)
		file.Commits = append([]string{}, touched[file.Path]...)
		if file.OldPath != "" {
			file.Commits = append(file.Commits, touched[file.OldPath]...)
			file.Commits = slices.Compact(sortedCopy(file.Commits, order))
		}

		if file.Generated || file.Binary || !isGoSource(file.Path) {
			continue
		}
		basePath, headPath := sides(*file)
		baseSrc, err := show(repo, baseSHA, basePath)
		if err != nil {
			return nil, err
		}
		headSrc, err := show(repo, headSHA, headPath)
		if err != nil {
			return nil, err
		}
		if isGeneratedGo(headSrc) || (headSrc == "" && isGeneratedGo(baseSrc)) {
			file.Generated = true
			continue
		}
		syms, err := diffSymbols(file.Path, file.Component, baseSrc, headSrc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tag-diff: warning: %s: no symbol diff: %v\n", file.Path, err)
			continue
		}
		f.Symbols = append(f.Symbols, syms...)
	}
	sortSymbols(f.Symbols)

	if err := addDependencies(f, repo, baseSHA, headSHA); err != nil {
		return nil, err
	}
	summarize(f)
	return f, nil
}

// sides returns the path of a file in the base and head trees ("" when absent).
func sides(f File) (basePath, headPath string) {
	basePath, headPath = f.Path, f.Path
	if f.OldPath != "" {
		basePath = f.OldPath
	}
	switch f.Status {
	case "added":
		basePath = ""
	case "deleted":
		headPath = ""
	}
	return basePath, headPath
}

func sortedCopy(shas []string, order map[string]int) []string {
	s := append([]string{}, shas...)
	sortByOrder(s, order)
	return s
}

// addDependencies diffs go.mod files and build pin files that changed between the tags.
func addDependencies(f *Facts, repo, baseSHA, headSHA string) error {
	for _, file := range f.Files {
		isMod := slices.Contains(file.HighSignal, "dependency")
		if !isMod && !slices.Contains(file.HighSignal, "build_pin") {
			continue
		}
		basePath, headPath := sides(file)
		oldSrc, err := show(repo, baseSHA, basePath)
		if err != nil {
			return err
		}
		newSrc, err := show(repo, headSHA, headPath)
		if err != nil {
			return err
		}
		if isMod {
			f.Dependencies = append(f.Dependencies, diffVersions(prefixKeys(file.Path, parseGoMod(oldSrc)), prefixKeys(file.Path, parseGoMod(newSrc)))...)
		} else {
			f.Dependencies = append(f.Dependencies, diffVersions(parsePins(file.Path, oldSrc), parsePins(file.Path, newSrc))...)
		}
	}
	sortDeps(f.Dependencies)
	return nil
}

func summarize(f *Facts) {
	byID := map[string]*Component{}
	var classified, unclassified int
	for _, file := range f.Files {
		c := byID[file.Component]
		if c == nil {
			c = &Component{ID: file.Component, HighSignal: []string{}}
			byID[file.Component] = c
		}
		c.Files++
		c.Additions += file.Additions
		c.Deletions += file.Deletions
		for _, t := range file.HighSignal {
			if !slices.Contains(c.HighSignal, t) {
				c.HighSignal = append(c.HighSignal, t)
			}
		}
		f.Summary.Additions += file.Additions
		f.Summary.Deletions += file.Deletions
		if !file.Generated && file.Component != "upstream-tests" {
			if file.Component == "unclassified" {
				unclassified += file.Additions + file.Deletions
			} else {
				classified += file.Additions + file.Deletions
			}
		}
	}
	for _, c := range byID {
		sort.Strings(c.HighSignal)
		f.Components = append(f.Components, *c)
	}
	sort.Slice(f.Components, func(i, j int) bool { return f.Components[i].ID < f.Components[j].ID })
	f.Summary.Commits = len(f.Commits)
	f.Summary.Files = len(f.Files)
	if total := classified + unclassified; total > 0 {
		f.Summary.UnclassifiedLinesPct = math.Round(10000*float64(unclassified)/float64(total)) / 100
	}
}
