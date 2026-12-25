package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

// 只提供到达第一次写请求所需的最少参数，使用虚构 ID，避免路径解析等额外读取。
var previewInputs = map[string]string{
	"auth logout":                        "",
	"browser-bookmark create":            "--title folder --kind folder",
	"browser-bookmark import":            "--file bookmarks.json",
	"browser-bookmark move":              "--id 9 --parent-id 11",
	"browser-bookmark rm":                "--id 9",
	"browser-bookmark update":            "--id 9 --title fixture",
	"browser-map create":                 "--ext md --url https://example.invalid",
	"browser-map rm":                     "--id 9",
	"browser-map update":                 "--id 9 --ext md --url https://example.invalid",
	"fs archive batch-set-built-in-type": "--node-id 9",
	"fs configure":                       "--node-id 9 --archive-mode 0",
	"fs cp":                              "--library-id 42 --node-id 9 --parent-id 11",
	"fs create-file":                     emptyArgs,
	"fs mkdir":                           "--library-id 42 --name fixture",
	"fs mv":                              "--library-id 42 --node-id 9 --new-parent-id 11",
	"fs recycle clear":                   "--library-id 42",
	"fs recycle hard":                    "--library-id 42 --node-id 9",
	"fs recycle restore":                 "--library-id 42 --node-id 9",
	"fs rename":                          "--node-id 9 --name fixture",
	"fs rename-batch":                    "--library-id 42 --file items.json --operation-id 89938161-8921-4012-a699-1af7d7fdec49",
	"fs rm":                              "--library-id 42 --node-id 9",
	"fs sort":                            "--library-id 42 --parent-id 9 --by name --node-ids 11,10",
	"fs tags-update":                     "--library-id 42 --node-id 9 --add-tag-ids 11",
	"fs write":                           "--library-id 42 --node-id 9 --file body.txt",
	"resource-monitor sample":            "--library-id 42",
	"storage attach-orphans":             "--library-id 42 --folder-name fixture",
	"storage cleanup-mounted":            "--library-id 42 --folder-id 9 --delete-bytes-from a --keep-bytes-from b",
	"storage migrate":                    "--library-id 42 --node-id 9 --target-provider b",
	"storage migration cancel":           "--task-id fixture",
	"tag create":                         "--library-id 42 --name fixture",
	"tag rm":                             "--library-id 42 --id 9",
	"tag update":                         "--library-id 42 --id 9 --name fixture",
}

func TestCLIWritePreviews(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv(envUsername, "fixture")
	t.Setenv(envToken, "test-token")
	for file, contents := range map[string]string{"bookmarks.json": "{}", "items.json": "[{}]", "body.txt": "text"} {
		if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for command, input := range previewInputs {
		t.Run(command, func(t *testing.T) {
			preview := captureWrite(t, command, input, true)
			execute := captureWrite(t, command, input, false)
			if preview != execute {
				t.Error("dry-run and execute sent different operations")
			}
		})
	}
}

type cliWriteRequest struct{ method, path, query, body string }

// 隔离的 HTTP 服务拒绝所有请求。预演和执行都必须按原契约传参、报告失败且不自动重试。
func captureWrite(t *testing.T, command, input string, preview bool) cliWriteRequest {
	t.Helper()
	plan := strings.Repeat("0", 64)
	received := make(chan cliWriteRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("username") != "fixture" {
			t.Error("missing authorization")
		}
		if !slices.Contains([]string{"PUT", "POST", "PATCH", "DELETE"}, r.Method) {
			t.Errorf("expected a mutation, got %s", r.Method)
		}
		q := r.URL.Query()
		if values := q["dryRun"]; preview && !slices.Equal(values, []string{"true"}) ||
			!preview && len(values) != 0 && !slices.Equal(values, []string{"false"}) {
			t.Errorf("preview=%v: dryRun=%v", preview, values)
		}
		q.Del("dryRun")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		// 按计划执行的清理还必须携带预演计划，剔除该值后继续比较其余参数。
		if command == "storage cleanup-mounted" {
			var params map[string]json.RawMessage
			if err := json.Unmarshal(body, &params); err != nil {
				t.Error(err)
			}
			if preview && params["plan"] != nil || !preview && string(params["plan"]) != `"`+plan+`"` {
				t.Errorf("preview=%v: wrong cleanup plan", preview)
			}
			delete(params, "plan")
			body, err = json.Marshal(params)
			if err != nil {
				t.Error(err)
			}
		}
		select {
		case received <- cliWriteRequest{r.Method, r.URL.Path, q.Encode(), string(body)}:
		default:
			t.Error("unexpected retry")
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"code":"TEST_DENIED","message":"rejected","data":null,"request_id":"fixture"}`)
	}))
	defer server.Close()
	t.Setenv(envBaseURL, server.URL)

	args := strings.Fields(command + " " + input)
	if preview {
		args = append(args, "--dry-run")
	} else if command == "storage cleanup-mounted" {
		args = append(args, "--plan", plan)
	}
	if command != "auth logout" {
		args = append(args, "--json")
	}
	var out, stderr bytes.Buffer
	if code := NewApp(&out, &stderr).Run(args); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "TEST_DENIED") {
		t.Fatalf("preview=%v: exit=%d stdout=%q stderr=%q", preview, code, out.String(), stderr.String())
	}
	select {
	case req := <-received:
		return req
	default:
		t.Fatal("no HTTP request received")
		return cliWriteRequest{}
	}
}
