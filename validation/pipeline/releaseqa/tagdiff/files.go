package main

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

// File is one path changed between the base and head trees.
type File struct {
	Path       string   `json:"path"`
	OldPath    string   `json:"old_path"`
	Status     string   `json:"status"`
	Additions  int      `json:"additions"`
	Deletions  int      `json:"deletions"`
	Binary     bool     `json:"binary"`
	Generated  bool     `json:"generated"`
	Component  string   `json:"component"`
	HighSignal []string `json:"high_signal"`
	Commits    []string `json:"commits"`
}

// componentIDs is the fixed v1 component list.
var componentIDs = []string{
	"auth", "rbac", "provisioning", "etcd-snapshot", "hosted-providers", "kdm", "node-drivers", "fleet",
	"apps-charts", "cluster-agent", "steve-api", "norman-api", "k8s-proxy", "projects-namespaces",
	"monitoring-observability", "certificates", "settings-features", "ui", "scc", "api-types", "upgrade",
	"integrations", "build-release", "upstream-tests", "unclassified",
}

// globRegexp compiles a path glob: ** spans directories, * and ? stay within one segment.
func globRegexp(g string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		switch c := g[i]; c {
		case '*':
			if i+1 < len(g) && g[i+1] == '*' {
				i++
				if i+1 < len(g) && g[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

func mustGlobs(globs ...string) []*regexp.Regexp {
	var res []*regexp.Regexp
	for _, g := range globs {
		re, err := globRegexp(g)
		if err != nil {
			panic(err)
		}
		res = append(res, re)
	}
	return res
}

func matchAny(res []*regexp.Regexp, p string) bool {
	for _, re := range res {
		if re.MatchString(p) {
			return true
		}
	}
	return false
}

type componentRule struct {
	id    string
	globs []*regexp.Regexp
}

// loadComponentMap reads an ordered list of {component, paths} entries; first match wins.
func loadComponentMap(file string) ([]componentRule, []byte, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, nil, err
	}
	var entries []struct {
		Component string   `json:"component"`
		Paths     []string `json:"paths"`
	}
	if err := yaml.UnmarshalStrict(data, &entries); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	}
	var rules []componentRule
	for i, e := range entries {
		if !slices.Contains(componentIDs, e.Component) {
			return nil, nil, fmt.Errorf("%s: entry %d: unknown component %q", file, i, e.Component)
		}
		if len(e.Paths) == 0 {
			return nil, nil, fmt.Errorf("%s: entry %d (%s): no paths", file, i, e.Component)
		}
		r := componentRule{id: e.Component}
		for _, g := range e.Paths {
			re, err := globRegexp(g)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: glob %q: %w", file, g, err)
			}
			r.globs = append(r.globs, re)
		}
		rules = append(rules, r)
	}
	return rules, data, nil
}

func classify(rules []componentRule, p string) string {
	for _, r := range rules {
		if matchAny(r.globs, p) {
			return r.id
		}
	}
	return "unclassified"
}

var (
	testPaths = mustGlobs("**/*_test.go", "**/testdata/**")
	// highSignalRules are checked in this order; paths verified against rancher/rancher v2.14.x.
	highSignalRules = []struct {
		tag   string
		globs []*regexp.Regexp
	}{
		{"api_type", mustGlobs("pkg/apis/**/*.go")},
		{"crd", mustGlobs("pkg/crds/**")},
		{"feature_flag", mustGlobs("pkg/features/**")},
		{"setting", mustGlobs("pkg/settings/**")},
		{"rbac_default", mustGlobs("pkg/data/**/role*.go", "pkg/data/**/rbac.go")},
		{"dependency", mustGlobs(goModFiles...)},
		{"build_pin", mustGlobs(pinFiles...)},
		{"chart", mustGlobs("chart/**")},
	}
	generatedPaths  = mustGlobs("**/zz_*", "pkg/generated/**", "pkg/client/generated/**", "**/*.pb.go", "**/go.sum")
	generatedHeader = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.$`)
)

func highSignal(p string) []string {
	tags := []string{}
	if matchAny(testPaths, p) {
		return tags
	}
	for _, r := range highSignalRules {
		if matchAny(r.globs, p) {
			tags = append(tags, r.tag)
		}
	}
	return tags
}

// isGeneratedGo reports the standard Go codegen marker in the file header (before the package clause).
func isGeneratedGo(src string) bool {
	if i := strings.Index(src, "\npackage "); i >= 0 {
		src = src[:i]
	}
	return generatedHeader.MatchString(src)
}

// diffFiles lists files changed between the base and head trees with line counts.
func diffFiles(repo, base, head string) ([]File, error) {
	status, err := git(repo, "diff", "-z", "-M", "--no-ext-diff", "--name-status", base, head)
	if err != nil {
		return nil, err
	}
	byPath := map[string]*File{}
	var files []*File
	tok := strings.Split(strings.TrimSuffix(status, "\x00"), "\x00")
	for i := 0; i+1 < len(tok); i++ {
		f := &File{}
		switch code := tok[i]; code[0] {
		case 'R', 'C':
			f.Status, f.OldPath, f.Path = "renamed", tok[i+1], tok[i+2]
			i += 2
		case 'A':
			f.Status, f.Path = "added", tok[i+1]
			i++
		case 'D':
			f.Status, f.Path = "deleted", tok[i+1]
			i++
		default:
			f.Status, f.Path = "modified", tok[i+1]
			i++
		}
		byPath[f.Path] = f
		files = append(files, f)
	}

	num, err := git(repo, "diff", "-z", "-M", "--no-ext-diff", "--numstat", base, head)
	if err != nil {
		return nil, err
	}
	tok = strings.Split(strings.TrimSuffix(num, "\x00"), "\x00")
	for i := 0; i < len(tok); i++ {
		parts := strings.SplitN(tok[i], "\t", 3)
		if len(parts) != 3 {
			continue
		}
		p := parts[2]
		if p == "" && i+2 < len(tok) { // rename: old and new path follow
			p = tok[i+2]
			i += 2
		}
		f := byPath[p]
		if f == nil {
			return nil, fmt.Errorf("numstat path %q missing from name-status", p)
		}
		if parts[0] == "-" {
			f.Binary = true
			continue
		}
		f.Additions, _ = strconv.Atoi(parts[0])
		f.Deletions, _ = strconv.Atoi(parts[1])
	}

	res := make([]File, 0, len(files))
	for _, f := range files {
		res = append(res, *f)
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Path < res[j].Path })
	return res, nil
}

func sortByOrder(shas []string, order map[string]int) {
	sort.SliceStable(shas, func(i, j int) bool { return order[shas[i]] < order[shas[j]] })
}

// isGoSource reports files that get a symbol diff (non-test Go sources).
func isGoSource(p string) bool {
	return path.Ext(p) == ".go" && !strings.HasSuffix(p, "_test.go")
}
