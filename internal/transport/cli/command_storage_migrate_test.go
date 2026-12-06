package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStorageMigrateCLI(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "session")
	const base = "/api/v1/migration/tasks"
	const batchPlan = `{"plannedObjects":1,"plannedBytes":200,"tasks":[]}`
	const batchReceipt = `{"plannedObjects":1,"plannedBytes":200,"tasks":[{"id":"task-18","libraryId":3,"rootNodeId":18,"targetProvider":"mac"}]}`
	for _, tc := range []struct {
		name, locale, selector, ids, path string
		body, data, want                  string
		dryRun, jsonOut                   bool
	}{
		{"single unchanged", "en-US", "--node-id", "18", base,
			`{"libraryId":3,"rootNodeId":18,"targetProvider":"mac"}`,
			`{"plannedObjects":1,"plannedBytes":200,"targetProvider":"mac","task":{"id":"single-task"}}`,
			`"id": "single-task"`, false, true},
		{"batch preview", "en-US", "--node-ids", "18, 21", base + "/batch",
			`{"libraryId":3,"rootNodeIds":[18,21],"targetProvider":"mac"}`,
			`{"dryRun":true,"result":` + batchPlan + `}`, "Migration preview for mac (objects=1, bytes=200)", true, false},
		{"batch execute", "zh-CN", "--node-ids", "18,21", base + "/batch",
			`{"libraryId":3,"rootNodeIds":[18,21],"targetProvider":"mac"}`,
			batchReceipt, "1 个迁移任务，共 1 个对象（200 字节）", false, false},
		{"batch json", "en-US", "--node-ids", "18,21", base + "/batch",
			`{"libraryId":3,"rootNodeIds":[18,21],"targetProvider":"mac"}`,
			batchReceipt, `"id": "task-18"`, false, true},
		{"no eligible objects", "zh-CN", "--node-ids", "18,21", base + "/batch",
			`{"libraryId":3,"rootNodeIds":[18,21],"targetProvider":"mac"}`,
			`{"plannedObjects":0,"plannedBytes":0,"tasks":[]}`, `"tasks": []`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			t.Setenv("OMNIFLOW_LANG", tc.locale)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPost || r.URL.Path != tc.path ||
					r.Header.Get("Authorization") != "Bearer session" || r.Header.Get("username") != "tester" ||
					(r.URL.Query().Get("dryRun") == "true") != tc.dryRun {
					t.Errorf("unexpected migration request %s %s", r.Method, r.URL)
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != tc.body {
					t.Errorf("body %s, error %v", body, err)
				}
				fmt.Fprintf(w, `{"code":"0","data":%s}`, tc.data)
			}))
			t.Cleanup(server.Close)
			t.Setenv(envBaseURL, server.URL)
			args := []string{"storage", "migrate", "--library-id", "3", tc.selector, tc.ids, "--target-provider", "mac"}
			if tc.dryRun {
				args = append(args, "--dry-run")
			}
			if tc.jsonOut {
				args = append(args, "--json")
			}
			var stdout, stderr bytes.Buffer
			if code := NewApp(&stdout, &stderr).Run(args); code != 0 || !strings.Contains(stdout.String(), tc.want) || calls != 1 {
				t.Fatalf("code=%d requests=%d stdout=%s stderr=%s", code, calls, &stdout, &stderr)
			}
			if tc.jsonOut && !json.Valid(stdout.Bytes()) {
				t.Fatal("invalid JSON output", stdout.String())
			}
		})
	}
}

func TestStorageMigrateRejectsInvalidSelection(t *testing.T) {
	for _, locale := range []string{"en-US", "zh-CN"} {
		t.Setenv("OMNIFLOW_LANG", locale)
		for _, selector := range [][]string{
			nil, {"--node-id", "18", "--node-ids", "21"}, {"--node-ids", ""}, {"--node-ids", "18,,21"},
			{"--node-ids", "0,21"}, {"--node-ids", "18,invalid"}, {"--node-id", "0", "--node-ids", "21"},
		} {
			var stdout, stderr bytes.Buffer
			args := append([]string{"storage", "migrate", "--library-id", "3", "--target-provider", "mac"}, selector...)
			if code := NewApp(&stdout, &stderr).Run(args); code == 0 || !strings.Contains(stderr.String(), "--node-ids") {
				t.Fatalf("%s %v: code=%d stderr=%s", locale, selector, code, &stderr)
			}
		}
	}
}
