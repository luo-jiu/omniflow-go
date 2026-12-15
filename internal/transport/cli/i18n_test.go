package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"text/template/parse"
)

func TestCLILocaleEnvironmentPrecedence(t *testing.T) {
	for _, scenario := range []struct {
		name string
		env  map[string]string
		want cliLocale
	}{
		{"default", nil, zhCN},
		{"override", map[string]string{"OMNIFLOW_LANG": "en_GB.UTF-8@variant", "LC_ALL": "zh_TW"}, enUS},
		{"unsupported override", map[string]string{"OMNIFLOW_LANG": "fr_FR", "LC_ALL": "en_GB"}, zhCN},
		{"LC_ALL", map[string]string{"LC_ALL": "zh_HK", "LC_MESSAGES": "en"}, zhCN},
		{"LC_MESSAGES", map[string]string{"LC_MESSAGES": "en", "LANG": "zh_CN"}, enUS},
		{"LANG POSIX", map[string]string{"LANG": "POSIX"}, enUS},
		{"LANG C", map[string]string{"LANG": " C.UTF-8 "}, enUS},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			got := resolveCLILocale(func(name string) string { return scenario.env[name] })
			if got != scenario.want {
				t.Fatalf("got %q, want %q", got, scenario.want)
			}
		})
	}
}

func TestCLIEmbeddedLocales(t *testing.T) {
	files, err := cliLocaleFiles.ReadDir("locales")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		locale := cliLocale(strings.TrimSuffix(file.Name(), ".json"))
		if cliCatalogs[locale] == nil || resolveCLILocale(func(string) string { return string(locale) }) != locale {
			t.Errorf("%s must be registered and selectable with OMNIFLOW_LANG", file.Name())
		}
		// json.Unmarshal 到 map 时后面的同名项会覆盖前一项，必须对原文件逐项检查。
		raw, err := cliLocaleFiles.ReadFile("locales/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
			t.Fatalf("%s: expected a message object", file.Name())
		}
		seen := make(map[string]bool)
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				t.Fatal(err)
			}
			name := key.(string)
			var text string
			if err := dec.Decode(&text); err != nil {
				t.Fatalf("%s %q: %v", locale, name, err)
			}
			if seen[name] || strings.TrimSpace(name) == "" || strings.TrimSpace(text) == "" {
				t.Errorf("%s: duplicate or empty message %q", locale, name)
			}
			seen[name] = true
		}
	}
}

// 从 Go 模板语法树读取参数，同时覆盖插值和 {{if .dryRun}} 等分支条件。
func templateFields(root *parse.ListNode) []string {
	var fields []string
	var visit func(parse.Node)
	visit = func(node parse.Node) {
		switch n := node.(type) {
		case *parse.ListNode:
			if n != nil {
				for _, child := range n.Nodes {
					visit(child)
				}
			}
		case *parse.ActionNode:
			visit(n.Pipe)
		case *parse.IfNode:
			visit(&n.BranchNode)
		case *parse.RangeNode:
			visit(&n.BranchNode)
		case *parse.WithNode:
			visit(&n.BranchNode)
		case *parse.BranchNode:
			visit(n.Pipe)
			visit(n.List)
			visit(n.ElseList)
		case *parse.PipeNode:
			for _, cmd := range n.Cmds {
				for _, arg := range cmd.Args {
					visit(arg)
				}
			}
		case *parse.FieldNode:
			fields = append(fields, strings.Join(n.Ident, "."))
		}
	}
	visit(root)
	slices.Sort(fields)
	return fields
}

func TestCLICatalogParity(t *testing.T) {
	base := cliCatalogs[zhCN]
	for locale, catalog := range cliCatalogs {
		if len(catalog) != len(base) {
			t.Errorf("%s has %d messages, want %d", locale, len(catalog), len(base))
		}
		for key, source := range base {
			translated := catalog[key]
			if translated == nil {
				t.Errorf("%s missing message %s", locale, key)
				continue
			}
			want, got := templateFields(source.Tree.Root), templateFields(translated.Tree.Root)
			if !slices.Equal(want, got) {
				t.Errorf("%s %s has different parameters: %v vs %v", locale, key, got, want)
			}
		}
	}
	var checkHelpKeys func(*command)
	checkHelpKeys = func(cmd *command) {
		if cliCatalogs[zhCN][cmd.Summary] == nil {
			t.Errorf("command %s has missing summary %s", cmd.Name, cmd.Summary)
		}
		for _, flag := range cmd.Flags {
			if cliCatalogs[zhCN][flag.description] == nil {
				t.Errorf("command %s flag %s references missing description %s", cmd.Name, flag.syntax, flag.description)
			}
		}
		for _, child := range cmd.Children {
			checkHelpKeys(child)
		}
	}
	checkHelpKeys(NewApp(io.Discard, io.Discard).root)
	if got := cliLocale("fr-FR").text("help.examples", nil); got != "示例" {
		t.Fatalf("missing fallback: %q", got)
	}
}

func TestCLIHelpLocaleIsResolvedOnceAndExamplesStayLiteral(t *testing.T) {
	t.Setenv("OMNIFLOW_LANG", "zh-CN")
	var stdout, stderr bytes.Buffer
	app := NewApp(&stdout, &stderr)
	t.Setenv("OMNIFLOW_LANG", "en-US")
	args := []string{"help", "fs", "read", "--examples"}
	if code := app.Run(args); code != 0 || !strings.Contains(stdout.String(), "库内完整文件路径") ||
		!strings.Contains(stdout.String(), "示例:") {
		t.Fatalf("Chinese help: %d %s %s", code, &stdout, &stderr)
	}
	const example = "of fs read --library-id 3 --path /测试/说明.md"
	if !strings.Contains(stdout.String(), example) {
		t.Fatal("missing literal Chinese example")
	}
	stdout.Reset()
	if code := NewApp(&stdout, &stderr).Run(args); code != 0 ||
		!strings.Contains(stdout.String(), "Read up to 8 MiB of UTF-8 text from a library") ||
		!strings.Contains(stdout.String(), "Full file path in the library") || !strings.Contains(stdout.String(), example) {
		t.Fatalf("English help: %d %s %s", code, &stdout, &stderr)
	}
}

func TestCLIApiErrorLocaleKeepsMachineOutputAndUnknownDiagnostics(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "test-token")
	for _, scenario := range []struct {
		name, response, english, chinese, legacy string
		status                                   int
	}{
		{"duplicate", `{"code":"A000001","message":"同一目录下已存在同名节点","data":null,"request_id":"fixture","reason":"NODE_NAME_CONFLICT"}`,
			"An item with this name already exists in this folder.", "同一目录下已存在同名节点",
			"request failed: 同一目录下已存在同名节点 (code=A000001 http=409)", 409},
		{"old duplicate", `{"code":"A000001","message":"同一目录下已存在同名节点","data":null,"request_id":"fixture"}`,
			"An item with this name already exists in this folder.", "同一目录下已存在同名节点",
			"request failed: 同一目录下已存在同名节点 (code=A000001 http=409)", 409},
		{"locked", `{"code":"LIBRARY_LOCKED","message":"library is locked","data":null,"request_id":"fixture"}`,
			"Library locked. Run of lib session --library-id <id> to request access.", "资料库已锁定",
			"request failed: library is locked (code=LIBRARY_LOCKED http=423)", 423},
		{"unknown reason", `{"code":"A000001","message":"stale version","data":null,"request_id":"fixture","reason":"FUTURE_REASON"}`,
			"The operation failed (stale version).", "操作失败（stale version）。", "request failed: stale version (code=A000001 http=409)", 409},
		{"malformed reason", `{"code":"A000001","message":"stale version","data":null,"request_id":"fixture","reason":[1]}`,
			"The operation failed (stale version).", "操作失败（stale version）。", "request failed: stale version (code=A000001 http=409)", 409},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(scenario.status)
				_, _ = io.WriteString(w, scenario.response)
			}))
			defer server.Close()
			client := NewClient(server.URL, "tester", "test-token")
			var apiErr *APIError
			if err := client.doJSON(context.Background(), "GET", "/fixture", nil, nil, true, nil); !errors.As(err, &apiErr) || apiErr.RequestID != "fixture" || apiErr.StatusCode != scenario.status {
				t.Fatalf("lost diagnostic metadata: %#v", err)
			}
			for _, locale := range []struct {
				tag  cliLocale
				want string
			}{{enUS, scenario.english}, {zhCN, scenario.chinese}} {
				var stdout, stderr bytes.Buffer
				app := NewApp(&stdout, &stderr)
				app.locale = locale.tag
				args := []string{"lib", "get", "--library-id", "3", "--base-url", server.URL}
				if code := app.Run(args); code != 1 || stdout.Len() != 0 ||
					!strings.Contains(stderr.String(), locale.want) || !strings.Contains(stderr.String(), "request_id=fixture") {
					t.Fatalf("human output for %s: exit=%d stdout=%q stderr=%q", locale.tag, code, &stdout, &stderr)
				}
				stderr.Reset()
				if code := app.Run(append(args, "--json")); code != 1 || stdout.Len() != 0 ||
					stderr.String() != fmt.Sprintf("error: %s\n", scenario.legacy) {
					t.Fatalf("machine output for %s: exit=%d stdout=%q stderr=%q", locale.tag, code, &stdout, &stderr)
				}
			}
		})
	}
}

func TestCLIMkdirHumanSummaryAndJSONCompatibility(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "test-token")
	const name = "中文目录"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input CreateNodeRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/nodes" ||
			r.URL.Query().Get("dryRun") != "true" || input.Name != name || input.LibraryID != 3 {
			t.Errorf("unexpected create request: %s %s %+v", r.Method, r.URL, input)
		}
		_, _ = io.WriteString(w, `{"code":"0","data":{"name":"中文目录","libraryId":3,"parentId":9}}`)
	}))
	defer server.Close()

	var machineOutput string
	for _, scenario := range []struct {
		locale cliLocale
		human  string
	}{
		{zhCN, "预演：已验证创建目录请求。"},
		{enUS, "dry-run: create directory request validated:"},
	} {
		var stdout, stderr bytes.Buffer
		app := NewApp(&stdout, &stderr)
		app.locale = scenario.locale
		args := []string{"fs", "mkdir", "--base-url", server.URL, "--library-id", "3", "--name", name, "--dry-run"}
		if code := app.Run(args); code != 0 || stderr.Len() != 0 ||
			!strings.HasPrefix(stdout.String(), scenario.human) || !strings.Contains(stdout.String(), "name="+name) {
			t.Fatalf("human output for %s: exit=%d stdout=%q stderr=%q", scenario.locale, code, &stdout, &stderr)
		}
		stdout.Reset()
		if code := app.Run(append(args, "--json")); code != 0 || stderr.Len() != 0 ||
			!strings.Contains(stdout.String(), name) || !json.Valid(stdout.Bytes()) {
			t.Fatalf("machine output for %s: exit=%d stdout=%q stderr=%q", scenario.locale, code, &stdout, &stderr)
		}
		if machineOutput != "" && machineOutput != stdout.String() {
			t.Fatalf("machine output changed: %s vs %s", machineOutput, &stdout)
		}
		machineOutput = stdout.String()
	}
}

func TestWrappedCLIApiErrorsKeepContextAndMachineOutput(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "test-token")
	const operationID = "12345678-1234-4234-8234-123456789abc"
	localFile := filepath.Join(t.TempDir(), "样例.txt")
	if err := os.WriteFile(localFile, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/v1/nodes/19/copy":
			var request CopyNodeRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			if request.LibraryID != 3 || request.OperationID != operationID {
				t.Errorf("unexpected copy request: %#v", request)
			}
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `{"code":"A000001","message":"同一目录下已存在同名节点","reason":"NODE_NAME_CONFLICT","request_id":"copy-req"}`)
		case "/api/v1/upload/init":
			var request UploadInitRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			if request.LibraryID != 3 || request.FileName != "样例.txt" {
				t.Errorf("unexpected upload request: %#v", request)
			}
			w.WriteHeader(http.StatusLocked)
			io.WriteString(w, `{"code":"LIBRARY_LOCKED","message":"library locked on server","request_id":"upload-req"}`)
		default:
			t.Errorf("unexpected API path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	for _, scenario := range []struct {
		name, english, chinese, machine string
		args                            []string
	}{
		{
			name: "copy", args: []string{"fs", "cp", "--async", "--operation-id", operationID, "--node-id", "19", "--parent-id", "11"},
			english: "error: copy operation " + operationID +
				": An item with this name already exists in this folder. (code=A000001 http=409 request_id=copy-req)\n",
			chinese: "error: 复制操作 " + operationID +
				": 同一目录下已存在同名节点 (code=A000001 http=409 request_id=copy-req)\n",
			machine: "error: copy operation " + operationID +
				": request failed: 同一目录下已存在同名节点 (code=A000001 http=409)\n",
		},
		{
			name: "upload", args: []string{"upload", "file", "--file", localFile},
			english: "error: upload init: Library locked. Run of lib session --library-id <id> to request access. " +
				"(code=LIBRARY_LOCKED http=423 request_id=upload-req)\n",
			chinese: "error: 初始化上传: 资料库已锁定，请运行 of lib session --library-id <id> 请求授权。 (code=LIBRARY_LOCKED http=423 request_id=upload-req)\n",
			machine: "error: upload init: request failed: library locked on server (code=LIBRARY_LOCKED http=423)\n",
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			args := append(scenario.args, "--library-id", "3", "--base-url", server.URL)
			for _, check := range []struct {
				locale cliLocale
				want   string
			}{{enUS, scenario.english}, {zhCN, scenario.chinese}} {
				var stdout, stderr bytes.Buffer
				app := NewApp(&stdout, &stderr)
				app.locale = check.locale
				if code := app.Run(args); code != 1 || stdout.Len() != 0 || stderr.String() != check.want {
					t.Fatalf("human output for %s: exit=%d stdout=%q stderr=%q", check.locale, code, &stdout, &stderr)
				}
				stderr.Reset()
				if code := app.Run(append(args, "--json")); code != 1 || stdout.Len() != 0 || stderr.String() != scenario.machine {
					t.Fatalf("machine output for %s: exit=%d stdout=%q stderr=%q", check.locale, code, &stdout, &stderr)
				}
			}
		})
	}
}

func TestCLIErrorTextKeepsLegacyWrappingContext(t *testing.T) {
	apiErr := &APIError{StatusCode: 409, Code: "A000001", Message: "stale version", RequestID: "fixture"}
	wrapped := fmt.Errorf("resolve --parent-path: %w", fmt.Errorf("lookup: %w", apiErr))
	want := "resolve --parent-path: lookup: 操作失败（stale version）。 (code=A000001 http=409 request_id=fixture)"
	if got := zhCN.errorText(wrapped); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
