// Command catalog-scan inventories the Go tests in a rancher/tests checkout and
// links them to release QA components. See README.md.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const defaultComponentMap = "validation/pipeline/releaseqa/components/tests-imports.yaml"

type Provenance struct {
	Schema    string   `json:"schema"`
	Producer  Producer `json:"producer"`
	Sources   []Source `json:"sources"`
	Inputs    []Input  `json:"inputs"`
	Model     *string  `json:"model"`
	CreatedAt string   `json:"created_at"`
}

type Producer struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Source struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
}

type Input struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

type Catalog struct {
	Provenance Provenance `json:"provenance"`
	Tests      []Test     `json:"tests"`
}

type Orphans struct {
	TestsWithoutComponent    []string `json:"tests_without_component"`
	TestsWithoutQaseID       []string `json:"tests_without_qase_id"`
	ComponentsWithoutTests   []string `json:"components_without_tests"`
	SchemaEntriesWithoutTest []string `json:"schema_entries_without_test"`
}

type Links struct {
	Provenance Provenance `json:"provenance"`
	Links      []Link     `json:"links"`
	Orphans    Orphans    `json:"orphans"`
}

func main() {
	root := flag.String("root", ".", "rancher/tests checkout to scan")
	outDir := flag.String("out-dir", "", "directory for catalog.json, links.json and orphans.md")
	mapPath := flag.String("component-map", "", "component map YAML (default <root>/"+defaultComponentMap+")")
	qasePath := flag.String("qase-cases", "", "qase-cases/v1 snapshot; fills qase_ids (see ../qasecases)")
	flag.Parse()
	if *outDir == "" {
		fmt.Fprintln(os.Stderr, "catalog-scan: --out-dir is required")
		os.Exit(2)
	}
	if *mapPath == "" {
		*mapPath = filepath.Join(*root, defaultComponentMap)
	}
	if err := run(*root, *outDir, *mapPath, *qasePath); err != nil {
		fmt.Fprintln(os.Stderr, "catalog-scan:", err)
		os.Exit(1)
	}
}

// run writes the outputs. qasePath may be "": qase_ids then stay empty and a
// schema entry counts as the Qase link.
func run(root, outDir, mapPath, qasePath string) error {
	mapData, err := os.ReadFile(mapPath)
	if err != nil {
		return err
	}
	cmap, err := parseComponentMap(mapData)
	if err != nil {
		return fmt.Errorf("%s: %w", mapPath, err)
	}
	// A missing CODEOWNERS only means no owners.
	ownersData, err := os.ReadFile(filepath.Join(root, "CODEOWNERS"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	tests, err := scanTests(root)
	if err != nil {
		return err
	}
	entries, err := loadSchemas(root)
	if err != nil {
		return err
	}
	rules := parseCodeowners(ownersData)
	for i := range tests {
		tests[i].Owners = ownersFor(rules, tests[i].File)
	}
	links := linkTests(tests, cmap)
	withQase, unmatchedEntries := matchSchemas(tests, entries)
	var qaseData []byte
	var unlinkedCases []string // nil without a snapshot
	if qasePath != "" {
		if qaseData, err = os.ReadFile(qasePath); err != nil {
			return err
		}
		snap, err := parseQaseSnapshot(qaseData)
		if err != nil {
			return fmt.Errorf("%s: %w", qasePath, err)
		}
		unlinkedCases = matchQase(tests, entries, snap)
		withQase = map[string]bool{}
	}

	orphans := Orphans{
		TestsWithoutComponent:    []string{},
		TestsWithoutQaseID:       []string{},
		ComponentsWithoutTests:   []string{},
		SchemaEntriesWithoutTest: unmatchedEntries,
	}
	used := map[string]bool{}
	for _, t := range tests {
		for _, c := range t.Components {
			used[c] = true
		}
		if len(t.Components) == 0 {
			orphans.TestsWithoutComponent = append(orphans.TestsWithoutComponent, t.ID)
		}
		// Without a snapshot the repo holds no numeric Qase IDs, so a schema entry counts as the link.
		if len(t.QaseIDs) == 0 && !withQase[t.ID] {
			orphans.TestsWithoutQaseID = append(orphans.TestsWithoutQaseID, t.ID)
		}
	}
	for _, c := range componentIDs {
		if !used[c] && c != upstreamTests {
			orphans.ComponentsWithoutTests = append(orphans.ComponentsWithoutTests, c)
		}
	}
	sort.Strings(orphans.ComponentsWithoutTests)

	inputs := []Input{{Name: filepath.Base(mapPath), SHA256: sha256Hex(mapData)}}
	if ownersData != nil {
		inputs = append(inputs, Input{Name: "CODEOWNERS", SHA256: sha256Hex(ownersData)})
	}
	if qaseData != nil {
		inputs = append(inputs, Input{Name: "qase-cases.json", SHA256: sha256Hex(qaseData)})
	}
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].Name < inputs[j].Name })
	prov, err := provenance(root, inputs)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	prov.Schema = "catalog/v1"
	if err := writeJSON(filepath.Join(outDir, "catalog.json"), Catalog{Provenance: prov, Tests: tests}); err != nil {
		return err
	}
	prov.Schema = "links/v1"
	if err := writeJSON(filepath.Join(outDir, "links.json"), Links{Provenance: prov, Links: links, Orphans: orphans}); err != nil {
		return err
	}
	md := orphansMarkdown(prov.Sources[0], tests, len(tests)-len(orphans.TestsWithoutQaseID), orphans, unlinkedCases)
	return os.WriteFile(filepath.Join(outDir, "orphans.md"), md, 0o644)
}

func provenance(root string, inputs []Input) (Provenance, error) {
	created := time.Now().UTC()
	if s := os.Getenv("SOURCE_DATE_EPOCH"); s != "" {
		sec, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return Provenance{}, fmt.Errorf("SOURCE_DATE_EPOCH: %w", err)
		}
		created = time.Unix(sec, 0).UTC()
	}
	sha := git(root, "rev-parse", "HEAD")
	version := sha
	if version == "" {
		version = "dev"
	}
	ref := git(root, "symbolic-ref", "-q", "--short", "HEAD")
	if ref == "" {
		ref = git(root, "describe", "--tags", "--exact-match", "HEAD")
	}
	return Provenance{
		Producer:  Producer{Name: "catalog-scan", Version: version},
		Sources:   []Source{{Repo: "rancher/tests", Ref: ref, SHA: sha}},
		Inputs:    inputs,
		CreatedAt: created.Format(time.RFC3339),
	}, nil
}

// git returns trimmed stdout, or "" when git fails (no repo, detached HEAD, no tag).
func git(dir string, args ...string) string {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeJSON(p string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, append(data, '\n'), 0o644)
}

// orphansMarkdown lists unlinkedCases only when it is not nil (a snapshot was given).
func orphansMarkdown(src Source, tests []Test, withQase int, o Orphans, unlinkedCases []string) []byte {
	suites := 0
	for _, t := range tests {
		if t.Suite != "" {
			suites++
		}
	}
	n := len(tests)
	pct := func(k int) string {
		if n == 0 {
			return "0.0%"
		}
		return fmt.Sprintf("%.1f%%", 100*float64(k)/float64(n))
	}

	var b bytes.Buffer
	fmt.Fprintf(&b, "# catalog-scan orphans\n\nSource: %s %s (%s)\n\n", src.Repo, src.SHA, src.Ref)
	fmt.Fprintf(&b, "- tests: %d (suite methods %d, plain %d)\n", n, suites, n-suites)
	fmt.Fprintf(&b, "- with component: %d (%s)\n", n-len(o.TestsWithoutComponent), pct(n-len(o.TestsWithoutComponent)))
	link := "Qase schema entry"
	if unlinkedCases != nil {
		link = "Qase ID"
	}
	fmt.Fprintf(&b, "- with %s: %d (%s)\n", link, withQase, pct(withQase))

	section := func(title string, ids []string) {
		fmt.Fprintf(&b, "\n## %s (%d)\n\n", title, len(ids))
		if len(ids) == 0 {
			b.WriteString("None.\n")
			return
		}
		b.WriteString("| dir | tests |\n|---|---|\n")
		for _, dc := range countByDir(tests, ids) {
			fmt.Fprintf(&b, "| %s | %d |\n", dc.dir, dc.count)
		}
	}
	section("Tests without component", o.TestsWithoutComponent)
	section("Tests without Qase link", o.TestsWithoutQaseID)

	list := func(title string, items []string) {
		fmt.Fprintf(&b, "\n## %s (%d)\n\n", title, len(items))
		if len(items) == 0 {
			b.WriteString("None.\n")
		}
		for _, it := range items {
			fmt.Fprintf(&b, "- %s\n", it)
		}
	}
	list("Components without tests", o.ComponentsWithoutTests)
	list("Schema entries without test", o.SchemaEntriesWithoutTest)
	if unlinkedCases != nil {
		list("Qase automated cases without test", unlinkedCases)
	}
	return b.Bytes()
}

type dirCount struct {
	dir   string
	count int
}

// countByDir counts ids per test dir, largest first.
func countByDir(tests []Test, ids []string) []dirCount {
	dirOf := map[string]string{}
	for _, t := range tests {
		dirOf[t.ID] = t.Dir
	}
	counts := map[string]int{}
	for _, id := range ids {
		counts[dirOf[id]]++
	}
	var out []dirCount
	for d, c := range counts {
		out = append(out, dirCount{d, c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].count != out[j].count {
			return out[i].count > out[j].count
		}
		return out[i].dir < out[j].dir
	})
	return out
}
