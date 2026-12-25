package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	emptyID     = "ef1-1800000000000-1234567890abcdef1234567890abcdef"
	emptyArgs   = " --library-id 42 --parent-id 11 --name draft.v1.MD --storage-provider fixture --operation-id " + emptyID
	emptyPath   = "/api/v1/nodes/empty-file"
	emptyFields = `"clientOperationId":"` + emptyID + `","libraryId":42,"parentId":11,"name":"draft.v1","ext":"MD","storageProvider":"fixture"`
	emptyNode   = `{"id":81,"type":"file","libraryId":42,"parentId":11,"name":"draft.v1","ext":"MD","storageProvider":"fixture","storageKey":"object","storageBucket":"bucket","mimeType":"text/plain; charset=utf-8"}`
	createdData = `{` + emptyFields + `,"state":"committed","replayed":false,"node":` + emptyNode + `}`
	replayData  = `{` + emptyFields + `,"state":"committed","replayed":true,"node":` + emptyNode + `}`
	pendingData = `{` + emptyFields + `,"state":"uncommitted","replayed":false}`
	previewData = `{` + emptyFields + `,"state":"validated","replayed":false}`
)

func TestEmptyFileOperationIDAndInputs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(envBaseURL, "disabled://test")
	t.Setenv(envToken, "")
	t.Setenv(envUsername, "")
	var out, stderr bytes.Buffer
	app := NewApp(&out, &stderr)
	if code := app.Run([]string{"fs", "create-id"}); code != 0 {
		t.Fatal(code, stderr.String())
	}
	id := strings.TrimSpace(out.String())
	out.Reset()
	var value map[string]string
	pattern := regexp.MustCompile(`^ef1-[0-9]{13}-[a-f0-9]{32}$`)
	if code := app.Run([]string{"fs", "create-id", "--json"}); code != 0 || json.Unmarshal(out.Bytes(), &value) != nil || len(value) != 1 ||
		!pattern.MatchString(id) || !pattern.MatchString(value["clientOperationId"]) || value["clientOperationId"] == id {
		t.Fatal(id, code, out.String(), stderr.String())
	}
	app.locale = enUS
	for _, input := range []string{
		strings.Replace(emptyArgs, emptyID, strings.ToUpper(emptyID), 1),
		strings.Replace(emptyArgs, "--parent-id 11", "", 1),
		strings.Replace(emptyArgs, "--library-id 42", "--library-id 0", 1),
		strings.Replace(emptyArgs, "--name draft.v1.MD", "", 1),
		strings.Replace(emptyArgs, "--storage-provider fixture", "", 1),
	} {
		for _, cmd := range []string{"fs create-file", "fs create-status"} {
			out.Reset()
			stderr.Reset()
			if code := app.Run(strings.Fields(cmd + input)); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "--operation-id") {
				t.Fatalf("%s%s: %d %s %s", cmd, input, code, &out, &stderr)
			}
		}
	}
}

func TestEmptyFileCLI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(envToken, "test-token")
	t.Setenv(envUsername, "tester")
	const denial = `{"code":"A000001","message":"conflict","reason":"NODE_NAME_CONFLICT","request_id":"fixture"}`
	const serviceFailure = `{"code":"B000001","message":"unavailable"}`
	ok := func(data string) string { return `{"code":"0","data":` + data + `}` }
	unknown := strings.Replace(pendingData, "uncommitted", "unknown", 1)
	preview := ok(`{"dryRun":true,"result":` + previewData + `}`)
	for _, tc := range []struct {
		name, cmd, flags string
		status           int
		body, lookup     string
		exit             int
		want             string
	}{
		{"create", "create-file", "--json", 200, ok(createdData), "", 0, createdData},
		{"replay", "create-file", "--json", 200, ok(replayData), "", 0, replayData},
		{"lookup", "create-status", "--json", 200, ok(replayData), "", 0, replayData},
		{"not yet", "create-status", "--json", 200, ok(pendingData), "", 0, pendingData},
		{"preview", "create-file", "--dry-run --json", 200, preview, "", 0, previewData},
		{"no preview envelope", "create-file", "--dry-run", 200, ok(previewData), "", 1, "回执"},
		{"missing preview header", "create-file", "--dry-run", 200, preview, "", 1, "回执"},
		{"preview error", "create-file", "--dry-run", 503, serviceFailure, "", 1, "B000001"},
		{"name conflict", "create-file", "", 409, denial, "", 1, "同一目录"},
		{"request mismatch", "create-file", "--json", 409, denial, "", 1, "code=A000001"},
		{"expired status", "create-status", "--json", 200, ok(unknown), "", 0, unknown},
		{"expired human", "create-status", "", 200, ok(unknown), "", 0, "人工核对"},
		{"expired recovery", "create-file", "--json", 500, serviceFailure, ok(unknown), 1, "create-status"},
		{"rejected", "create-status", "--json", 400, denial, "", 1, "code=A000001"},
		{"locked", "create-file", "--json", 423, `{"code":"LIBRARY_LOCKED"}`, "", 1, "LIBRARY_LOCKED"},
		{"legacy", "create-file", "--json", 404, "missing", "", 1, "404"},
		{"expired create", "create-file", "--json", 410, denial, ok(unknown), 1, "create-status"},
		{"conflicting status", "create-file", "--json", 409, ok(createdData), ok(replayData), 0, replayData},
		{"auth wins", "create-file", "--json", 401, ok(createdData), "", 1, "401"},
		{"lock wins", "create-file", "--json", 423, ok(createdData), "", 1, "423"},
		{"auth code wins", "create-file", "--json", 200, `{"code":"A00200"}`, "", 1, "A00200"},
		{"conflicting success", "create-file", "--json", 200, `{"code":"0","success":false,"data":` + createdData + `}`, ok(replayData), 0, replayData},
		{"invalid status success", "create-status", "--json", 200, `{"code":"0","success":null,"data":` + replayData + `}`, "", 1, "receipt"},
		{"redirect", "create-file", "--json", 307, "", ok(pendingData), 1, "create-status"},
		{"lost receipt", "create-file", "--json", 503, serviceFailure, ok(replayData), 0, replayData},
		{"malformed", "create-file", "--json", 200, `{"code":`, ok(replayData), 0, replayData},
		{"no data", "create-file", "--json", 200, ok("null"), ok(pendingData), 1, "create-status"},
		{"wrong envelope", "create-file", "--json", 200, ok(`{"dryRun":true,"result":` + createdData + `}`), ok(replayData), 0, replayData},
		{"mismatched receipt", "create-file", "--json", 200, ok(strings.Replace(createdData, "draft.v1", "wrong", 1)), ok(pendingData), 1, "create-status"},
		{"lookup failed", "create-file", "", 500, serviceFailure, "bad", 1, "未确认"},
		{"history", "create-status", "", 200, ok(replayData), "", 0, "创建时"},
		{"in flight", "create-status", "", 200, ok(pendingData), "", 0, "处理中"},
		{"invalid replay", "create-status", "--json", 200, ok(createdData), "", 1, "receipt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := count.Add(1)
				path, status, body := emptyPath, tc.status, tc.body
				if tc.cmd == "create-status" || n == 2 {
					path += "/status"
				}
				if n == 2 {
					status, body = 200, tc.lookup
				}
				if strings.Contains(tc.flags, "--dry-run") {
					path += "?dryRun=true"
					if tc.name != "missing preview header" {
						w.Header().Set("X-Omniflow-Dry-Run", "true")
					}
				}
				if n > 2 || r.Method != "POST" || r.URL.RequestURI() != path || r.Header.Get("username") != "tester" || r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("unexpected request #%d %s %s", n, r.Method, r.URL)
				}
				var input, expected map[string]any
				if json.NewDecoder(r.Body).Decode(&input) != nil || json.Unmarshal([]byte("{"+emptyFields+"}"), &expected) != nil || !reflect.DeepEqual(input, expected) {
					t.Errorf("invalid request body %v", input)
				}
				if status == 307 {
					w.Header().Set("Location", "/unexpected")
				}
				w.WriteHeader(status)
				io.WriteString(w, body)
			}))
			defer server.Close()
			t.Setenv(envBaseURL, server.URL)
			var out, stderr bytes.Buffer
			app := NewApp(&out, &stderr)
			app.locale = zhCN
			exit := app.Run(strings.Fields("fs " + tc.cmd + emptyArgs + " " + tc.flags))
			calls := int32(1)
			if tc.lookup != "" {
				calls++
			}
			if count.Load() != calls || exit != tc.exit {
				t.Fatalf("calls=%d exit=%d stdout=%s stderr=%s", count.Load(), exit, &out, &stderr)
			}
			if tc.exit != 0 {
				if out.Len() != 0 || !strings.Contains(stderr.String(), tc.want) || !strings.Contains(stderr.String(), emptyID) {
					t.Fatalf("stdout=%s stderr=%s", &out, &stderr)
				}
			} else if strings.Contains(tc.flags, "--json") {
				var got, want map[string]any
				if json.Unmarshal(out.Bytes(), &got) != nil || json.Unmarshal([]byte(tc.want), &want) != nil || stderr.Len() != 0 {
					t.Fatalf("stdout=%s stderr=%s", &out, &stderr)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("got %v want %v", got, want)
				}
			} else if !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), emptyID) || stderr.Len() != 0 {
				t.Fatalf("stdout=%s stderr=%s", &out, &stderr)
			}
		})
	}
}

func TestEmptyFileCancellationAndGrant(t *testing.T) {
	for _, cause := range []string{"timeout", "interrupt", "revoke", "late reply"} {
		t.Run(cause, func(t *testing.T) {
			ctx, interrupt := context.WithCancel(context.Background())
			defer interrupt()
			active, revoke := context.WithCancel(context.Background())
			defer revoke()
			grant := cliAuthorization{session: Session{BaseURL: "https://example.test", Username: "tester", Token: "test-token"}, token: "test-grant", ctx: active}
			client := grant.client()
			calls := 0
			client.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != "example.test" || r.Header.Get("username") != "tester" || r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("X-OmniFlow-Library-Unlock") != "test-grant" {
					t.Fatal("changed authorization")
				}
				if calls == 1 {
					if r.Method != "POST" || r.URL.RequestURI() != emptyPath {
						t.Fatal(r.URL)
					}
					switch cause {
					case "timeout":
						return nil, context.DeadlineExceeded
					case "interrupt":
						interrupt()
						return nil, context.Canceled
					case "revoke":
						revoke()
						return nil, context.Canceled
					case "late reply":
						revoke()
					}
				} else if calls != 2 || r.Method != "POST" || r.URL.RequestURI() != emptyPath+"/status" || r.Context().Err() != nil {
					t.Fatalf("unexpected request #%d %s", calls, r.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":` + replayData + `}`))}, nil
			})
			input := emptyFileRequest{emptyID, 42, 11, "draft.v1", "MD", "fixture"}
			out, err := client.emptyFile(ctx, input, createEmptyFile)
			if cause == "revoke" || cause == "late reply" {
				if err == nil || calls != 1 || out.Node != nil {
					t.Fatalf("revoked: calls=%d out=%+v err=%v", calls, out, err)
				}
			} else if err != nil || calls != 2 || !out.Replayed || out.Node == nil || out.Node.ID != 81 {
				t.Fatalf("calls=%d out=%+v err=%v", calls, out, err)
			}
		})
	}
}

func TestEmptyFileReceiptScopeAndBinding(t *testing.T) {
	input := emptyFileRequest{emptyID, 42, 11, "draft.v1", "MD", "fixture"}
	for _, change := range [][2]string{
		{emptyID, "other"}, {`"libraryId":42`, `"libraryId":43`}, {`"parentId":11`, `"parentId":12`},
		{"draft.v1", "draft.v2"}, {"MD", "md"}, {"fixture", "other"}, {`"replayed":true,`, ""}, {`"replayed":true`, `"replayed":null`},
		{`"id":81`, `"id":11`}, {`"id":81`, `"id":9223372036854775808`},
		{`"id":81`, `"id":81,"storageBucketInferred":null`},
		{`"id":81`, `"id":0`}, {"file", "dir"}, {"object", " "}, {"bucket", " "}, {"text/plain", "text/html"},
		{`"id":81`, `"id":81,"fileSize":null`}, {`"id":81`, `"id":81,"fileSize":1`},
		{emptyNode, "null"}, {"committed", "uncommitted"}, {"committed", "validated"},
	} {
		for _, i := range []int{strings.Index(replayData, change[0]), strings.LastIndex(replayData, change[0])} {
			if i < 0 {
				t.Fatal(change)
			}
			bad := replayData[:i] + change[1] + replayData[i+len(change[0]):]
			if out, err := input.decodeReceipt([]byte(bad), queryEmptyFile); err == nil || out.Node != nil {
				t.Fatalf("accepted %s", bad)
			}
		}
	}
	for _, tc := range [][3]string{{" .env ", ".env", ""}, {"noext", "noext", ""}, {"notes.", "notes.", ""}, {"archive.tar.Gz", "archive.tar", "Gz"}, {"a.β", "a.β", ""}, {"d.3D_1-x", "d", "3D_1-x"}, {"a." + strings.Repeat("x", 33), "a." + strings.Repeat("x", 33), ""}} {
		if name, ext := splitEmptyFileName(tc[0]); name != tc[1] || ext != tc[2] {
			t.Fatalf("%q -> %q, %q", tc[0], name, ext)
		}
	}
	input.Ext = ""
	valid := strings.Replace(replayData, `"ext":"MD"`, `"ext":""`, 1)
	valid = strings.Replace(valid, `"ext":"MD"`, `"fileSize":0`, 1)
	if _, err := input.decodeReceipt([]byte(valid), queryEmptyFile); err != nil {
		t.Fatal(err)
	}
	if _, err := input.decodeReceipt([]byte(strings.Replace(valid, `"fileSize":0`, `"ext":null`, 1)), queryEmptyFile); err == nil {
		t.Fatal("null node ext")
	}
	if _, err := input.decodeReceipt([]byte(strings.Replace(valid, `"ext":"",`, "", 1)), queryEmptyFile); err == nil {
		t.Fatal("missing ext")
	}
}
