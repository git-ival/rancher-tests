# qase-cases

Writes a `qase-cases/v1` snapshot of every case in one Qase project. Give it
to `catalog-scan --qase-cases` to fill `qase_ids`. It only reads from Qase.

## Usage

```sh
QASE_AUTOMATION_TOKEN=... go run ./validation/pipeline/releaseqa/qasecases \
  --out qase-cases.json \
  [--root <rancher/tests checkout>]
```

| Input | Default | Meaning |
|---|---|---|
| `--out` | (required) | Snapshot file to write. |
| `--root` | `.` | Checkout whose HEAD goes in the provenance. |
| `QASE_AUTOMATION_TOKEN` | (required) | Qase API token, read by `actions/qase.SetupQaseClient`. Never written or logged. |
| `QASE_PROJECT_ID` | `RM` | Project code. |
| `QASE_CUSTOM_FIELD_FILTER` | (none) | Keep only cases with a custom field of this value. |
| `SOURCE_DATE_EPOCH` | now | `created_at`. |

The client, paging, project default, filter and the `AutomationTestName`
custom field (ID `15`) are the ones `validation/pipeline/qase/reporter-v2` uses,
so the snapshot holds the same cases the reporter matches results against.

## Output

```json
{"provenance": {"schema": "qase-cases/v1", "producer": {"name": "qase-cases", "version": "<HEAD sha or dev>"},
  "sources": [{"repo": "rancher/tests", "ref": "", "sha": "<HEAD sha>"}],
  "inputs": [{"name": "qase:RM", "sha256": "<sha256 of the cases array as compact JSON>"}],
  "model": null, "created_at": "<RFC3339>"},
 "project": "RM",
 "cases": [{"id": 123, "title": "...", "automation_test_name": "TestCreateRole", "automation": 2, "suite_id": 7}]}
```

- `cases` are sorted by `id`.
- `automation_test_name` is custom field `15`, `""` when unset.
- `automation`: `0` manual, `1` to be automated, `2` automated.
- `suite_id` is `null` for cases outside any suite.

The schema is `validation/pipeline/releaseqa/schemas/qase-cases-v1.schema.json`.

## Without a token

The same file can be built interactively through the Qase MCP, for example by
a skill that pages `qase_list` (entity `case`) or `qql_search` over the
project's cases and writes them in this format. Any producer is fine as long
as the file validates against `qase-cases/v1`; set `producer` and `model` to
say what made it.
