# tag-diff

Deterministic structured diff of two rancher/rancher tags. It writes `diff-facts/v1` JSON:
the commits, files, components, exported Go symbols and dependency/pin changes between the
tags. It does not use an LLM or the network. A later release QA step summarizes the output.

## Usage

```sh
go run ./validation/pipeline/releaseqa/tagdiff \
  --repo /path/to/rancher/rancher \
  --base v2.14.6 --head v2.14.7 \
  --out diff-facts.json \
  [--component-map validation/pipeline/releaseqa/components/rancher-paths.yaml]
```

| Flag | Meaning |
|---|---|
| `--repo` | local rancher/rancher clone with both tags. The tool only reads it (`git log/diff/show/rev-parse/patch-id`). |
| `--base`, `--head` | tags (any commit-ish works) |
| `--out` | output file |
| `--component-map` | path-to-component map; default is `components/rancher-paths.yaml` in this checkout |

`created_at` is taken from `SOURCE_DATE_EPOCH` when set, else the current UTC time. With a fixed
`SOURCE_DATE_EPOCH`, re-runs produce byte-identical output. `producer.version` is the HEAD sha of
the rancher/tests checkout the tool runs from, or `dev`.

## Output

Top level: `provenance`, `repo`, `base`, `head`, `commits`, `files`, `symbols`, `dependencies`,
`components`, `summary`.

- `commits`: `git log base..head`, oldest first in topological order. `pr` comes from a trailing
  `(#1234)` or `Merge pull request #1234 from ...`, else null. `patch_id` comes from
  `git patch-id --stable`. It is null for merge commits and empty commits. `duplicate_of` is the
  earliest commit in the range with the same patch id (cherry-picks, backports), else null.
- `files`: the tree diff `git diff -M base head`, sorted by path. `commits` lists the non-merge
  commits in the range that touched the path (or its old path). `generated` is true for `zz_*`,
  `pkg/generated/**`, `pkg/client/generated/**`, `*.pb.go`, `go.sum`, and Go files with a
  `// Code generated ... DO NOT EDIT.` header. Generated files count in totals but get no symbol diff.
- `high_signal` tags (path rules, test files and `testdata/` excluded):
  `api_type` (`pkg/apis/**/*.go`), `crd` (`pkg/crds/**`), `feature_flag` (`pkg/features/**`),
  `setting` (`pkg/settings/**`), `rbac_default` (`pkg/data/**/role*.go`, `pkg/data/**/rbac.go`),
  `dependency` (`go.mod`, `pkg/apis/go.mod`, `pkg/client/go.mod`),
  `build_pin` (`build.yaml`, `Dockerfile*`, `package/Dockerfile*`, `scripts/package-env`), `chart` (`chart/**`).
- `symbols`: exported top-level funcs, methods (on exported receivers), types, vars and consts of
  changed non-generated, non-test `.go` files. Base and head versions are parsed with `go/parser`
  and compared by kind/receiver/name. `modified` means the printed declaration differs. Comments
  are ignored. Files that fail to parse are skipped with a warning on stderr.
- `dependencies`: version changes in the `dependency` and `build_pin` files.
  - Root `go.mod` entries use the module path. A `replace` overrides the `require` version.
    When the replacement is another module, the value is `new/module version`.
  - `go` and `toolchain` directives are listed as `go.mod:go` and `go.mod:toolchain`.
  - Nested go.mod entries are prefixed by their file, e.g. `pkg/apis/go.mod:golang.org/x/net`.
  - Build pins are `<file>:<key>`:
    - `build.yaml` string values, e.g. `build.yaml:webhookVersion`;
    - Dockerfile `ENV`/`ARG` keys ending in `VERSION` or `TAG`, e.g. `package/Dockerfile:CATTLE_K3S_VERSION`;
    - literal `FROM` image tags, e.g. `package/Dockerfile:FROM registry.suse.com/bci/golang`;
    - `*_VERSION=`/`*_TAG=` literals in `scripts/package-env`.
- `components`: per-component file and line totals, plus the union of `high_signal` tags, sorted by id.
- `summary.unclassified_lines_pct`: the share of changed lines (additions + deletions) in
  non-generated files whose component is `unclassified`. Generated files and `upstream-tests`
  (rancher/rancher's own `tests/**`) are left out of both sides. It is rounded to two decimals.

## Component map

`../components/rancher-paths.yaml` is an ordered list of `{component, paths}` entries. The first
glob that matches wins, and unmatched paths are `unclassified`. In globs, `**` spans directories,
and `*`/`?` match within one segment. Only the fixed v1 component IDs are accepted.

## Tag-pair modes

- RC to GA (`v2.14.7-rc1..v2.14.7`): usually a few commits, often only build pins and UI refs.
- Patch to patch (`v2.14.6..v2.14.7`): the full content of a patch release.
- Base not an ancestor of head (for example tags on different release branches): `commits` is
  `base..head`, the commits reachable from head but not from base, from their merge-base. `files`,
  `symbols` and `dependencies` stay the direct tree diff between the two tags, which is what
  changed between the two releases. A note is printed on stderr. The merge-base is not recorded,
  to keep the artifact contract unchanged.
