package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fixtureRoot = "testdata/repo"

func TestScanTests(t *testing.T) {
	tests, err := scanTests(fixtureRoot)
	require.NoError(t, err)

	type view struct {
		ID, Package, File, Runner, Suite, Name, Constraint string
		Tags                                               []string
	}
	var got []view
	for _, tt := range tests {
		got = append(got, view{tt.ID, tt.Package, tt.File, tt.Runner, tt.Suite, tt.Name, tt.BuildConstraint, tt.BuildTags})
	}
	cross := "(validation && !2.11) && (validation)"
	want := []view{
		{"interoperability/foo/TestFoo", "example.com/fixture/interoperability/foo", "interoperability/foo/foo_test.go",
			"TestFoo", "", "TestFoo", "(validation || pit.daily) && !2.11", []string{"2.11", "pit.daily", "validation"}},
		{"validation/other/TestOtherSuite/TestA", "example.com/fixture/validation/other", "validation/other/aliased_test.go",
			"TestOtherSuite", "OtherSuite", "TestA", "", []string{}},
		{"validation/rbac/TestPlain", "example.com/fixture/validation/rbac", "validation/rbac/runner_test.go",
			"TestPlain", "", "TestPlain", "validation && !2.11", []string{"2.11", "validation"}},
		// The method lives in another file than its runners, and two runners share the suite.
		{"validation/rbac/TestRBACSuite/TestCreateRole", "example.com/fixture/validation/rbac", "validation/rbac/methods_test.go",
			"TestRBACSuite", "RBACSuite", "TestCreateRole", cross, []string{"2.11", "validation"}},
		{"validation/rbac/TestRBACSuiteAgain/TestCreateRole", "example.com/fixture/validation/rbac", "validation/rbac/methods_test.go",
			"TestRBACSuiteAgain", "RBACSuite", "TestCreateRole", cross, []string{"2.11", "validation"}},
	}
	assert.Equal(t, want, got)
	assert.Equal(t, 7, tests[3].Line)
}

func TestBuildTags(t *testing.T) {
	cases := []struct {
		expr    string
		want    []string
		wantErr bool
	}{
		{"", []string{}, false},
		{"validation", []string{"validation"}, false},
		{"(validation || pit.daily) && !2.11", []string{"2.11", "pit.daily", "validation"}, false},
		{"validation || (recurring && proxy) || proxy", []string{"proxy", "recurring", "validation"}, false},
		{"validation &&", nil, true},
	}
	for _, c := range cases {
		t.Run(c.expr, func(t *testing.T) {
			got, err := buildTags(c.expr)
			if c.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestOwnersFor(t *testing.T) {
	rules := parseCodeowners([]byte(strings.Join([]string{
		"# comment",
		"* @org/all",
		"/validation @org/validation",
		"/validation/rbac @org/rbac @org/second # trailing comment",
		"docs/ @org/docs",
		"*.md @org/md",
		"/actions/go.* @org/mod",
		"/validation/**/schemas @org/schemas",
		"/validation/empty",
	}, "\n")))
	cases := []struct {
		file string
		want []string
	}{
		{"README.go", []string{"@org/all"}},
		{"validation/auth/a_test.go", []string{"@org/validation"}},
		{"validation/rbac/a_test.go", []string{"@org/rbac", "@org/second"}},
		{"validation/rbacx/a_test.go", []string{"@org/validation"}},
		{"validation/rbac/README.md", []string{"@org/md"}},
		{"x/docs/a.go", []string{"@org/docs"}},
		{"actions/go.mod", []string{"@org/mod"}},
		{"actions/sub/go.mod", []string{"@org/all"}},
		{"validation/a/b/schemas/pit_schemas.yaml", []string{"@org/schemas"}},
		{"validation/empty/a_test.go", []string{}},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			assert.Equal(t, c.want, ownersFor(rules, c.file))
		})
	}
	assert.Equal(t, []string{}, ownersFor(nil, "a.go"))
}

func TestLinkTests(t *testing.T) {
	m := componentMap{
		Dirs: map[string]string{"validation/rbac": "rbac", "validation/rbac/nested": "auth"},
		Imports: map[string]string{
			"github.com/rancher/tests/actions/rbac":     "rbac",
			"github.com/rancher/tests/actions":          "unclassified",
			"github.com/rancher/tests/actions/projects": "projects-namespaces",
		},
	}
	cases := []struct {
		name      string
		test      Test
		wantComps []string
		wantRules []string
	}{
		{"dir only", Test{ID: "a", Dir: "validation/rbac"}, []string{"rbac"}, []string{"dir:validation/rbac"}},
		{"longest dir wins", Test{ID: "a", Dir: "validation/rbac/nested/x"}, []string{"auth"}, []string{"dir:validation/rbac/nested"}},
		{"segment boundary", Test{ID: "a", Dir: "validation/rbacx"}, []string{}, nil},
		{"longest import wins", Test{ID: "a", Dir: "validation/x", imports: []string{"github.com/rancher/tests/actions/projects/sub"}},
			[]string{"projects-namespaces"}, []string{"import:github.com/rancher/tests/actions/projects"}},
		{"dir and imports", Test{ID: "a", Dir: "validation/rbac", imports: []string{
			"github.com/rancher/tests/actions/rbac", "github.com/rancher/tests/actions/rbac", "github.com/rancher/tests/actions/other", "testing"}},
			[]string{"rbac", "unclassified"},
			[]string{"dir:validation/rbac", "import:github.com/rancher/tests/actions/rbac", "import:github.com/rancher/tests/actions"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tests := []Test{c.test}
			links := linkTests(tests, m)
			assert.Equal(t, c.wantComps, tests[0].Components)
			var rules []string
			for _, l := range links {
				rules = append(rules, l.Rule)
			}
			assert.ElementsMatch(t, c.wantRules, rules)
		})
	}
}

func TestParseComponentMap(t *testing.T) {
	_, err := parseComponentMap([]byte("dirs:\n  validation/x: nope\n"))
	assert.ErrorContains(t, err, `unknown component "nope"`)
	_, err = parseComponentMap([]byte("dir:\n  validation/x: rbac\n"))
	assert.Error(t, err, "unknown top-level key")

	data, err := os.ReadFile("../components/tests-imports.yaml")
	require.NoError(t, err)
	_, err = parseComponentMap(data)
	assert.NoError(t, err, "repo component map")
}

func TestMatchSchemas(t *testing.T) {
	tests, err := scanTests(fixtureRoot)
	require.NoError(t, err)
	entries, err := loadSchemas(fixtureRoot)
	require.NoError(t, err)

	matched, unmatched := matchSchemas(tests, entries)
	assert.Equal(t, map[string]bool{
		"validation/rbac/TestRBACSuite/TestCreateRole":      true,
		"validation/rbac/TestRBACSuiteAgain/TestCreateRole": true,
		"validation/rbac/TestPlain":                         true, // via the "Sub_Case" subtest literal
	}, matched)
	assert.Equal(t, []string{"validation/rbac/schemas/pit_schemas.yaml: TestGone"}, unmatched)
}

// fixtureSnapshot is a qase-cases/v1 snapshot for the fixture repo.
const fixtureSnapshot = `{"provenance": {"schema": "qase-cases/v1"}, "project": "RM", "cases": [
  {"id": 10, "title": "Create role", "automation_test_name": "TestCreateRole", "automation": 2, "suite_id": 1},
  {"id": 11, "title": "Sub_Case", "automation_test_name": "", "automation": 2, "suite_id": 1},
  {"id": 12, "title": "Create role again", "automation_test_name": "TestCreateRole", "automation": 2, "suite_id": null},
  {"id": 13, "title": "A", "automation_test_name": "TestA", "automation": 2, "suite_id": 1},
  {"id": 14, "title": "Plain", "automation_test_name": "TestPlain", "automation": 2, "suite_id": 1},
  {"id": 15, "title": "TestGone", "automation_test_name": "", "automation": 2, "suite_id": 1},
  {"id": 16, "title": "Manual thing", "automation_test_name": "", "automation": 0, "suite_id": 1}
]}`

func TestMatchQase(t *testing.T) {
	tests, err := scanTests(fixtureRoot)
	require.NoError(t, err)
	entries, err := loadSchemas(fixtureRoot)
	require.NoError(t, err)
	snap, err := parseQaseSnapshot([]byte(fixtureSnapshot))
	require.NoError(t, err)

	unlinked := matchQase(tests, entries, snap)
	got := map[string][]int{}
	for _, tt := range tests {
		got[tt.ID] = tt.QaseIDs
	}
	assert.Equal(t, map[string][]int{
		"interoperability/foo/TestFoo":                      {},
		"validation/other/TestOtherSuite/TestA":             {},   // no schema entry in its dir
		"validation/rbac/TestPlain":                         {11}, // subtest literal, title fallback
		"validation/rbac/TestRBACSuite/TestCreateRole":      {10, 12},
		"validation/rbac/TestRBACSuiteAgain/TestCreateRole": {10, 12},
	}, got)
	// 14: top-level test names are not reported. 16: manual.
	assert.Equal(t, []string{"13: TestA", "14: TestPlain", "15: TestGone"}, unlinked)

	// Subtest literals are rewritten like go test names.
	spaced := []Test{{Dir: "d", Runner: "TestX", Name: "TestX", literals: map[string]bool{"with space": true}}}
	snap.Cases = []qaseCase{{ID: 1, AutomationTestName: "with_space", Automation: 2}}
	assert.Empty(t, matchQase(spaced, []schemaEntry{{dir: "d", names: []string{"with_space"}}}, snap))
	assert.Equal(t, []int{1}, spaced[0].QaseIDs)

	_, err = parseQaseSnapshot([]byte(`{"provenance": {"schema": "catalog/v1"}}`))
	assert.ErrorContains(t, err, "want qase-cases/v1")
}

func TestRunDeterministic(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "0")
	snapPath := filepath.Join(t.TempDir(), "snap.json")
	require.NoError(t, os.WriteFile(snapPath, []byte(fixtureSnapshot), 0o644))
	for _, qasePath := range []string{"", snapPath} {
		var outputs [2]map[string][]byte
		for i := range outputs {
			dir := t.TempDir()
			require.NoError(t, run(fixtureRoot, dir, "testdata/components.yaml", qasePath))
			outputs[i] = map[string][]byte{}
			for _, name := range []string{"catalog.json", "links.json", "orphans.md"} {
				data, err := os.ReadFile(filepath.Join(dir, name))
				require.NoError(t, err)
				outputs[i][name] = data
			}
		}
		for name, data := range outputs[0] {
			assert.True(t, bytes.Equal(data, outputs[1][name]), name)
		}
		catalog, links, md := string(outputs[0]["catalog.json"]), string(outputs[0]["links.json"]), string(outputs[0]["orphans.md"])
		assert.Contains(t, catalog, `"created_at": "1970-01-01T00:00:00Z"`)
		assert.Contains(t, catalog, `"schema": "catalog/v1"`)
		assert.Contains(t, links, `"schema": "links/v1"`)
		assert.NotContains(t, links, "upstream-tests", "not a rancher/tests component")
		assert.Contains(t, catalog, `"owners": [
        "@org/methods"
      ]`)
		if qasePath == "" {
			assert.NotContains(t, catalog, "qase-cases.json")
			assert.Contains(t, md, "- with Qase schema entry: 3 (60.0%)")
			assert.NotContains(t, md, "Qase automated cases without test")
			continue
		}
		assert.Contains(t, catalog, `"name": "qase-cases.json"`)
		assert.Contains(t, catalog, `"qase_ids": [
        10,
        12
      ]`)
		assert.Contains(t, md, "- with Qase ID: 3 (60.0%)")
		assert.Contains(t, md, "## Qase automated cases without test (3)\n\n- 13: TestA\n")
	}
}
