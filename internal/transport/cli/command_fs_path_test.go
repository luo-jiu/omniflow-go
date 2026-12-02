package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFindChildNodeByStoredOrDisplayName(t *testing.T) {
	children := []Node{
		{ID: 1, Name: "说明", Ext: "txt", Type: "file"},
		{ID: 2, Name: "说明", Ext: "md", Type: "file"},
		{ID: 3, Name: "笔记.txt", Ext: "bak", Type: "file"},
		{ID: 4, Name: "笔记", Ext: "txt", Type: "file"},
		{ID: 5, Name: ".env", Type: "file"},
		{ID: 6, Name: "docs.v2", Type: "dir", Ext: "ignored"},
		{ID: 7, Name: "照片.JPG", Ext: "jpg", Type: "file"},
	}
	for _, tc := range []struct {
		path    string
		id      uint64
		errText string
	}{
		{"说明.txt", 1, ""},
		{"说明.md", 2, ""},
		{"说明", 0, "ambiguous"},
		{"笔记", 4, ""},
		{"笔记.txt", 0, "ambiguous"},
		{"笔记.txt.bak", 3, ""},
		{".env", 5, ""},
		{"docs.v2", 6, ""},
		{"docs.v2.ignored", 0, "not found"},
		{"照片.JPG", 7, ""},
		{"照片.JPG.jpg", 0, "not found"},
	} {
		got, err := findChildNodeByName(children, tc.path)
		if tc.errText != "" {
			if err == nil || !strings.Contains(err.Error(), tc.errText) {
				t.Errorf("resolve %q: want %s, got %v", tc.path, tc.errText, err)
			}
		} else if err != nil || got.ID != tc.id {
			t.Errorf("resolve %q: want %d, got %d, %v", tc.path, tc.id, got.ID, err)
		}
	}
}

func TestAmbiguousFilePathStopsMoveAndRemove(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "session-fixture")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/nodes/library/3/root":
			io.WriteString(w, `{"code":"0","data":10}`)
		case "GET /api/v1/nodes/10/children":
			io.WriteString(w, `{"code":"0","data":[{"id":11,"type":"file","name":"a","ext":"txt"},{"id":12,"type":"file","name":"a.txt","ext":"bak"}]}`)
		default:
			t.Errorf("unexpected request for ambiguous path: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	t.Setenv(envBaseURL, server.URL)
	for _, args := range [][]string{
		{"fs", "rm", "--library-id", "3", "--path", "/a.txt"},
		{"fs", "mv", "--library-id", "3", "--node-path", "/a.txt", "--new-parent-id", "20"},
	} {
		var stderr bytes.Buffer
		if code := NewApp(io.Discard, &stderr).Run(args); code == 0 || !strings.Contains(stderr.String(), "ambiguous") {
			t.Fatalf("%v: exit %d: %s", args, code, &stderr)
		}
	}
}
