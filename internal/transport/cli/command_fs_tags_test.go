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

func TestNodeTagDeltaClientContract(t *testing.T) {
	client := NewClient("http://example.test", "tester", "test-token")
	expectedUsage := ""
	client.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/nodes/9/tags" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Fatal(r.URL)
		}
		if r.Method == "PATCH" {
			if r.URL.Query().Get("dryRun") != "true" {
				t.Fatal(r.URL)
			}
			var input NodeTagDeltaRequest
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Fatal(err)
			}
			if input.LibraryID != 3 || len(input.AddTagIDs) != 1 || input.AddTagIDs[0] != 2 {
				t.Fatal(input)
			}
		} else if r.Method != "GET" || r.URL.Query().Get("libraryId") != "3" {
			t.Fatal(r.URL)
		} else if r.URL.Query().Get("usage") != expectedUsage {
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":{"nodeId":9,"tagIds":[2]}}`))}, nil
	})
	if _, err := client.UpdateNodeTags(context.Background(), 9, NodeTagDeltaRequest{LibraryID: 3, AddTagIDs: []uint64{2}}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ReadNodeTags(context.Background(), 9, 3); err != nil {
		t.Fatal(err)
	}
	expectedUsage = "content"
	if _, err := client.readNodeTagsByUsage(context.Background(), 9, 3, "content"); err != nil {
		t.Fatal(err)
	}
}

func TestNodeTagDeltaCLIArguments(t *testing.T) {
	out, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	app := NewApp(out, stderr)
	if app.Run([]string{"help", "fs", "tags-update", "--examples"}) != 0 {
		t.Fatal(stderr.String())
	}
	for _, flag := range []string{"--path", "--dry-run", "--add-tag-ids", "--remove-tag-ids", "--json"} {
		if !strings.Contains(out.String(), flag) {
			t.Fatal(out.String())
		}
	}
	for _, args := range [][]string{{"fs", "tags"}, {"fs", "tags", "extra"}, {"fs", "tags-update", "--library-id", "3", "--node-id", "9"},
		{"fs", "tags-update", "--library-id", "3", "--node-id", "9", "--add-tag-ids", "1", "--remove-tag-ids", "1"},
		{"fs", "tags", "--library-id", "3", "--node-id", "9", "--path", "/测试"},
		{"fs", "tags", "--library-id", "3", "--node-id", "0", "--path", "/测试"},
		{"fs", "tags-update", "--library-id", "3", "--node-id", "9", "--path", "", "--add-tag-ids", "2"}} {
		if app.Run(args) == 0 {
			t.Fatal(args)
		}
	}
}

func TestFSTagsByDisplayPath(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "session-fixture")
	var tagRequests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/nodes/metadata/query" {
			var q MetadataQueryRequest
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.LibraryID != 3 {
				t.Errorf("unexpected query %+v, err=%v", q, err)
			}
			switch {
			case q.Mode == "root":
				io.WriteString(w, `{"code":"0","data":{"root":{"id":7}}}`)
			case q.ParentID == 0:
				io.WriteString(w, `{"code":"0","data":{"entries":[{"id":8,"type":"dir","path":"/测试"}]}}`)
			case q.ParentID == 8 && q.Cursor == "":
				if q.NodeType != "" || strings.Join(q.Names, ",") != "说明.md,说明" {
					t.Errorf("missing untyped filename lookup %+v", q)
				}
				io.WriteString(w, `{"code":"0","data":{"entries":[{"id":10,"type":"file","path":"/测试/说明.txt"}],"hasMore":true,"nextCursor":"p2"}}`)
			case q.ParentID == 8 && q.Cursor == "p2":
				io.WriteString(w, `{"code":"0","data":{"entries":[{"id":9,"type":"file","path":"/测试/说明.md"}]}}`)
			default:
				t.Errorf("unexpected metadata request: %+v", q)
			}
			return
		}
		tagRequests = append(tagRequests, r.Method+" "+r.URL.RequestURI())
		io.WriteString(w, `{"code":"0","data":{"tagIds":[]}}`)
	}))
	defer server.Close()
	t.Setenv(envBaseURL, server.URL)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"tags", "--path", "/测试", "--usage", "file_label"}, "GET /api/v1/nodes/8/tags?libraryId=3&usage=file_label"},
		{[]string{"tags", "--path", "/"}, "GET /api/v1/nodes/7/tags?libraryId=3"},
		{[]string{"tags-update", "--path", "/测试/说明.md", "--add-tag-ids", "2", "--dry-run"}, "PATCH /api/v1/nodes/9/tags?dryRun=true"},
	} {
		var stderr bytes.Buffer
		args := append(append([]string{"fs"}, tc.args...), "--library-id", "3", "--json")
		if code := NewApp(io.Discard, &stderr).Run(args); code != 0 {
			t.Fatalf("%v: %s", tc.args, &stderr)
		}
		if len(tagRequests) != 1 || tagRequests[0] != tc.want {
			t.Fatalf("got %v, want %q", tagRequests, tc.want)
		}
		tagRequests = nil
	}
}

func TestFSTagsUpdateRejectsAmbiguousDisplayPathAcrossPages(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "session-fixture")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/nodes/metadata/query" {
			t.Errorf("unexpected request for ambiguous path: %s", r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var q MetadataQueryRequest
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
		}
		if q.Cursor == "" {
			io.WriteString(w, `{"code":"0","data":{"entries":[{"id":3,"type":"dir","path":"/同名.md"}],"hasMore":true,"nextCursor":"p2"}}`)
		} else {
			io.WriteString(w, `{"code":"0","data":{"entries":[{"id":4,"type":"file","path":"/同名.md"}]}}`)
		}
	}))
	defer server.Close()
	t.Setenv(envBaseURL, server.URL)
	var stderr bytes.Buffer
	code := NewApp(io.Discard, &stderr).Run([]string{"fs", "tags-update", "--path", "/同名.md", "--library-id", "3", "--add-tag-ids", "2"})
	if code == 0 || !strings.Contains(stderr.String(), "ambiguous") || !strings.Contains(stderr.String(), "--node-id") {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
}
