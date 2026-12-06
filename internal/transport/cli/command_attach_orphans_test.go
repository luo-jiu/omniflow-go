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

func TestAttachOrphansSessionAndAggregateResult(t *testing.T) {
	const folder = "Recovered 资料"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/libraries/42/storage-orphans/attach" ||
			r.Header.Get("Authorization") != "Bearer fixture-token" || r.Header.Get(sessionTestHeader) != "fixture-proof" {
			t.Error("incorrect path, method or library authorization")
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 1 || body["folderName"] != folder {
			t.Errorf("unexpected body: %v", body)
		}
		switch r.URL.RawQuery {
		case "dryRun=true":
			fmt.Fprint(w, `{"code":"0","data":{"dryRun":true,"result":{"attached":3,"skipped":1,"bytes":256,"dryRun":true}}}`)
		case "":
			fmt.Fprint(w, `{"code":"0","data":{"attached":3,"skipped":1,"bytes":256,"folderId":123,"dryRun":false}}`)
		default:
			t.Errorf("unexpected query %q", r.URL.RawQuery)
		}
	}))
	defer api.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envUsername, "fixture-user")
	t.Setenv(envToken, "fixture-token")
	t.Setenv(envBaseURL, api.URL)
	for _, lang := range []string{"zh-CN", "en-US"} {
		t.Setenv("OMNIFLOW_LANG", lang)
		var out, diag bytes.Buffer
		app := NewApp(&out, &diag)
		app.authorization = &cliAuthorization{
			session: Session{Username: "fixture-user", Token: "fixture-token", BaseURL: api.URL},
			token:   "fixture-proof", ctx: context.Background(),
		}
		for _, dry := range []bool{true, false} {
			args := []string{"storage", "attach-orphans", "--library-id", "42", "--folder-name", folder, "--json"}
			if dry {
				args = append(args, "--dry-run")
			}
			out.Reset()
			if app.Run(args) != 0 {
				t.Fatal(diag.String())
			}
			var result attachOrphansResult
			if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.DryRun != dry ||
				result.Attached != 3 || result.Bytes != 256 || result.Skipped != 1 || (result.FolderID == 0) != dry {
				t.Fatalf("unexpected output: %s", out.String())
			}
		}
		diag.Reset()
		if app.Run([]string{"storage", "attach-orphans", "--library-id", "42"}) == 0 ||
			!strings.Contains(diag.String(), "--folder-name") {
			t.Fatalf("missing folder accepted: %s", diag.String())
		}
	}
}
