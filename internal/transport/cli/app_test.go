package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestRunLibraryGetSuccessJSON(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "test-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/v1/libraries/42" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.RequestURI())
		}
		if r.Header.Get("username") != "tester" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing library read credentials")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":"0","data":{"id":42,"userId":7,"name":"素材库","starred":true}}`)
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	args := []string{"lib", "get", "--base-url", server.URL, "--library-id", "42", "--json"}
	if code := NewApp(&stdout, &stderr).Run(args); code != 0 {
		t.Fatalf("lib get exited %d: %s", code, stderr.String())
	}
	var summary Library
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary != (Library{ID: 42, UserID: 7, Name: "素材库", Starred: true}) {
		t.Fatalf("unexpected library summary: %+v", summary)
	}
}

func TestRunLibraryTreeRevision(t *testing.T) {
	t.Setenv(envToken, "test-token")
	t.Setenv(envUsername, "tester")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/libraries/42/tree-revision" ||
			r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected revision request %s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, `{"code":"0","data":{"treeRevision":"9007199254740993","labelRevision":"8"}}`)
	}))
	defer server.Close()
	t.Setenv(envBaseURL, server.URL)
	var stdout, stderr bytes.Buffer
	app := NewApp(&stdout, &stderr)
	if code := app.Run([]string{"lib", "tree-revision", "--library-id", "42", "--json"}); code != 0 {
		t.Fatal(stderr.String())
	}
	var result LibraryTreeRevision
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result != (LibraryTreeRevision{"9007199254740993", "8"}) {
		t.Fatalf("unexpected revision: %s", stdout.String())
	}
	if code := app.Run([]string{"lib", "tree-revision"}); code == 0 {
		t.Fatal("expected missing library ID to fail")
	}
}

func TestRunFSWriteHelpAndInvalidArguments(t *testing.T) {
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	app := NewApp(stdout, stderr)
	if code := app.Run([]string{"help", "fs", "write"}); code != 0 {
		t.Fatalf("help failed: %s", stderr)
	}
	if !strings.Contains(stdout.String(), "--expected-storage-key") || !strings.Contains(stdout.String(), "--dry-run") {
		t.Fatalf("incomplete help: %s", stdout)
	}
	for _, args := range [][]string{{"fs", "write"}, {"fs", "write", "unexpected"}} {
		if app.Run(args) == 0 {
			t.Fatalf("invalid args accepted: %v", args)
		}
	}
}

func TestRunHelpAuth(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)
	app.locale = enUS

	exitCode := app.Run([]string{"help", "auth"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}

	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}

	output := stdout.String()
	if !strings.Contains(output, "Authentication commands") {
		t.Fatalf("expected auth help content, got: %s", output)
	}
	if !strings.Contains(output, "login") {
		t.Fatalf("expected auth subcommand list, got: %s", output)
	}
}

func TestRunUnknownTopCommand(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)
	app.locale = enUS

	exitCode := app.Run([]string{"unknown"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}

	output := stderr.String()
	if !strings.Contains(output, "unknown command") {
		t.Fatalf("expected unknown command message, got: %s", output)
	}
}

func TestRunConfigShowRejectsExtraArgs(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)
	app.locale = enUS

	exitCode := app.Run([]string{"config", "show", "unexpected"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}

	if !strings.Contains(stderr.String(), "unexpected arguments") {
		t.Fatalf("expected unexpected arguments error, got: %s", stderr.String())
	}
}

func TestRunHelpFSContainsMkdir(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "fs"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "mkdir") {
		t.Fatalf("expected mkdir in fs help, got: %s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "mv") {
		t.Fatalf("expected mv in fs help, got: %s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "rm") {
		t.Fatalf("expected rm in fs help, got: %s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "recycle") {
		t.Fatalf("expected recycle in fs help, got: %s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "archive") {
		t.Fatalf("expected archive in fs help, got: %s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "path") {
		t.Fatalf("expected path in fs help, got: %s", stdout.String())
	}
}

func TestRunHelpBrowserMapContainsSubcommands(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "browser-map"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "resolve") {
		t.Fatalf("expected resolve in browser-map help, got: %s", out)
	}
	if !strings.Contains(out, "create") {
		t.Fatalf("expected create in browser-map help, got: %s", out)
	}
	if !strings.Contains(out, "update") {
		t.Fatalf("expected update in browser-map help, got: %s", out)
	}
	if !strings.Contains(out, "rm") {
		t.Fatalf("expected rm in browser-map help, got: %s", out)
	}
}

func TestRunHelpBrowserBookmarkContainsSubcommands(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "browser-bookmark"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "tree") {
		t.Fatalf("expected tree in browser-bookmark help, got: %s", out)
	}
	if !strings.Contains(out, "match") {
		t.Fatalf("expected match in browser-bookmark help, got: %s", out)
	}
	if !strings.Contains(out, "create") {
		t.Fatalf("expected create in browser-bookmark help, got: %s", out)
	}
	if !strings.Contains(out, "move") {
		t.Fatalf("expected move in browser-bookmark help, got: %s", out)
	}
	if !strings.Contains(out, "rm") {
		t.Fatalf("expected rm in browser-bookmark help, got: %s", out)
	}
	if !strings.Contains(out, "import") {
		t.Fatalf("expected import in browser-bookmark help, got: %s", out)
	}
}

func TestRunHelpResourceMonitorContainsSample(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "resource-monitor"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "sample") {
		t.Fatalf("expected sample in resource-monitor help, got: %s", stdout.String())
	}
}

func TestRunHelpFSRecycleContainsSubcommands(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "fs", "recycle"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "clear") {
		t.Fatalf("expected clear in recycle help, got: %s", out)
	}
	if !strings.Contains(out, "restore") {
		t.Fatalf("expected restore in recycle help, got: %s", out)
	}
	if !strings.Contains(out, "hard") {
		t.Fatalf("expected hard in recycle help, got: %s", out)
	}
}

func TestRunHelpFSPathContainsResolve(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "fs", "path"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "resolve") {
		t.Fatalf("expected resolve in fs path help, got: %s", out)
	}
}

func TestRunHelpFSArchiveContainsSubcommands(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "fs", "archive"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "batch-set-built-in-type") {
		t.Fatalf("expected batch-set-built-in-type in fs archive help, got: %s", out)
	}
}

func TestRunHelpLeafHidesExamplesByDefault(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)
	app.locale = enUS

	exitCode := app.Run([]string{"help", "fs", "mkdir"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}

	out := stdout.String()
	if !strings.Contains(out, "Tip:") {
		t.Fatalf("expected examples tip in leaf help, got: %s", out)
	}
	if strings.Contains(out, "Examples:") {
		t.Fatalf("did not expect examples by default, got: %s", out)
	}
}

func TestRunHelpLeafShowsExamplesWithFlag(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)
	app.locale = enUS

	exitCode := app.Run([]string{"help", "fs", "mkdir", "--examples"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}

	out := stdout.String()
	if !strings.Contains(out, "Examples:") {
		t.Fatalf("expected examples section, got: %s", out)
	}
	if !strings.Contains(out, "of fs mkdir --library-id") {
		t.Fatalf("expected mkdir example content, got: %s", out)
	}
}

func TestRunHelpFSMkdirContainsDryRunFlag(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "fs", "mkdir"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "--dry-run") {
		t.Fatalf("expected --dry-run in mkdir help, got: %s", stdout.String())
	}
}

func TestRunHelpFSMkdirContainsConflictPolicyFlag(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "fs", "mkdir"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "--conflict-policy") {
		t.Fatalf("expected --conflict-policy in mkdir help, got: %s", stdout.String())
	}
}

func TestRunHelpAuthLogoutContainsDryRunFlag(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "auth", "logout"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "--dry-run") {
		t.Fatalf("expected --dry-run in auth logout help, got: %s", stdout.String())
	}
}

func TestRunInlineHelpShowsExamplesWithFlag(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)
	app.locale = enUS

	exitCode := app.Run([]string{"fs", "rename", "--help", "--examples"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "Examples:") {
		t.Fatalf("expected examples section, got: %s", stdout.String())
	}
}

func TestRunFSMkdirRejectsMixedParentInputs(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"fs", "mkdir", "--library-id", "1", "--name", "docs", "--parent-id", "10", "--parent-path", "/docs"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--parent-id` and `--parent-path` cannot be used together") {
		t.Fatalf("expected mixed parent input error, got: %s", stderr.String())
	}
}

func TestRunFSMvRequiresNodeInput(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"fs", "mv", "--library-id", "1", "--new-parent-id", "2"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "one of `--node-id` or `--node-path` is required") {
		t.Fatalf("expected missing node input error, got: %s", stderr.String())
	}
}

func TestRunFSRmRequiresNodeInput(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"fs", "rm", "--library-id", "1"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "one of `--node-id` or `--path` is required") {
		t.Fatalf("expected missing rm node input error, got: %s", stderr.String())
	}
}

func TestRunFSRecycleRestoreRequiresNodeInput(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"fs", "recycle", "restore", "--library-id", "1"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--node-id` is required") {
		t.Fatalf("expected missing restore node input error, got: %s", stderr.String())
	}
}

func TestRunFSRecycleClearRequiresLibraryID(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"fs", "recycle", "clear"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--library-id` is required") {
		t.Fatalf("expected missing library id error, got: %s", stderr.String())
	}
}

func TestRunFSRecycleHardRequiresNodeInput(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"fs", "recycle", "hard", "--library-id", "1"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--node-id` is required") {
		t.Fatalf("expected missing hard node input error, got: %s", stderr.String())
	}
}

func TestRunFSArchiveBatchSetBuiltInTypeRequiresNodeID(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"fs", "archive", "batch-set-built-in-type"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--node-id` is required and must be greater than 0") {
		t.Fatalf("expected missing node id error, got: %s", stderr.String())
	}
}

func TestRunFSConfigureValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "rejects zero library",
			args: []string{"fs", "configure", "--node-id", "123", "--built-in-type", "COMIC", "--library-id", "0"},
			want: "`--library-id` must be positive",
		},
		{
			name: "rejects invalid version",
			args: []string{"fs", "configure", "--node-id", "123", "--built-in-type", "COMIC", "--expected-updated-at", "today"},
			want: "`--expected-updated-at` must be an RFC3339 timestamp",
		},
		{
			name: "requires node id",
			args: []string{"fs", "configure", "--built-in-type", "COMIC"},
			want: "`--node-id` is required",
		},
		{
			name: "requires configurable field",
			args: []string{"fs", "configure", "--node-id", "123"},
			want: "at least one of",
		},
		{
			name: "rejects invalid archive mode",
			args: []string{"fs", "configure", "--node-id", "123", "--archive-mode", "2"},
			want: "`--archive-mode` must be 0 or 1",
		},
		{
			name: "rejects invalid view meta",
			args: []string{"fs", "configure", "--node-id", "123", "--view-meta", "{"},
			want: "`--view-meta` must be a valid JSON object",
		},
		{
			name: "rejects empty view meta",
			args: []string{"fs", "configure", "--node-id", "123", "--view-meta", ""},
			want: "`--view-meta` must be a valid JSON object",
		},
		{
			name: "rejects non object view meta",
			args: []string{"fs", "configure", "--node-id", "123", "--view-meta", "[]"},
			want: "`--view-meta` must be a valid JSON object",
		},
		{
			name: "rejects extra args",
			args: []string{"fs", "configure", "--node-id", "123", "--built-in-type", "COMIC", "extra"},
			want: "unexpected argument",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stdout := &bytes.Buffer{}
			stderr := &bytes.Buffer{}
			app := NewApp(stdout, stderr)
			app.locale = enUS
			if exitCode := app.Run(tc.args); exitCode != 1 {
				t.Fatalf("unexpected exit code: %d", exitCode)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("expected %q, got: %s", tc.want, stderr.String())
			}
		})
	}
}

func TestRunBrowserMapResolveRequiresExt(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"browser-map", "resolve"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--ext` is required") {
		t.Fatalf("expected missing ext error, got: %s", stderr.String())
	}
}

func TestRunBrowserBookmarkMatchRequiresURL(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"browser-bookmark", "match"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--url` is required") {
		t.Fatalf("expected missing url error, got: %s", stderr.String())
	}
}

func TestRunBrowserBookmarkImportRequiresFile(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"browser-bookmark", "import"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--file` is required") {
		t.Fatalf("expected missing file error, got: %s", stderr.String())
	}
}

func TestRunResourceMonitorSampleRejectsNegativeLibraryID(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"resource-monitor", "sample", "--library-id", "-1"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--library-id` must be >= 0") {
		t.Fatalf("expected library id error, got: %s", stderr.String())
	}
}

func TestRunResourceMonitorSampleSuccessJSON(t *testing.T) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "token-123")

	originTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost {
			t.Fatalf("expected POST method, got %s", r.Method)
		}
		if r.URL.Path != "/api/v1/resource-monitor/samples" {
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("libraryId"); got != "7" {
			t.Fatalf("expected libraryId=7, got %q", got)
		}
		if got := r.URL.Query().Get("dryRun"); got != "true" {
			t.Fatalf("expected dryRun=true, got %q", got)
		}
		if got := r.Header.Get("username"); got != "tester" {
			t.Fatalf("expected username header to be set, got %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer token-123" {
			t.Fatalf("expected authorization header to be set, got %q", got)
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"code":"0","message":"ok","data":{"id":0,"dryRun":true,"actorId":"42","scope":"library","libraryId":7,"generatedAt":"2026-05-11T00:00:00Z","providerCount":1,"bucketCount":1,"objectCount":2,"fileRefCount":2,"physicalBytes":1024,"visibleObjectCount":1,"visibleFileRefCount":1,"visibleBytes":512,"recycleObjectCount":1,"recycleFileRefCount":1,"recycleBytes":512,"orphanObjectCount":0,"orphanBytes":0,"unmatchedCount":0,"legacyProviderCount":0,"probeTotal":2,"probeOk":2,"probeError":0,"probeUnknown":0,"createdAt":"2026-05-11T00:00:01Z"},"request_id":"req-resource-sample"}`)),
		}, nil
	})
	defer func() {
		http.DefaultTransport = originTransport
	}()

	exitCode := app.Run([]string{
		"resource-monitor", "sample",
		"--base-url", "http://example.test",
		"--library-id", "7",
		"--dry-run",
		"--json",
	})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d, stderr=%s", exitCode, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}

	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("expected valid JSON output, got err=%v output=%s", err, stdout.String())
	}
	if got["dryRun"] != true {
		t.Fatalf("expected dryRun=true, got %#v", got["dryRun"])
	}
	if got["scope"] != "library" {
		t.Fatalf("expected scope=library, got %#v", got["scope"])
	}
	if got["libraryId"] != float64(7) {
		t.Fatalf("expected libraryId=7, got %#v", got["libraryId"])
	}
	if got["physicalBytes"] != float64(1024) {
		t.Fatalf("expected physicalBytes=1024, got %#v", got["physicalBytes"])
	}
}

func TestRunBrowserMapCreateSuccessJSON(t *testing.T) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "token-123")

	originTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost {
			t.Fatalf("expected POST method, got %s", r.Method)
		}
		if r.URL.Path != "/api/v1/browser-file-mappings" {
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("dryRun"); got != "true" {
			t.Fatalf("expected dryRun=true, got %q", got)
		}
		if got := r.Header.Get("username"); got != "tester" {
			t.Fatalf("expected username header to be set, got %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer token-123" {
			t.Fatalf("expected authorization header to be set, got %q", got)
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"code":"0","message":"ok","data":{"id":3,"fileExt":"excalidraw","siteUrl":"https://excalidraw.com","ownerUserId":1,"createdAt":"2026-04-12T00:00:00Z","updatedAt":"2026-04-12T00:00:00Z"},"request_id":"req-browser-create"}`)),
		}, nil
	})
	defer func() {
		http.DefaultTransport = originTransport
	}()

	exitCode := app.Run([]string{
		"browser-map", "create",
		"--base-url", "http://example.test",
		"--ext", "excalidraw",
		"--url", "https://excalidraw.com",
		"--dry-run",
		"--json",
	})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d, stderr=%s", exitCode, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}

	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("expected valid JSON output, got err=%v output=%s", err, stdout.String())
	}
	if got["dryRun"] != true {
		t.Fatalf("expected dryRun=true, got %#v", got["dryRun"])
	}
	result, ok := got["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected result object, got %#v", got["result"])
	}
	if result["id"] != float64(3) {
		t.Fatalf("expected id=3, got %#v", result["id"])
	}
	if result["fileExt"] != "excalidraw" {
		t.Fatalf("expected fileExt=excalidraw, got %#v", result["fileExt"])
	}
}

func TestRunBrowserBookmarkCreateSuccessJSON(t *testing.T) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "token-123")

	originTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost {
			t.Fatalf("expected POST method, got %s", r.Method)
		}
		if r.URL.Path != "/api/v1/browser-bookmarks" {
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("dryRun"); got != "true" {
			t.Fatalf("expected dryRun=true, got %q", got)
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"code":"0","message":"ok","data":{"dryRun":true,"result":{"id":8,"ownerUserId":1,"kind":"url","title":"Example","url":"https://example.com","urlMatchKey":"https://example.com","sortOrder":1000,"createdAt":"2026-04-12T00:00:00Z","updatedAt":"2026-04-12T00:00:00Z"}},"request_id":"req-browser-bookmark-create"}`)),
		}, nil
	})
	defer func() {
		http.DefaultTransport = originTransport
	}()

	exitCode := app.Run([]string{
		"browser-bookmark", "create",
		"--base-url", "http://example.test",
		"--title", "Example",
		"--url", "https://example.com",
		"--dry-run",
		"--json",
	})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d, stderr=%s", exitCode, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}

	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("expected valid JSON output, got err=%v output=%s", err, stdout.String())
	}
	if got["dryRun"] != true {
		t.Fatalf("expected dryRun=true, got %#v", got["dryRun"])
	}
	result, ok := got["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected result object, got %#v", got["result"])
	}
	if result["id"] != float64(8) {
		t.Fatalf("expected id=8, got %#v", result["id"])
	}
	if result["title"] != "Example" {
		t.Fatalf("expected title=Example, got %#v", result["title"])
	}
}

func TestRunBrowserBookmarkImportSuccessJSON(t *testing.T) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "token-123")

	importFile, err := os.CreateTemp(t.TempDir(), "bookmark-import-*.json")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	if _, err := importFile.WriteString(`{"source":"chrome-local","items":[{"kind":"url","title":"Example","url":"https://example.com"}]}`); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	if err := importFile.Close(); err != nil {
		t.Fatalf("close temp file: %v", err)
	}

	originTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost {
			t.Fatalf("expected POST method, got %s", r.Method)
		}
		if r.URL.Path != "/api/v1/browser-bookmarks/import" {
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("dryRun"); got != "true" {
			t.Fatalf("expected dryRun=true, got %q", got)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"code":"0","message":"ok","data":{"dryRun":true,"result":{"importedCount":5}},"request_id":"req-browser-bookmark-import"}`)),
		}, nil
	})
	defer func() {
		http.DefaultTransport = originTransport
	}()

	exitCode := app.Run([]string{
		"browser-bookmark", "import",
		"--base-url", "http://example.test",
		"--file", importFile.Name(),
		"--dry-run",
		"--json",
	})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d, stderr=%s", exitCode, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}

	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("expected valid JSON output, got err=%v output=%s", err, stdout.String())
	}
	if got["dryRun"] != true {
		t.Fatalf("expected dryRun=true, got %#v", got["dryRun"])
	}
	result, ok := got["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected result object, got %#v", got["result"])
	}
	if result["importedCount"] != float64(5) {
		t.Fatalf("expected importedCount=5, got %#v", result["importedCount"])
	}
}

func TestRunFSArchiveBatchSetBuiltInTypeSuccessJSON(t *testing.T) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "token-123")

	originTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPatch {
			t.Fatalf("expected PATCH method, got %s", r.Method)
		}
		if r.URL.Path != "/api/v1/nodes/123/archive/built-in-type/batch-set" {
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("dryRun"); got != "true" {
			t.Fatalf("expected dryRun=true, got %q", got)
		}
		if got := r.Header.Get("username"); got != "tester" {
			t.Fatalf("expected username header to be set, got %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer token-123" {
			t.Fatalf("expected authorization header to be set, got %q", got)
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"code":"0","message":"ok","data":{"nodeId":123,"libraryId":1,"builtInType":"COMIC","totalChildren":5,"dirChildren":3,"updatedCount":2},"request_id":"req-1"}`)),
		}, nil
	})
	defer func() {
		http.DefaultTransport = originTransport
	}()

	exitCode := app.Run([]string{
		"fs", "archive", "batch-set-built-in-type",
		"--base-url", "http://example.test",
		"--node-id", "123",
		"--dry-run",
		"--json",
	})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d, stderr=%s", exitCode, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}

	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("expected valid JSON output, got err=%v output=%s", err, stdout.String())
	}
	if got["dryRun"] != true {
		t.Fatalf("expected dryRun=true, got %#v", got["dryRun"])
	}
	if got["nodeId"] != float64(123) {
		t.Fatalf("expected nodeId=123, got %#v", got["nodeId"])
	}
	if got["libraryId"] != float64(1) {
		t.Fatalf("expected libraryId=1, got %#v", got["libraryId"])
	}
	if got["builtInType"] != "COMIC" {
		t.Fatalf("expected builtInType=COMIC, got %#v", got["builtInType"])
	}
	if got["totalChildren"] != float64(5) {
		t.Fatalf("expected totalChildren=5, got %#v", got["totalChildren"])
	}
	if got["dirChildren"] != float64(3) {
		t.Fatalf("expected dirChildren=3, got %#v", got["dirChildren"])
	}
	if got["updatedCount"] != float64(2) {
		t.Fatalf("expected updatedCount=2, got %#v", got["updatedCount"])
	}
}

func TestRunFSConfigureSuccessJSON(t *testing.T) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "token-123")

	originTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPut {
			t.Fatalf("expected PUT method, got %s", r.Method)
		}
		if r.URL.Path != "/api/v1/nodes/123" {
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("dryRun"); got != "true" {
			t.Fatalf("expected dryRun=true, got %q", got)
		}

		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		if body["libraryId"] != float64(3) || body["expectedUpdatedAt"] != "2026-10-01T00:00:00.123456Z" || body["requireDirectory"] != true {
			t.Fatalf("missing conditions: %#v", body)
		}
		if body["builtInType"] != "COMIC" || body["archiveMode"] != float64(1) {
			t.Fatalf("unexpected configure body: %#v", body)
		}
		if body["viewMeta"] != `{"pageMode":"double"}` {
			t.Fatalf("unexpected viewMeta: %#v", body["viewMeta"])
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(
				`{"code":"0","message":"ok","data":{"dryRun":true},"request_id":"req-configure"}`,
			)),
		}, nil
	})
	defer func() {
		http.DefaultTransport = originTransport
	}()

	exitCode := app.Run([]string{
		"fs", "configure",
		"--base-url", "http://example.test",
		"--node-id", "123",
		"--library-id", "3",
		"--expected-updated-at", "2026-10-01T00:00:00.123456Z",
		"--require-directory",
		"--built-in-type", "comic",
		"--archive-mode", "1",
		"--view-meta", `{"pageMode":"double"}`,
		"--dry-run",
		"--json",
	})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d, stderr=%s", exitCode, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}

	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("expected valid JSON output, got err=%v output=%s", err, stdout.String())
	}
	if got["dryRun"] != true || got["ok"] != true || got["nodeId"] != float64(123) {
		t.Fatalf("unexpected configure output: %#v", got)
	}
	if got["builtInType"] != "COMIC" || got["archiveMode"] != float64(1) {
		t.Fatalf("unexpected configure output fields: %#v", got)
	}
}

func TestRunFSRecycleClearSuccessJSON(t *testing.T) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "token-123")

	originTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodDelete {
			t.Fatalf("expected DELETE method, got %s", r.Method)
		}
		if r.URL.Path != "/api/v1/nodes/recycle/library/7/clear" {
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("dryRun"); got != "true" {
			t.Fatalf("expected dryRun=true, got %q", got)
		}
		if got := r.Header.Get("username"); got != "tester" {
			t.Fatalf("expected username header to be set, got %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer token-123" {
			t.Fatalf("expected authorization header to be set, got %q", got)
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"code":"0","message":"ok","data":{"clearedCount":4},"request_id":"req-clear"}`)),
		}, nil
	})
	defer func() {
		http.DefaultTransport = originTransport
	}()

	exitCode := app.Run([]string{
		"fs", "recycle", "clear",
		"--base-url", "http://example.test",
		"--library-id", "7",
		"--dry-run",
		"--json",
	})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d, stderr=%s", exitCode, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr output, got: %s", stderr.String())
	}

	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("expected valid JSON output, got err=%v output=%s", err, stdout.String())
	}
	if got["dryRun"] != true {
		t.Fatalf("expected dryRun=true, got %#v", got["dryRun"])
	}
	if got["libraryId"] != float64(7) {
		t.Fatalf("expected libraryId=7, got %#v", got["libraryId"])
	}
	if got["clearedCount"] != float64(4) {
		t.Fatalf("expected clearedCount=4, got %#v", got["clearedCount"])
	}
}
