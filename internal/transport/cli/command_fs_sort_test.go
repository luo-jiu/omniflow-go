package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func runSortFixture(t *testing.T, args string) (int, string, string) {
	t.Helper()
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "fixture")
	var stdout, stderr bytes.Buffer
	code := NewApp(&stdout, &stderr).Run(strings.Fields("fs sort " + args))
	return code, stdout.String(), stderr.String()
}

func TestFSSortScope(t *testing.T) {
	for _, tc := range []struct {
		name, args, request, query, summary string
	}{
		{"selection", "--parent-id 9 --by name --node-ids 13,10,12 --dry-run --json",
			`{"libraryId":3,"by":"name","direction":"asc","nodeIds":[13,10,12]}`, "dryRun=true", ""},
		{"folder", "--parent-path / --by createdAt --direction desc",
			`{"libraryId":3,"by":"createdAt","direction":"desc"}`, "", "已完成目录 9 的排序"},
		{"preview", "--parent-id 9 --by updatedAt --dry-run",
			`{"libraryId":3,"by":"updatedAt","direction":"asc"}`, "dryRun=true", "预演目录 9 的排序"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const result = `{"libraryId":3,"parentId":9,"sortedCount":3,"changedCount":2}`
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" && r.URL.Path == "/api/v1/nodes/metadata/query" && tc.name == "folder" {
					io.WriteString(w, `{"code":"0","data":{"root":{"id":9,"type":"dir","libraryId":3}}}`)
					return
				}
				if r.Method != "PATCH" || r.URL.Path != "/api/v1/nodes/9/children/sort" || r.URL.RawQuery != tc.query {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				var got, want map[string]any
				if json.NewDecoder(r.Body).Decode(&got) != nil || json.Unmarshal([]byte(tc.request), &want) != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("request = %v, want %s", got, tc.request)
				}
				io.WriteString(w, `{"code":"0","data":`+result+`}`)
			}))
			defer server.Close()
			t.Setenv(envBaseURL, server.URL)
			t.Setenv("OMNIFLOW_LANG", "zh-CN")
			code, out, stderr := runSortFixture(t, "--library-id 3 "+tc.args)
			if code != 0 || stderr != "" || !strings.Contains(out, tc.summary) {
				t.Fatalf("%d %s %s", code, out, stderr)
			}
			if tc.summary == "" {
				var got, want map[string]int
				if json.Unmarshal([]byte(out), &got) != nil || json.Unmarshal([]byte(result), &want) != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("unexpected JSON %s", out)
				}
			}
		})
	}
}

func TestFSSortRejectsInvalidScopeBeforeRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid scope reached server", r.URL)
		w.WriteHeader(400)
	}))
	defer server.Close()
	t.Setenv(envBaseURL, server.URL)
	t.Setenv("OMNIFLOW_LANG", "en-US")
	for _, args := range []string{
		"--parent-id 9", "--parent-id 9 --by size", "--parent-id 9 --by name --direction up",
		"--by name", "--parent-id 9 --parent-path / --by name", "--parent-id 0 --by name",
		"--parent-path / --by name --node-ids=", "--parent-id 9 --by name --node-ids 11",
		"--parent-id 9 --by name --node-ids 11,0", "--parent-id 9 --by name --node-ids 11,11",
		"--parent-id 9 --by name --node-ids 11,,12", "--parent-id 9 --by name --node-ids 11,bad",
		"--parent-id 9 --by name --node-ids 11,12 --node-ids 13,14",
	} {
		code, out, stderr := runSortFixture(t, "--library-id 3 "+args)
		if code == 0 || out != "" || !strings.Contains(stderr, "--") {
			t.Errorf("args %s: %d %s %s", args, code, out, stderr)
		}
	}
}

func TestFSSortConflictAndMissingReceipt(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{409, `{"code":"A000001","message":"conflict","request_id":"test-sort"}`, "http=409 request_id=test-sort"},
		{200, `{"code":"0","data":null}`, "Could not confirm"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		}))
		t.Setenv(envBaseURL, server.URL)
		t.Setenv("OMNIFLOW_LANG", "en-US")
		code, out, stderr := runSortFixture(t, "--library-id 3 --parent-id 9 --by name --node-ids 11,10")
		server.Close()
		if code == 0 || out != "" || !strings.Contains(stderr, "of fs ls") || !strings.Contains(stderr, tc.want) {
			t.Errorf("unexpected diagnostic %d %s %s", code, out, stderr)
		}
	}
}
