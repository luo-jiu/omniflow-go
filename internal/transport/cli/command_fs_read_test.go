package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestFSReadTextByIDAndDisplayPath(t *testing.T) {
	const content = "# 目录树\r\n\r\n  最后一行无换行"
	t.Setenv(envUsername, "reader")
	t.Setenv(envToken, "session-fixture")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/directory/content" {
			if r.Method != http.MethodGet || r.URL.Query().Get("token") != "read-fixture" ||
				r.Header.Get("username") != "" || r.Header.Get("Authorization") != "" {
				t.Error("unexpected content request or session credentials")
			}
			_, _ = io.WriteString(w, content)
			return
		}
		if r.Header.Get("username") != "reader" || r.Header.Get("Authorization") != "Bearer session-fixture" {
			t.Error("missing API credentials")
		}
		switch r.URL.Path {
		case "/api/v1/directory/link":
			q := r.URL.Query()
			if r.Method != http.MethodGet || q.Get("library_id") != "3" || q.Get("node_id") != "9" || q.Get("expiry") != "1" {
				t.Errorf("unexpected link request: %s %s", r.Method, r.URL.Path)
			}
			fmt.Fprintf(w, `{"code":"0","data":"http://%s/api/v1/directory/content?token=read-fixture"}`, r.Host)
		case "/api/v1/nodes/metadata/query":
			var query MetadataQueryRequest
			if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if r.Method != http.MethodPost || query.LibraryID != 3 || query.Mode != "children" {
				t.Error("unexpected metadata scope")
			}
			switch query.ParentID {
			case 0:
				if !slices.Contains(query.Names, "docs") {
					t.Errorf("missing directory name filter: %v", query.Names)
				}
				io.WriteString(w, `{"code":"0","data":{"entries":[{"id":8,"parentId":7,"libraryId":3,"type":"dir","name":"docs","path":"/docs"}]}}`)
			case 8:
				if !slices.Contains(query.Names, "说明.md") || !slices.Contains(query.Names, "说明") {
					t.Errorf("missing logical filename filter: %v", query.Names)
				}
				io.WriteString(w, `{"code":"0","data":{"entries":[{"id":10,"parentId":8,"libraryId":3,"type":"file","name":"说明","ext":"txt","path":"/docs/说明.txt"},{"id":9,"parentId":8,"libraryId":3,"type":"file","name":"说明","ext":"md","path":"/docs/说明.md"}]}}`)
			default:
				t.Errorf("unexpected parent: %d", query.ParentID)
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv(envBaseURL, server.URL)

	for _, locale := range []cliLocale{zhCN, enUS} {
		var stdout, stderr bytes.Buffer
		app := NewApp(&stdout, &stderr)
		app.locale = locale
		if code := app.Run([]string{"fs", "read", "--library-id", "3", "--node-id", "9"}); code != 0 || stdout.String() != content {
			t.Fatalf("raw read exited %d, stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		stdout.Reset()
		if code := app.Run([]string{"fs", "read", "--library-id", "3", "--path", "/docs/说明.md", "--json"}); code != 0 {
			t.Fatalf("path read exited %d: %s", code, &stderr)
		}
		var result struct {
			LibraryID, NodeID uint64
			Content           string
		}
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.LibraryID != 3 || result.NodeID != 9 || result.Content != content {
			t.Fatalf("unexpected JSON result %+v: %v", result, err)
		}
	}
}

func TestFSReadRejectsInvalidInputAndUnavailableContent(t *testing.T) {
	t.Setenv(envUsername, "reader")
	t.Setenv(envToken, "session-fixture")
	for _, tc := range []struct {
		name   string
		write  func(http.ResponseWriter)
		locked bool
	}{
		{"invalid UTF-8", func(w http.ResponseWriter) { w.Write([]byte{0xff, 0xfe}) }, false},
		{"over 8 MiB without length", func(w http.ResponseWriter) {
			w.(http.Flusher).Flush()
			io.WriteString(w, strings.Repeat("a", (8<<20)+1))
		}, false},
		{"locked library", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/directory/link":
					if tc.locked {
						w.WriteHeader(http.StatusForbidden)
						io.WriteString(w, `{"code":"LIBRARY_LOCKED","message":"library is locked"}`)
						return
					}
					fmt.Fprintf(w, `{"code":"0","data":"http://%s/api/v1/directory/content?token=read-fixture"}`, r.Host)
				case "/api/v1/directory/content":
					if tc.locked {
						t.Error("content requested for a locked library")
						return
					}
					tc.write(w)
				default:
					t.Errorf("unexpected path: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			code := NewApp(&stdout, &stderr).Run([]string{"fs", "read", "--library-id", "3", "--node-id", "9", "--base-url", server.URL})
			if code == 0 || stdout.Len() != 0 || stderr.Len() == 0 || strings.Contains(stderr.String(), "read-fixture") {
				t.Fatalf("exit=%d stdout length=%d stderr=%q", code, stdout.Len(), &stderr)
			}
			if tc.locked && !strings.Contains(stderr.String(), "LIBRARY_LOCKED") {
				t.Fatalf("missing API error: %s", &stderr)
			}
		})
	}
}

func TestFSReadArgumentValidation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected API request for invalid arguments")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	t.Setenv(envBaseURL, server.URL)
	t.Setenv(envUsername, "reader")
	t.Setenv(envToken, "session-fixture")
	for _, args := range [][]string{
		{"--node-id", "9"}, {"--library-id", "3"},
		{"--library-id", "3", "--path", "/x.md", "--node-id", "9"},
		{"--library-id", "3", "--path", "/x.md", "--node-id", "0"},
		{"--library-id", "3", "--path", "", "--node-id", "9"},
		{"--library-id", "3", "--node-id", "9", "unexpected"},
	} {
		var stdout, stderr bytes.Buffer
		if NewApp(&stdout, &stderr).Run(append([]string{"fs", "read"}, args...)) == 0 || stderr.Len() == 0 {
			t.Errorf("accepted invalid read arguments: %v", args)
		}
	}
}
