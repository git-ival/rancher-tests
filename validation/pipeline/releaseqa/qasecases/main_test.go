package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	upstream "github.com/qase-tms/qase-go/qase-api-client"
	"github.com/rancher/tests/actions/qase"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pages are GET /case/RM responses by offset, shaped like the Qase API.
var pages = map[string]string{
	"0": `{"status": true, "result": {"total": 3, "filtered": 3, "count": 2, "entities": [
	  {"id": 7, "title": "Create role", "automation": 2, "suite_id": 4,
	   "custom_fields": [{"id": 15, "value": "TestCreateRole"}, {"id": 16, "value": "pit"}]},
	  {"id": 3, "title": "Manual check", "automation": 0, "suite_id": null, "custom_fields": [{"id": 15, "value": null}]}]}}`,
	"2": `{"status": true, "result": {"total": 3, "filtered": 3, "count": 1, "entities": [
	  {"id": 5, "title": "Other", "automation": 2, "suite_id": 4, "custom_fields": []}]}}`,
	"3": `{"status": true, "result": {"total": 3, "filtered": 3, "count": 0, "entities": []}}`,
}

func testClient(t *testing.T) *upstream.APIClient {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "secret", r.Header.Get("Token"))
		assert.Equal(t, strconv.Itoa(requestLimit), r.URL.Query().Get("limit"))
		page, ok := pages[r.URL.Query().Get("offset")]
		if !ok || r.URL.Path != "/v1/case/RM" {
			http.Error(w, `{"status": false}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, page)
	}))
	t.Cleanup(srv.Close)
	t.Setenv(qase.QaseTokenEnvVar, "secret")
	client := qase.SetupQaseClient().Client
	client.GetConfig().Servers = upstream.ServerConfigurations{{URL: srv.URL + "/v1"}}
	return client
}

func TestFetchCases(t *testing.T) {
	client := testClient(t)
	suite := int64(4)

	cases, err := fetchCases(client, "RM", "")
	require.NoError(t, err)
	assert.Equal(t, []Case{
		{ID: 3, Title: "Manual check", Automation: 0},
		{ID: 5, Title: "Other", Automation: 2, SuiteID: &suite},
		{ID: 7, Title: "Create role", AutomationTestName: "TestCreateRole", Automation: 2, SuiteID: &suite},
	}, cases)

	cases, err = fetchCases(client, "RM", "pit")
	require.NoError(t, err)
	require.Len(t, cases, 1)
	assert.Equal(t, int64(7), cases[0].ID)

	_, err = fetchCases(client, "XX", "")
	assert.Error(t, err)
}

func TestWriteSnapshotDeterministic(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "0")
	cases, err := fetchCases(testClient(t), "RM", "")
	require.NoError(t, err)
	var outs [2][]byte
	for i := range outs {
		p := filepath.Join(t.TempDir(), "qase-cases.json")
		require.NoError(t, writeSnapshot(p, t.TempDir(), "RM", cases))
		outs[i], err = os.ReadFile(p)
		require.NoError(t, err)
	}
	assert.True(t, bytes.Equal(outs[0], outs[1]))
	out := string(outs[0])
	assert.Contains(t, out, `"schema": "qase-cases/v1"`)
	assert.Contains(t, out, `"name": "qase:RM"`)
	assert.Contains(t, out, `"version": "dev"`) // temp dir is no git repo
	assert.Contains(t, out, `"created_at": "1970-01-01T00:00:00Z"`)
	assert.Contains(t, out, `"suite_id": null`)
	assert.NotContains(t, out, "secret")
}
