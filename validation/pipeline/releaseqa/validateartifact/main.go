// Command validateartifact checks release QA artifacts against the schema named in their provenance.
//
//	go run ./validation/pipeline/releaseqa/validateartifact out/catalog.json out/links.json
//
// Exits 1 if any file fails.
package main

import (
	"fmt"
	"os"

	"github.com/rancher/tests/validation/pipeline/releaseqa/schemas"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: validateartifact <artifact.json>...")
		os.Exit(2)
	}
	failed := false
	for _, path := range os.Args[1:] {
		b, err := os.ReadFile(path)
		if err == nil {
			var id string
			id, err = schemas.Validate(b)
			if err == nil {
				fmt.Printf("ok   %s (%s)\n", path, id)
				continue
			}
		}
		failed = true
		fmt.Printf("FAIL %s\n%v\n", path, err)
	}
	if failed {
		os.Exit(1)
	}
}
