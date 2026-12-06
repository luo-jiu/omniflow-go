package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStorageDistributionCLI(t *testing.T) {
	t.Setenv("OMNIFLOW_LANG", "zh-CN")
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "session")
	for _, tc := range []struct {
		name, group, response, wantKey string
		wantFiles, wantBytes           int
		wantFailure                    bool
	}{
		{"migration wire", "", `{"byProvider":[{"provider":"mac","file_count":1,"total_bytes":90}]}`, "byProvider", 1, 90, false},
		{"camel case", "", `{"byProvider":[{"provider":"mac","fileCount":1,"totalBytes":90}]}`, "byProvider", 1, 90, false},
		{"logical files", "bucket", `{"byBucket":[{"provider":"mac","bucket":"docs","fileCount":2,"totalBytes":180,"unknownSizeFileCount":0}],"subfolderCount":3}`, "byBucket", 2, 180, false},
		{"empty directory", "bucket", `{"byBucket":[],"subfolderCount":0}`, "byBucket", 0, 0, false},
		{"before subfolder counts", "bucket", `{"byBucket":[]}`, "byBucket", 0, 0, false},
		{"old server", "bucket", `{"byProvider":[]}`, "", 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/api/v1/libraries/3/storage-distribution" ||
					r.URL.Query().Get("nodeId") != "18" || r.URL.Query().Get("groupBy") != tc.group {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				fmt.Fprintf(w, `{"code":"0","data":%s}`, tc.response)
			}))
			t.Cleanup(server.Close)
			t.Setenv(envBaseURL, server.URL)
			args := []string{"storage", "distribution", "--library-id", "3", "--node-id", "18", "--json"}
			if tc.group != "" {
				args = append(args, "--group-by", tc.group)
			}
			var out, stderr bytes.Buffer
			code := NewApp(&out, &stderr).Run(args)
			if tc.wantFailure {
				if code == 0 || !strings.Contains(stderr.String(), "未返回") {
					t.Fatal(code, stderr.String())
				}
				return
			}
			if code != 0 {
				t.Fatal(stderr.String())
			}
			var result map[string]json.RawMessage
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			var source map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.response), &source); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(result["subfolderCount"], source["subfolderCount"]) {
				t.Fatalf("subfolderCount: got %s, want %s", result["subfolderCount"], source["subfolderCount"])
			}
			var entries []map[string]any
			if err := json.Unmarshal(result[tc.wantKey], &entries); err != nil {
				t.Fatal(err)
			}
			if entries == nil {
				t.Fatalf("missing group %s: %s", tc.wantKey, &out)
			}
			if tc.wantFiles == 0 {
				if len(entries) != 0 {
					t.Fatal(entries)
				}
				return
			}
			if len(entries) != 1 || entries[0]["fileCount"] != float64(tc.wantFiles) || entries[0]["totalBytes"] != float64(tc.wantBytes) {
				t.Fatal(entries)
			}
		})
	}
}
