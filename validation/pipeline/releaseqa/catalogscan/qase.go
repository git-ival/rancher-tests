package main

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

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
