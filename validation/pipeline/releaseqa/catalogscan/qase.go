package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"sigs.k8s.io/yaml"
)

// automationTestNameField is the Qase custom field "AutomationTestName"
// (actions/qase AutomationTestNameID). The reporter matches Go test names to it.
const automationTestNameField = "15"

// schemaEntry is one case of a <pkg>/schemas/*schemas.yaml file.
type schemaEntry struct {
	dir       string   // package dir the schema belongs to
	file      string   // schema file, slash path relative to root
	names     []string // AutomationTestName and title
	automated bool
}

type schemaFile []struct {
	Cases []struct {
		Title       string            `json:"title"`
		Automation  int               `json:"automation"`
		CustomField map[string]string `json:"custom_field"`
	} `json:"cases"`
}

// loadSchemas reads every Qase schema file under root/validation and root/interoperability.
func loadSchemas(root string) ([]schemaEntry, error) {
	var entries []schemaEntry
	for _, top := range []string{"validation", "interoperability"} {
		start := filepath.Join(root, top)
		if _, err := os.Stat(start); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != start && d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if filepath.Base(filepath.Dir(p)) != "schemas" || !strings.HasSuffix(d.Name(), "schemas.yaml") {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			var sf schemaFile
			if err := yaml.Unmarshal(data, &sf); err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			for _, s := range sf {
				for _, c := range s.Cases {
					e := schemaEntry{dir: path.Dir(path.Dir(rel)), file: rel, automated: c.Automation == 2}
					if n := c.CustomField[automationTestNameField]; n != "" {
						e.names = append(e.names, n)
					}
					if c.Title != "" {
						e.names = append(e.names, c.Title)
					}
					entries = append(entries, e)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return entries, nil
}

// matchSchemas returns the IDs of tests that have a schema entry, and the
// automated entries that match no test ("<file>: <name>", sorted, unique).
// Manual entries (automation != 2) are not expected to have a test.
//
// An entry matches a test in the same dir when one of its names is the test
// name or runner (or ends in "/<test name>"), or is a string literal in the test body,
// which covers table-driven subtests reported by qase.UpdateSchemaParameters.
func matchSchemas(tests []Test, entries []schemaEntry) (map[string]bool, []string) {
	byDir := map[string][]*Test{}
	for i := range tests {
		byDir[tests[i].Dir] = append(byDir[tests[i].Dir], &tests[i])
	}
	matched := map[string]bool{}
	unmatched := map[string]bool{}
	for _, e := range entries {
		found := false
		for _, t := range byDir[e.dir] {
			for _, n := range e.names {
				if n == t.Name || n == t.Runner || strings.HasSuffix(n, "/"+t.Name) || t.literals[n] {
					matched[t.ID] = true
					found = true
				}
			}
		}
		if !found && e.automated && len(e.names) > 0 {
			unmatched[e.file+": "+e.names[0]] = true
		}
	}
	return matched, sortedKeys(unmatched)
}

// qaseSnapshot is the part of a qase-cases/v1 file (see ../qasecases) that
// catalog-scan reads.
type qaseSnapshot struct {
	Provenance struct {
		Schema string `json:"schema"`
	} `json:"provenance"`
	Cases []qaseCase `json:"cases"`
}

type qaseCase struct {
	ID                 int    `json:"id"`
	Title              string `json:"title"`
	AutomationTestName string `json:"automation_test_name"`
	Automation         int    `json:"automation"`
}

// name is the key reporter-v2 looks the case up by.
func (c qaseCase) name() string {
	if c.AutomationTestName != "" {
		return c.AutomationTestName
	}
	return c.Title
}

func parseQaseSnapshot(data []byte) (qaseSnapshot, error) {
	var s qaseSnapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	if s.Provenance.Schema != "qase-cases/v1" {
		return s, fmt.Errorf("provenance.schema is %q, want qase-cases/v1", s.Provenance.Schema)
	}
	return s, nil
}

// matchQase fills each test's QaseIDs the way reporter-v2 links go test
// results to cases, and returns the automated cases no test links to
// ("<id>: <name>", by id).
//
// reporter-v2 keys each case by its AutomationTestName, or its title when that
// is empty, and looks results up by the last segment of the go test name. It
// drops top-level test names, so a plain test only reports its subtests. It
// only uploads when a schema file under the test's package dir has a case with
// that name. A test reports:
//   - its method name, when it is a suite method (TestRunner/TestMethod),
//   - each string literal in its body, rewritten like go test rewrites subtest
//     names (spaces to "_"), for t.Run and s.Run subtests.
//
// Unlike reporter-v2, which keeps one case per name, every case with the name is linked.
func matchQase(tests []Test, entries []schemaEntry, snap qaseSnapshot) []string {
	casesByName := map[string][]int{}
	for _, c := range snap.Cases {
		casesByName[c.name()] = append(casesByName[c.name()], c.ID)
	}
	schemaDirs := map[string][]string{}
	for _, e := range entries {
		for _, n := range e.names {
			schemaDirs[n] = append(schemaDirs[n], e.dir)
		}
	}
	hasSchema := func(dir, name string) bool {
		for _, d := range schemaDirs[name] {
			if d == dir || strings.HasPrefix(d, dir+"/") {
				return true
			}
		}
		return false
	}

	linked := map[int]bool{}
	for i := range tests {
		t := &tests[i]
		names := []string{}
		if t.Runner != t.Name {
			names = append(names, t.Name)
		}
		for lit := range t.literals {
			names = append(names, strings.Map(func(r rune) rune {
				if unicode.IsSpace(r) {
					return '_'
				}
				return r
			}, lit))
		}
		ids := map[int]bool{}
		for _, n := range names {
			if !hasSchema(t.Dir, n) {
				continue
			}
			for _, id := range casesByName[n] {
				ids[id] = true
				linked[id] = true
			}
		}
		t.QaseIDs = []int{}
		for id := range ids {
			t.QaseIDs = append(t.QaseIDs, id)
		}
		sort.Ints(t.QaseIDs)
	}

	cases := append(snap.Cases[:0:0], snap.Cases...)
	sort.Slice(cases, func(i, j int) bool { return cases[i].ID < cases[j].ID })
	unlinked := []string{}
	for _, c := range cases {
		if c.Automation == 2 && !linked[c.ID] {
			unlinked = append(unlinked, fmt.Sprintf("%d: %s", c.ID, c.name()))
		}
	}
	return unlinked
}
