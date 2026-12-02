package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCopyNodeClientContract(t *testing.T) {
	client := NewClient("http://example.test", "tester", "test-token")
	client.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/nodes/9/copy" || r.URL.Query().Get("dryRun") != "true" {
			t.Fatalf("invalid request: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("username") != "tester" {
			t.Fatal("missing auth")
		}
		var req CopyNodeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.LibraryID != 3 || req.ParentID != 10 || req.Name != "a.txt" || !req.Recursive || req.ConflictPolicy != "auto_rename" {
			t.Fatal(req)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"code":"0","message":"ok","data":{"node":{"id":0},"copiedCount":2,"affectedParentIds":[10],"dryRun":true},"request_id":"copy-test"}`))}, nil
	})
	out, err := client.CopyNode(context.Background(), 9, CopyNodeRequest{LibraryID: 3, ParentID: 10, Name: "a.txt", Recursive: true, ConflictPolicy: "auto_rename"}, true)
	if err != nil || out["copiedCount"] != float64(2) {
		t.Fatalf("%v %v", out, err)
	}
}

func TestCopyCLIHelpAndArguments(t *testing.T) {
	out, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	app := NewApp(out, stderr)
	app.locale = enUS
	if app.Run([]string{"help", "fs", "cp", "--examples"}) != 0 {
		t.Fatal(stderr.String())
	}
	for _, flag := range []string{"--recursive", "--dry-run", "--conflict-policy", "--target-library-id", "--node-path", "--parent-id", "--parent-path", "--json"} {
		if !strings.Contains(out.String(), flag) {
			t.Fatal(out.String())
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "--library-id"},
		{[]string{"extra"}, "unexpected"},
		{[]string{"--library-id", "3", "--node-id", "9", "--parent-id", "10", "--conflict-policy", "replace"}, "--conflict-policy"},
		{[]string{"--library-id", "3", "--target-library-id", "0", "--node-id", "9", "--parent-path", "/"}, "--target-library-id"},
		{[]string{"--library-id", "3", "--node-id", "0", "--node-path", "/a", "--parent-id", "10"}, "--node-path"},
		{[]string{"--library-id", "3", "--node-path", "   ", "--parent-id", "10"}, "--node-path"},
		{[]string{"--library-id", "3", "--node-path", "/a"}, "--parent-path"},
		{[]string{"--library-id", "3", "--node-id", "9", "--parent-id", "0", "--parent-path", "/"}, "--parent-path"},
	} {
		stderr.Reset()
		if app.Run(append([]string{"fs", "cp"}, tc.args...)) == 0 || !strings.Contains(stderr.String(), tc.want) {
			t.Fatalf("%v: expected error mentioning %q, got %s", tc.args, tc.want, stderr)
		}
	}
}

func TestCopyCLISelectsSourceAndDestinationLibraries(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "session-fixture")
	for _, tc := range []struct {
		name        string
		args        []string
		destination uint64
		wantLookups int
		dryRun      bool
	}{
		{"existing ID command", []string{"--node-id", "9", "--parent-id", "10"}, 3, 0, false},
		{"same library path", []string{"--node-id", "9", "--parent-path", "/"}, 3, 1, false},
		{"cross library paths", []string{"--node-path", "/a.md", "--target-library-id", "4", "--parent-path", "/dst", "--dry-run"}, 4, 2, true},
		{"cross library IDs", []string{"--node-id", "9", "--target-library-id", "4", "--parent-id", "10"}, 4, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lookupCount, copies int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer session-fixture" {
					t.Errorf("wrong method or missing auth at %s", r.URL)
				}
				switch r.URL.Path {
				case "/api/v1/nodes/metadata/query":
					lookupCount++
					var q MetadataQueryRequest
					if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
						t.Error(err)
						return
					}
					switch {
					case q.Mode == "children" && q.LibraryID == 3 && q.NodeType == "" && strings.Join(q.Names, ",") == "a.md,a":
						io.WriteString(w, `{"code":"0","data":{"entries":[{"id":9,"path":"/a.md","type":"file"}]}}`)
					case q.Mode == "root" && q.LibraryID == tc.destination:
						io.WriteString(w, `{"code":"0","data":{"root":{"id":10}}}`)
					case q.Mode == "children" && q.LibraryID == tc.destination && q.NodeType == "dir" && strings.Join(q.Names, ",") == "dst":
						io.WriteString(w, `{"code":"0","data":{"entries":[{"id":10,"path":"/dst","type":"dir"}]}}`)
					default:
						t.Errorf("unexpected path query %+v", q)
					}
				case "/api/v1/nodes/9/copy":
					copies++
					var req map[string]any
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
						return
					}
					target, hasTarget := req["targetLibraryId"]
					if req["libraryId"] != float64(3) || req["parentId"] != float64(10) ||
						hasTarget != (tc.destination != 3) || (hasTarget && target != float64(tc.destination)) ||
						(r.URL.Query().Get("dryRun") == "true") != tc.dryRun {
						t.Errorf("unexpected copy %s %+v", r.URL, req)
					}
					io.WriteString(w, `{"code":"0","data":{"copiedCount":1}}`)
				default:
					t.Errorf("unexpected URL %s", r.URL)
				}
			}))
			defer server.Close()
			t.Setenv(envBaseURL, server.URL)
			var out, stderr bytes.Buffer
			args := append([]string{"fs", "cp", "--library-id", "3", "--json"}, tc.args...)
			if code := NewApp(&out, &stderr).Run(args); code != 0 || !strings.Contains(out.String(), "copiedCount") {
				t.Fatalf("exit %d: stdout=%s stderr=%s", code, &out, &stderr)
			}
			if lookupCount != tc.wantLookups || copies != 1 {
				t.Fatalf("path lookups=%d copies=%d", lookupCount, copies)
			}
		})
	}
}

func TestCopyCLIStopsWhenDestinationPathIsLocked(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "session-fixture")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/nodes/metadata/query" {
			t.Errorf("unexpected request after locked destination: %s", r.URL)
		}
		w.WriteHeader(http.StatusLocked)
		io.WriteString(w, `{"code":"LIBRARY_LOCKED","message":"library locked"}`)
	}))
	defer server.Close()
	t.Setenv(envBaseURL, server.URL)
	var stderr bytes.Buffer
	code := NewApp(io.Discard, &stderr).Run([]string{
		"fs", "cp", "--library-id", "3", "--node-id", "9", "--target-library-id", "4", "--parent-path", "/",
	})
	if code == 0 || !strings.Contains(stderr.String(), "LIBRARY_LOCKED") || !strings.Contains(stderr.String(), "423") {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
}

func TestCopyTaskQueryContract(t *testing.T) {
	const op = "04545786-bdf5-47ab-a857-f2b7fb374dca"
	for _, id := range []string{"", op} {
		client := NewClient("http://example.test", "tester", "test-token")
		client.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			want := "/api/v1/copy-tasks"
			data := "[]"
			if id != "" {
				want += "/" + id
				data = `{"operationId":"` + id + `","state":"completed"}`
			} else if r.URL.Query().Get("visibleOnly") != "true" {
				t.Fatal(r.URL)
			}
			if r.Method != http.MethodGet || r.URL.Path != want || r.Header.Get("Authorization") != "Bearer test-token" {
				t.Fatal(r)
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":` + data + `}`))}, nil
		})
		if _, err := client.CopyTasks(t.Context(), id, true); err != nil {
			t.Fatal(err)
		}
	}
}
