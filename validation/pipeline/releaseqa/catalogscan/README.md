# catalog-scan

Inventories every Go test in a rancher/tests checkout and links each test to
release QA components. It is a plain static scan: it parses `_test.go` files
with `go/parser` and never builds or runs them. The same checkout always gives
the same output.

## Usage

```sh
go run ./validation/pipeline/releaseqa/catalogscan \
  --root <rancher/tests checkout> \
  --out-dir <dir> \
  [--component-map <yaml>] \
  [--qase-cases <qase-cases.json>]
```

| Flag | Default | Meaning |
|---|---|---|
| `--root` | `.` | Checkout to scan. |
| `--out-dir` | (required) | Where the outputs are written. |
| `--component-map` | `<root>/validation/pipeline/releaseqa/components/tests-imports.yaml` | Dir and import prefix to component rules. |
| `--qase-cases` | (none) | `qase-cases/v1` snapshot from `../qasecases`. Fills `qase_ids`. |

`created_at` uses `SOURCE_DATE_EPOCH` when set, else the current UTC time.

Example:

```sh
SOURCE_DATE_EPOCH=0 go run ./validation/pipeline/releaseqa/catalogscan --root . --out-dir /tmp/catalogscan-out
```

## What it scans

- All `_test.go` files under `validation/` and `interoperability/`. Dirs named
  `testdata` or `vendor`, or starting with `.` or `_`, are skipped.
- Plain tests: `func TestX(t *testing.T)` that does not call `suite.Run`.
- Testify suites: a runner `func TestX(t *testing.T)` calling
  `suite.Run(t, new(S))`, `&S{}`, or a local variable of type `S`. Every
  `func (s *S) TestY()` in the same dir becomes the test `<dir>/TestX/TestY`, in
  any file. Each runner of a suite gets its own copy of the methods. A runner
  whose suite has no methods is listed as a plain test.
- Build constraints: the raw `//go:build` expression. When the runner and the
  method are in different files with different constraints, both apply:
  `(runner) && (method)`.
- Owners: the root `CODEOWNERS` file. The last matching pattern wins, like on GitHub.
- Qase: `<dir>/schemas/*schemas.yaml` files. See "Qase" below.

## Outputs

- `catalog.json` (`catalog/v1`): one entry per test with id, dir, package,
  file, line, runner, suite, name, build constraint and tags, Qase IDs, owners
  and components.
- `links.json` (`links/v1`): one link per test, component and rule. The rule
  is `dir:<prefix>` or `import:<prefix>`. Also holds `orphans`:
  - `tests_without_component`
  - `tests_without_qase_id`: tests with no Qase ID. Without `--qase-cases`,
    a schema entry also counts as a Qase link.
  - `components_without_tests`, except `upstream-tests` (rancher/rancher's own
    `tests/**` dir, which no rancher/tests test maps to)
  - `schema_entries_without_test`: automated schema cases that match no test
- `orphans.md`: summary counts and the orphan lists, with tests grouped by dir.
  With `--qase-cases` it also lists the automated Qase cases (`automation` 2)
  that no test links to. That list is not in `links.json`, whose schema has no
  field for it; `schema_entries_without_test` stays about schema YAML entries.

All lists are sorted. Every JSON file has a top-level `provenance` object.

## Component rules

`tests-imports.yaml` has two maps. Both match whole path segments, and only the
longest matching prefix applies:

- `dirs`: test dir prefix to component, at most one link per test.
- `imports`: import path prefix to component, checked for each import of the
  test's file (and of its runner's file).

A component ID that is not in the fixed v1 list is an error.

## Qase

The repo has no numeric Qase case IDs. A case is linked to a Go test by name:
schema files set the `AutomationTestName` custom field (`"15"`), and the
reporter (`validation/pipeline/qase/reporter-v2`) looks the case up by that name
in Qase at report time.

### Schema entries

A schema entry belongs to a test in the dir that holds its `schemas` folder when
one of its names (the `"15"` field or the title):

- equals the method name or runner name,
- ends with `/<method name>`, or
- appears as a string literal in the test body. Table-driven subtests use these
  names with `qase.UpdateSchemaParameters`.

### Qase IDs

Without `--qase-cases`, `qase_ids` is always empty. With a snapshot, a test
gets the ID of every case reporter-v2 would upload its results to:

- A case's name is its `automation_test_name`, or its title when that is empty.
  This matches the reporter's lookup map.
- The reporter looks results up by the last segment of the go test name
  (`TestRunner/TestMethod` gives `TestMethod`, a subtest gives its own name) and
  skips top-level names. So a test reports its method name if it is a suite
  method, plus each string literal in its body with whitespace turned into `_`,
  as `go test` names subtests. A plain test never reports its own name.
- The reporter only uploads when a schema file under the test's package dir
  has a case with that name (title or `"15"`), so this is required too.

Differences from the reporter: it keeps one case per name, catalog-scan lists
all of them. It reads only files named `*schemas.yaml` in `schemas` dirs and
ignores `QASE_SCHEMA_PREFIX`. A case name with a `/` (like
`TestSuite/TestMethod`) never matches, in both.
