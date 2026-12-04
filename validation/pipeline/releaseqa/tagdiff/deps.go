package main

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

// Dependency is one module or build pin whose version changed.
type Dependency struct {
	Module string `json:"module"`
	Old    string `json:"old"`
	New    string `json:"new"`
	Change string `json:"change"`
}

var (
	goModFiles = []string{"go.mod", "pkg/apis/go.mod", "pkg/client/go.mod"}
	pinFiles   = []string{"build.yaml", "Dockerfile*", "package/Dockerfile*", "scripts/package-env"}

	pinKey    = regexp.MustCompile(`^[A-Za-z0-9_]*(VERSION|TAG)$`)
	shellPin  = regexp.MustCompile(`^([A-Z0-9_]+_(?:VERSION|TAG))=([^$\s"']+)$`)
	dockerArg = regexp.MustCompile(`^(?:ENV|ARG)\s+([A-Za-z0-9_]+)[=\s]\s*"?([^$\s"]+)"?$`)
)

// parseGoMod returns effective module versions plus go/toolchain directives.
// A replace overrides the require version; "new/path v1" when it points to another module.
func parseGoMod(src string) map[string]string {
	vers := map[string]string{}
	replaces := map[string]string{}
	handle := func(verb string, f []string) {
		switch verb {
		case "require":
			if len(f) >= 2 {
				vers[f[0]] = f[1]
			}
		case "replace":
			if i := indexOf(f, "=>"); i > 0 && i+1 < len(f) {
				target := strings.Join(f[i+1:], " ")
				if f[i+1] == f[0] && len(f) > i+2 {
					target = f[i+2]
				}
				replaces[f[0]] = target
			}
		}
	}
	block := ""
	for _, line := range strings.Split(src, "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if block != "" {
			if f[0] == ")" {
				block = ""
			} else {
				handle(block, f)
			}
			continue
		}
		switch f[0] {
		case "require", "replace":
			if len(f) == 2 && f[1] == "(" {
				block = f[0]
			} else {
				handle(f[0], f[1:])
			}
		case "go", "toolchain":
			if len(f) == 2 {
				vers["go.mod:"+f[0]] = f[1]
			}
		}
	}
	for m, t := range replaces {
		vers[m] = t
	}
	return vers
}

func indexOf(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}

// parsePins extracts version pins from build.yaml, Dockerfiles and shell env scripts.
func parsePins(file, src string) map[string]string {
	pins := map[string]string{}
	set := func(k, v string) {
		if _, ok := pins[k]; !ok { // first occurrence wins in multi-stage Dockerfiles
			pins[k] = v
		}
	}
	base := path.Base(file)
	switch {
	case base == "build.yaml":
		var m map[string]any
		if yaml.Unmarshal([]byte(src), &m) == nil {
			for k, v := range m {
				if s, ok := v.(string); ok {
					pins[file+":"+k] = s
				}
			}
		}
	case strings.HasPrefix(base, "Dockerfile"):
		for _, line := range strings.Split(src, "\n") {
			line = strings.TrimSpace(line)
			if m := dockerArg.FindStringSubmatch(line); m != nil && pinKey.MatchString(m[1]) {
				set(file+":"+m[1], m[2])
			} else if f := strings.Fields(line); len(f) >= 2 && strings.EqualFold(f[0], "FROM") {
				img := ""
				for _, x := range f[1:] {
					if !strings.HasPrefix(x, "--") {
						img = x
						break
					}
				}
				if i := strings.LastIndex(img, ":"); i > strings.LastIndex(img, "/") && !strings.Contains(img, "$") {
					set(file+":FROM "+img[:i], img[i+1:])
				}
			}
		}
	default:
		for _, line := range strings.Split(src, "\n") {
			if m := shellPin.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				set(file+":"+m[1], m[2])
			}
		}
	}
	return pins
}

// diffVersions compares two module/pin maps.
func diffVersions(oldV, newV map[string]string) []Dependency {
	var res []Dependency
	for k, n := range newV {
		o, ok := oldV[k]
		switch {
		case !ok:
			res = append(res, Dependency{Module: k, New: n, Change: "added"})
		case o != n:
			res = append(res, Dependency{Module: k, Old: o, New: n, Change: "bumped"})
		}
	}
	for k, o := range oldV {
		if _, ok := newV[k]; !ok {
			res = append(res, Dependency{Module: k, Old: o, Change: "removed"})
		}
	}
	return res
}

// prefixKeys namespaces nested go.mod entries by file so they do not collide with the root module.
func prefixKeys(file string, m map[string]string) map[string]string {
	if file == "go.mod" {
		return m
	}
	res := map[string]string{}
	for k, v := range m {
		res[file+":"+strings.TrimPrefix(k, "go.mod:")] = v
	}
	return res
}

func sortDeps(d []Dependency) {
	sort.Slice(d, func(i, j int) bool { return d[i].Module < d[j].Module })
}
