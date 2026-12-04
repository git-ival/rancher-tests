package main

import (
	"fmt"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

// componentIDs is the fixed v1 component list.
var componentIDs = []string{
	"auth", "rbac", "provisioning", "etcd-snapshot", "hosted-providers", "kdm",
	"node-drivers", "fleet", "apps-charts", "cluster-agent", "steve-api",
	"norman-api", "k8s-proxy", "projects-namespaces", "monitoring-observability",
	"certificates", "settings-features", "ui", "scc", "api-types", "upgrade",
	"integrations", "build-release", "unclassified", "upstream-tests",
}

// upstreamTests is for rancher/rancher's own tests/** dir; no rancher/tests test maps to it.
const upstreamTests = "upstream-tests"

type componentMap struct {
	Dirs    map[string]string `json:"dirs"`
	Imports map[string]string `json:"imports"`
}

// Link ties a test to a component and records the rule that produced it.
type Link struct {
	TestID    string `json:"test_id"`
	Component string `json:"component"`
	Rule      string `json:"rule"`
}

func parseComponentMap(data []byte) (componentMap, error) {
	var m componentMap
	if err := yaml.UnmarshalStrict(data, &m); err != nil {
		return m, err
	}
	known := map[string]bool{}
	for _, id := range componentIDs {
		known[id] = true
	}
	for _, rules := range []map[string]string{m.Dirs, m.Imports} {
		for prefix, id := range rules {
			if !known[id] {
				return m, fmt.Errorf("prefix %q: unknown component %q", prefix, id)
			}
		}
	}
	return m, nil
}

// linkTests sets Components on each test and returns the sorted links.
func linkTests(tests []Test, m componentMap) []Link {
	links := []Link{}
	for i := range tests {
		t := &tests[i]
		seen := map[Link]bool{}
		add := func(component, rule string) {
			l := Link{TestID: t.ID, Component: component, Rule: rule}
			if !seen[l] {
				seen[l] = true
				links = append(links, l)
			}
		}
		if p := longestPrefix(m.Dirs, t.Dir); p != "" {
			add(m.Dirs[p], "dir:"+p)
		}
		for _, imp := range t.imports {
			if p := longestPrefix(m.Imports, imp); p != "" {
				add(m.Imports[p], "import:"+p)
			}
		}
		comps := map[string]bool{}
		for l := range seen {
			comps[l.Component] = true
		}
		t.Components = sortedKeys(comps)
	}
	sort.Slice(links, func(i, j int) bool {
		a, b := links[i], links[j]
		if a.TestID != b.TestID {
			return a.TestID < b.TestID
		}
		if a.Component != b.Component {
			return a.Component < b.Component
		}
		return a.Rule < b.Rule
	})
	return links
}

// longestPrefix returns the longest key that equals p or is a whole-segment prefix of it.
func longestPrefix(rules map[string]string, p string) string {
	best := ""
	for prefix := range rules {
		if (p == prefix || strings.HasPrefix(p, prefix+"/")) && len(prefix) > len(best) {
			best = prefix
		}
	}
	return best
}

func sortedKeys(m map[string]bool) []string {
	keys := []string{}
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
