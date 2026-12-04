# Release QA tooling

Scripts and skills for agentic release testing (rancher/qa-tasks#2590). Scripts are deterministic and
make no model calls. Skills use a model only for judgment and call scripts for facts. Jenkins chains the stages.

## Artifact contract

Every stage writes one JSON artifact with a top-level `provenance` block:

```json
"provenance": {
  "schema": "catalog/v1",
  "producer": {"name": "catalog-scan", "version": "<git sha>"},
  "sources": [{"repo": "rancher/tests", "ref": "main", "sha": "<sha>"}],
  "inputs": [{"name": "tests-imports.yaml", "sha256": "<hex>"}],
  "model": null,
  "created_at": "<RFC3339>"
}
```

- `schema` names the JSON Schema the artifact must satisfy. `catalog/v1` maps to [`schemas/catalog-v1.schema.json`](schemas/catalog-v1.schema.json).
- `model` is `null` for scripts. Skill stages set `{"provider": "bedrock", "id": "<model or inference profile ID>"}`.
- Scripts take `created_at` from `SOURCE_DATE_EPOCH` when it is set, so re-runs produce identical bytes.
- Component IDs are defined once, in [`schemas/common.schema.json`](schemas/common.schema.json) (`$defs/component`).

## Schemas

| Schema | Producer | Issue |
|---|---|---|
| `catalog/v1` | `catalog-scan` | rancher/qa-tasks#2597 |
| `links/v1` | `catalog-scan` | rancher/qa-tasks#2597 |
| `diff-facts/v1` | `tag-diff` | rancher/qa-tasks#2591 |

Validate artifacts before storing or passing them on:

```sh
go run ./validation/pipeline/releaseqa/validateartifact out/catalog.json out/links.json
```

### Changing a schema

- Additive, optional changes stay in the same version.
- Renaming, removing, or tightening a field needs a new version file (`catalog-v2.schema.json`). Keep the old file until no producer writes it.
- Add a fixture under `schemas/testdata/` for every new schema.
