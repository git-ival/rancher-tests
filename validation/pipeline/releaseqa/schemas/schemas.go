// Package schemas holds the versioned JSON Schemas for release QA artifacts and validates artifacts against them.
// An artifact names its own schema in provenance.schema ("catalog/v1" -> catalog-v1.schema.json).
package schemas

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const baseURL = "https://github.com/rancher/tests/validation/pipeline/releaseqa/schemas/"

//go:embed *.schema.json
var files embed.FS

var compiler = newCompiler()

func newCompiler() *jsonschema.Compiler {
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	entries, err := files.ReadDir(".")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		b, err := files.ReadFile(e.Name())
		if err != nil {
			panic(err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			panic(fmt.Sprintf("%s: %v", e.Name(), err))
		}
		if err := c.AddResource(baseURL+e.Name(), doc); err != nil {
			panic(err)
		}
	}
	return c
}

// FileFor maps a schema ID like "catalog/v1" to its schema file name.
func FileFor(id string) (string, error) {
	name, version, ok := strings.Cut(id, "/")
	if !ok || name == "" || version == "" || name == "common" {
		return "", fmt.Errorf("invalid schema id %q", id)
	}
	file := name + "-" + version + ".schema.json"
	if _, err := files.Open(file); err != nil {
		return "", fmt.Errorf("unknown schema %q", id)
	}
	return file, nil
}

// Validate checks an artifact against the schema named in its provenance.schema and returns that schema ID.
func Validate(artifact []byte) (string, error) {
	var head struct {
		Provenance struct {
			Schema string `json:"schema"`
		} `json:"provenance"`
	}
	if err := json.Unmarshal(artifact, &head); err != nil {
		return "", fmt.Errorf("not a JSON object with provenance: %w", err)
	}
	id := head.Provenance.Schema
	if id == "" {
		return "", fmt.Errorf("missing provenance.schema")
	}
	file, err := FileFor(id)
	if err != nil {
		return id, err
	}
	sch, err := compiler.Compile(baseURL + file)
	if err != nil {
		return id, fmt.Errorf("compile %s: %w", file, err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(artifact))
	if err != nil {
		return id, err
	}
	return id, sch.Validate(inst)
}
