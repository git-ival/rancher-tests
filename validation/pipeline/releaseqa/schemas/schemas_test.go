package schemas

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEverySchemaCompiles(t *testing.T) {
	entries, err := files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if _, err := compiler.Compile(baseURL + e.Name()); err != nil {
			t.Errorf("%s: %v", e.Name(), err)
		}
	}
}

func TestValidFixtures(t *testing.T) {
	for file, want := range map[string]string{"catalog.json": "catalog/v1", "links.json": "links/v1", "diff-facts.json": "diff-facts/v1"} {
		b, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			t.Fatal(err)
		}
		id, err := Validate(b)
		if err != nil || id != want {
			t.Errorf("%s: got (%q, %v), want (%q, nil)", file, id, err, want)
		}
	}
}

// mutate loads a fixture, applies f to it, and returns the re-encoded JSON.
func mutate(t *testing.T, file string, f func(map[string]any)) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	f(m)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMergeCommitWithoutPatchID(t *testing.T) {
	b := mutate(t, "diff-facts.json", func(m map[string]any) {
		m["commits"].([]any)[0].(map[string]any)["patch_id"] = nil
	})
	if _, err := Validate(b); err != nil {
		t.Errorf("null patch_id should be valid: %v", err)
	}
}

func TestInvalidArtifacts(t *testing.T) {
	prov := func(m map[string]any) map[string]any { return m["provenance"].(map[string]any) }
	firstTest := func(m map[string]any) map[string]any { return m["tests"].([]any)[0].(map[string]any) }
	cases := []struct {
		name, file string
		f          func(map[string]any)
	}{
		{"no provenance", "catalog.json", func(m map[string]any) { delete(m, "provenance") }},
		{"unknown schema", "catalog.json", func(m map[string]any) { prov(m)["schema"] = "nope/v1" }},
		{"common is not an artifact schema", "catalog.json", func(m map[string]any) { prov(m)["schema"] = "common/v1" }},
		{"schema id mismatch", "catalog.json", func(m map[string]any) { prov(m)["schema"] = "links/v1" }},
		{"missing created_at", "catalog.json", func(m map[string]any) { delete(prov(m), "created_at") }},
		{"bad created_at", "catalog.json", func(m map[string]any) { prov(m)["created_at"] = "yesterday" }},
		{"model without bedrock", "catalog.json", func(m map[string]any) { prov(m)["model"] = map[string]any{"provider": "other", "id": "x"} }},
		{"unknown component", "catalog.json", func(m map[string]any) { firstTest(m)["components"] = []any{"made-up"} }},
		{"extra field", "catalog.json", func(m map[string]any) { firstTest(m)["extra"] = true }},
		{"bad link rule", "links.json", func(m map[string]any) {
			m["links"].([]any)[0].(map[string]any)["rule"] = "guess"
		}},
		{"bad high_signal", "diff-facts.json", func(m map[string]any) {
			m["files"].([]any)[0].(map[string]any)["high_signal"] = []any{"important"}
		}},
		{"unclassified pct over 100", "diff-facts.json", func(m map[string]any) {
			m["summary"].(map[string]any)["unclassified_lines_pct"] = 101
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Validate(mutate(t, c.file, c.f)); err == nil {
				t.Error("expected validation error")
			}
		})
	}
}
