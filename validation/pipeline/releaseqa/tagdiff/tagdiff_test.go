package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=tester@example.com",
		"GIT_AUTHOR_DATE=2026-01-02T03:04:05+02:00", "GIT_COMMITTER_DATE=2026-01-02T03:04:05+02:00")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(dir, p)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
	}
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", msg)
}

// fixtureRepo builds tags v1 and v2 with a squash commit, a merge commit and a cherry-picked duplicate.
func fixtureRepo(t *testing.T) string {
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	write(t, dir, map[string]string{
		"go.mod":                                 "module example.com/x\n\ngo 1.22\n\nrequire (\n\tgithub.com/rancher/webhook v0.1.0\n\tgithub.com/old/dep v1.0.0 // indirect\n)\n",
		"pkg/apis/v3/types.go":                   "package v3\n\ntype Foo struct{ A string }\n\nfunc Removed() {}\n\nfunc Same() {}\n\nfunc (f *Foo) Get() string { return f.A }\n\nfunc helper() {}\n",
		"pkg/generated/zz_generated_deepcopy.go": "package generated\n\nfunc DeepCopy() {}\n",
		"c.txt":                                  "a\n",
	})
	commitAll(t, dir, "initial")
	run(t, dir, "tag", "v1")

	write(t, dir, map[string]string{
		"go.mod":                                 "module example.com/x\n\ngo 1.22\n\nrequire (\n\tgithub.com/rancher/webhook v0.1.1\n\tgithub.com/new/dep v2.0.0\n)\n",
		"pkg/apis/v3/types.go":                   "package v3\n\ntype Foo struct {\n\tA string\n\tB int\n}\n\nfunc Added() {}\n\n// Same now has a comment.\nfunc Same() {}\n\nfunc (f *Foo) Get() string { return f.A }\n\nfunc helper() { println() }\n",
		"pkg/generated/zz_generated_deepcopy.go": "package generated\n\nfunc DeepCopy() {}\n\nfunc DeepCopyInto() {}\n",
	})
	commitAll(t, dir, "add bar (#12)")

	run(t, dir, "checkout", "-q", "-b", "feature", "v1")
	write(t, dir, map[string]string{"c.txt": "a\nb\n"})
	commitAll(t, dir, "fix c (#56)")
	run(t, dir, "checkout", "-q", "main")
	run(t, dir, "cherry-pick", "feature")
	run(t, dir, "merge", "-q", "--no-ff", "feature", "-m", "Merge pull request #34 from org/feature")
	run(t, dir, "tag", "v2")
	return dir
}

func testMap(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "paths.yaml")
	write(t, filepath.Dir(p), map[string]string{"paths.yaml": `
- component: api-types
  paths: ["pkg/apis/**"]
- component: build-release
  paths: ["**/go.mod"]
- component: rbac
  paths: ["pkg/**"]
`})
	return p
}

func TestBuild(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "0")
	repo := fixtureRepo(t)
	f, err := build(repo, "v1", "v2", testMap(t), "dev")
	require.NoError(t, err)

	assert.Equal(t, "diff-facts/v1", f.Provenance.Schema)
	assert.Equal(t, "1970-01-01T00:00:00Z", f.Provenance.CreatedAt)
	assert.Equal(t, "paths.yaml", f.Provenance.Inputs[0].Name)
	assert.Equal(t, run(t, repo, "rev-parse", "v2"), f.Head.SHA)

	require.Len(t, f.Commits, 4)
	byPR := map[int][]Commit{}
	for _, c := range f.Commits {
		assert.Equal(t, "2026-01-02T01:04:05Z", c.Date)
		if c.PR != nil {
			byPR[*c.PR] = append(byPR[*c.PR], c)
		}
	}
	require.Len(t, byPR[12], 1)
	require.Len(t, byPR[34], 1)
	assert.Nil(t, byPR[34][0].PatchID, "merge commits have no patch id")
	picks := byPR[56]
	require.Len(t, picks, 2)
	require.NotNil(t, picks[0].PatchID)
	assert.Equal(t, *picks[0].PatchID, *picks[1].PatchID)
	assert.Nil(t, picks[0].DuplicateOf)
	require.NotNil(t, picks[1].DuplicateOf)
	assert.Equal(t, picks[0].SHA, *picks[1].DuplicateOf)

	files := map[string]File{}
	for _, file := range f.Files {
		files[file.Path] = file
	}
	require.Len(t, files, 4)
	assert.True(t, files["pkg/generated/zz_generated_deepcopy.go"].Generated)
	assert.Equal(t, []string{"api_type"}, files["pkg/apis/v3/types.go"].HighSignal)
	assert.Equal(t, "api-types", files["pkg/apis/v3/types.go"].Component)
	assert.Equal(t, []string{"dependency"}, files["go.mod"].HighSignal)
	assert.Equal(t, "unclassified", files["c.txt"].Component)
	assert.Len(t, files["c.txt"].Commits, 2)
	assert.Equal(t, []string{byPR[12][0].SHA}, files["go.mod"].Commits)

	var syms []string
	for _, s := range f.Symbols {
		syms = append(syms, s.Change+" "+s.Kind+" "+s.Receiver+"."+s.Name+" "+s.Package+" "+s.Component)
	}
	assert.Equal(t, []string{
		"added func .Added v3 api-types",
		"removed func .Removed v3 api-types",
		"modified type .Foo v3 api-types",
	}, syms)

	assert.Equal(t, []Dependency{
		{Module: "github.com/new/dep", New: "v2.0.0", Change: "added"},
		{Module: "github.com/old/dep", Old: "v1.0.0", Change: "removed"},
		{Module: "github.com/rancher/webhook", Old: "v0.1.0", New: "v0.1.1", Change: "bumped"},
	}, f.Dependencies)

	assert.Equal(t, 4, f.Summary.Commits)
	unclassified := 1.0 // c.txt: one added line
	total := unclassified
	for _, file := range f.Files {
		if !file.Generated && file.Component != "unclassified" {
			total += float64(file.Additions + file.Deletions)
		}
	}
	assert.InDelta(t, 100*unclassified/total, f.Summary.UnclassifiedLinesPct, 0.01)
}

func TestDeterministic(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
	repo, m := fixtureRepo(t), testMap(t)
	var outs [2][]byte
	for i := range outs {
		f, err := build(repo, "v1", "v2", m, "dev")
		require.NoError(t, err)
		outs[i], err = json.Marshal(f)
		require.NoError(t, err)
	}
	assert.Equal(t, string(outs[0]), string(outs[1]))
}

func TestGlobPrecedence(t *testing.T) {
	rules, _, err := loadComponentMap(testMap(t))
	require.NoError(t, err)
	for path, want := range map[string]string{
		"pkg/apis/v3/types.go": "api-types",
		"pkg/apis/go.mod":      "api-types",
		"go.mod":               "build-release",
		"pkg/client/go.mod":    "build-release",
		"pkg/rbac/x.go":        "rbac",
		"pkgx/a.go":            "unclassified",
	} {
		assert.Equal(t, want, classify(rules, path), path)
	}

	re, err := globRegexp("pkg/*.go")
	require.NoError(t, err)
	assert.True(t, re.MatchString("pkg/a.go"))
	assert.False(t, re.MatchString("pkg/a/b.go"))
}

func TestRancherPathsMapLoads(t *testing.T) {
	rules, _, err := loadComponentMap("../components/rancher-paths.yaml")
	require.NoError(t, err)
	for path, want := range map[string]string{
		"pkg/apis/go.mod": "build-release",
		"pkg/apis/management.cattle.io/v3/authn_types.go":       "api-types",
		"pkg/controllers/management/auth/crtb_handler.go":       "rbac",
		"pkg/controllers/management/auth/auth_config.go":        "auth",
		"pkg/controllers/management/eks/eks_cluster_handler.go": "hosted-providers",
		"pkg/api/steve/proxy/proxy.go":                          "k8s-proxy",
		"pkg/api/steve/aggregation/x.go":                        "steve-api",
		"tests/v2prov/tests/cluster_test.go":                    "upstream-tests",
		"tests/go.mod":                                          "upstream-tests",
		"chart/values.yaml":                                     "upgrade",
	} {
		assert.Equal(t, want, classify(rules, path), path)
	}
}

func TestParsePins(t *testing.T) {
	docker := "FROM --platform=$BUILDPLATFORM registry.suse.com/bci/golang:1.26.10 AS go-builder\nENV CATTLE_K3S_VERSION=v1.35.9+k3s1\nENV CATTLE_K3S_CHECKSUM=abc\nARG VERSION=${TAG}\nFROM ${BASE}\n"
	assert.Equal(t, map[string]string{
		"package/Dockerfile:FROM registry.suse.com/bci/golang": "1.26.10",
		"package/Dockerfile:CATTLE_K3S_VERSION":                "v1.35.9+k3s1",
	}, parsePins("package/Dockerfile", docker))
	assert.Equal(t, map[string]string{"build.yaml:webhookVersion": "109.0.8+up0.10.13"},
		parsePins("build.yaml", "webhookVersion: 109.0.8+up0.10.13\n"))
	assert.Equal(t, map[string]string{"scripts/package-env:CLUSTER_API_CONTROLLER_TAG": "v1.12.7"},
		parsePins("scripts/package-env", "CLUSTER_API_CONTROLLER_TAG=v1.12.7\nIMAGE=${REPO}/rancher:${TAG}\n"))
}

func TestParseGoModReplace(t *testing.T) {
	mod := "module x\n\ngo 1.26.10\ntoolchain go1.26.10\n\nreplace k8s.io/api => k8s.io/api v0.35.6\nreplace (\n\tgithub.com/crewjam/saml => github.com/rancher/saml v0.4.14\n\tgithub.com/rancher/rancher/pkg/apis => ./pkg/apis\n)\n\nrequire k8s.io/api v0.35.0\n"
	assert.Equal(t, map[string]string{
		"go.mod:go":                           "1.26.10",
		"go.mod:toolchain":                    "go1.26.10",
		"k8s.io/api":                          "v0.35.6",
		"github.com/crewjam/saml":             "github.com/rancher/saml v0.4.14",
		"github.com/rancher/rancher/pkg/apis": "./pkg/apis",
	}, parseGoMod(mod))
}
