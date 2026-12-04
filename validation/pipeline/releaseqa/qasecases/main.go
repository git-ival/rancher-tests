// Command qase-cases writes a qase-cases/v1 snapshot of the cases in a Qase
// project, for catalog-scan --qase-cases. See README.md.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	upstream "github.com/qase-tms/qase-go/qase-api-client"
	"github.com/rancher/tests/actions/qase"
)

// Doc: https://developers.qase.io/reference/get-cases
const requestLimit = 100

type Provenance struct {
	Schema    string   `json:"schema"`
	Producer  Producer `json:"producer"`
	Sources   []Source `json:"sources"`
	Inputs    []Input  `json:"inputs"`
	Model     *string  `json:"model"`
	CreatedAt string   `json:"created_at"`
}

type Producer struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Source struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
}

type Input struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

type Snapshot struct {
	Provenance Provenance `json:"provenance"`
	Project    string     `json:"project"`
	Cases      []Case     `json:"cases"`
}

type Case struct {
	ID                 int64  `json:"id"`
	Title              string `json:"title"`
	AutomationTestName string `json:"automation_test_name"`
	Automation         int32  `json:"automation"`
	SuiteID            *int64 `json:"suite_id"`
}

func main() {
	out := flag.String("out", "", "output file, e.g. qase-cases.json")
	root := flag.String("root", ".", "rancher/tests checkout, for provenance")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "qase-cases: --out is required")
		os.Exit(2)
	}
	if os.Getenv(qase.QaseTokenEnvVar) == "" {
		fmt.Fprintf(os.Stderr, "qase-cases: %s is not set\n", qase.QaseTokenEnvVar)
		os.Exit(2)
	}
	// Same project default and filter as reporter-v2.
	project := os.Getenv(qase.ProjectIDEnvVar)
	if project == "" {
		project = qase.RancherManagerProjectID
	}
	cases, err := fetchCases(qase.SetupQaseClient().Client, project, os.Getenv("QASE_CUSTOM_FIELD_FILTER"))
	if err == nil {
		err = writeSnapshot(*out, *root, project, cases)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "qase-cases:", err)
		os.Exit(1)
	}
}

// fetchCases pages through every case of project like reporter-v2
// getAllAutomationTestCases, keeping the cases that pass the custom field filter.
func fetchCases(client *upstream.APIClient, project, filter string) ([]Case, error) {
	cases := []Case{}
	for offset := 0; ; {
		resp, _, err := client.CasesAPI.GetCases(context.TODO(), project).Offset(int32(offset)).Limit(requestLimit).Execute()
		if err != nil {
			return nil, fmt.Errorf("get cases of %s at offset %d: %w", project, offset, err)
		}
		if resp.Result == nil || len(resp.Result.Entities) == 0 {
			break
		}
		for _, tc := range resp.Result.Entities {
			if tc.Id == nil {
				continue
			}
			if filter != "" && !hasCustomFieldValue(tc.CustomFields, filter) {
				continue
			}
			cases = append(cases, Case{
				ID:                 *tc.Id,
				Title:              tc.GetTitle(),
				AutomationTestName: getAutomationTestName(tc.CustomFields),
				Automation:         tc.GetAutomation(),
				SuiteID:            tc.SuiteId.Get(),
			})
		}
		offset += len(resp.Result.Entities)
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].ID < cases[j].ID })
	return cases, nil
}

// getAutomationTestName and hasCustomFieldValue mirror reporter-v2, with nil checks.
func getAutomationTestName(fields []upstream.CustomFieldValue) string {
	for _, f := range fields {
		if f.Id != nil && *f.Id == qase.AutomationTestNameID && f.Value != nil {
			return *f.Value
		}
	}
	return ""
}

func hasCustomFieldValue(fields []upstream.CustomFieldValue, want string) bool {
	for _, f := range fields {
		if f.Value != nil && *f.Value == want {
			return true
		}
	}
	return false
}

func writeSnapshot(out, root, project string, cases []Case) error {
	payload, err := json.Marshal(cases)
	if err != nil {
		return err
	}
	created := time.Now().UTC()
	if s := os.Getenv("SOURCE_DATE_EPOCH"); s != "" {
		sec, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return fmt.Errorf("SOURCE_DATE_EPOCH: %w", err)
		}
		created = time.Unix(sec, 0).UTC()
	}
	sha := git(root, "rev-parse", "HEAD")
	version := sha
	if version == "" {
		version = "dev"
	}
	sum := sha256.Sum256(payload)
	snap := Snapshot{
		Provenance: Provenance{
			Schema:    "qase-cases/v1",
			Producer:  Producer{Name: "qase-cases", Version: version},
			Sources:   []Source{{Repo: "rancher/tests", Ref: "", SHA: sha}},
			Inputs:    []Input{{Name: "qase:" + project, SHA256: hex.EncodeToString(sum[:])}},
			CreatedAt: created.Format(time.RFC3339),
		},
		Project: project,
		Cases:   cases,
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(out, append(data, '\n'), 0o644)
}

// git returns trimmed stdout, or "" when git fails.
func git(dir string, args ...string) string {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
