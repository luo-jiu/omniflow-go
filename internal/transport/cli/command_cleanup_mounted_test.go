package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMountedCleanupSessionPreviewAndExecution(t *testing.T) {
	plan := strings.Repeat("a", 64)
	requests := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var req mountedCleanupRequest
		if r.Method != "POST" || r.URL.Path != "/api/v1/libraries/42/storage-orphans/cleanup-mounted" ||
			r.Header.Get(sessionTestHeader) != "fixture-proof" || r.Header.Get("Authorization") != "Bearer fixture-token" ||
			json.NewDecoder(r.Body).Decode(&req) != nil || req.FolderID != 100 ||
			req.DeleteBytesFrom != "A" || req.KeepBytesFrom != "B" {
			t.Error("incorrect request, identity or scope")
		}
		result := mountedCleanupResult{Plan: plan, Files: 3, CatalogRecords: 2, LocalObjects: 1, LocalBytes: 2,
			RetainedObjects: 1, RetainedBytes: 4, SharedObjects: 1}
		switch r.URL.RawQuery {
		case "dryRun=true":
			if req.Plan != "" {
				t.Error("preview supplied a plan")
			}
			result.DryRun = true
			payload, _ := json.Marshal(result)
			fmt.Fprintf(w, `{"code":"0","data":{"dryRun":true,"result":%s}}`, payload)
		case "dryRun=false":
			if req.Plan != plan {
				t.Error("wrong plan")
			}
			payload, _ := json.Marshal(result)
			fmt.Fprintf(w, `{"code":"0","data":%s}`, payload)
		default:
			t.Error("expected explicit mode")
		}
	}))
	defer api.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envUsername, "fixture-user")
	t.Setenv(envToken, "fixture-token")
	t.Setenv(envBaseURL, api.URL)
	args := []string{"storage", "cleanup-mounted", "--library-id", "42", "--folder-id", "100", "--delete-bytes-from", "A", "--keep-bytes-from", "B"}
	for _, lang := range []string{"en-US", "zh-CN"} {
		t.Setenv("OMNIFLOW_LANG", lang)
		var out, diag bytes.Buffer
		app := NewApp(&out, &diag)
		app.authorization = &cliAuthorization{session: Session{Username: "fixture-user", Token: "fixture-token", BaseURL: api.URL}, token: "fixture-proof", ctx: context.Background()}
		for _, bad := range [][]string{nil, {"--dry-run", "--plan", plan}, {"--plan", "x"}, {"--plan", strings.Repeat("X", 64)}, {"--dry-run", "--keep-bytes-from", "a"}} {
			n := requests
			if app.Run(append(append([]string(nil), args...), bad...)) == 0 || requests != n {
				t.Fatalf("unsafe flags accepted: %v", bad)
			}
		}
		for _, mode := range [][]string{{"--dry-run"}, {"--plan", plan}} {
			out.Reset()
			diag.Reset()
			full := append(append([]string(nil), args...), mode...)
			if app.Run(append(full, "--json")) != 0 {
				t.Fatal(diag.String())
			}
			var got mountedCleanupResult
			if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Plan != plan || got.LocalObjects != 1 ||
				got.SharedObjects != 1 || got.DryRun != (mode[0] == "--dry-run") {
				t.Fatal(out.String())
			}
		}
	}
}
