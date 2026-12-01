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

func TestLibraryTagClientContract(t *testing.T) {
	client := NewClient("http://example.test", "tester", "test-token")
	calls := 0
	client.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Fatal("missing authorization")
		}
		switch calls {
		case 1:
			if r.Method != "GET" || r.URL.Path != "/api/v1/tags" || r.URL.Query().Get("libraryId") != "3" || r.URL.Query().Get("keyword") != "日语%" || r.URL.Query().Get("cursor") != "opaque+cursor" || r.URL.Query().Get("nodeId") != "9" || r.URL.Query().Get("ids") != "4,5" {
				t.Fatal(r.URL)
			}
			if r.URL.Query().Get("usage") != "file_label" || r.URL.Query().Get("presetsOnly") != "1" {
				t.Fatal(r.URL)
			}
		case 2:
			if r.Method != "PUT" || r.URL.Path != "/api/v1/tags/4" || r.URL.Query().Get("dryRun") != "true" {
				t.Fatal(r.URL)
			}
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if len(payload) != 2 || payload["libraryId"] != float64(3) || payload["enabled"] != float64(0) {
				t.Fatal(payload)
			}
		case 3:
			if r.Method != "DELETE" || r.URL.Path != "/api/v1/tags/4" || r.URL.Query().Get("libraryId") != "3" || r.URL.Query().Get("dryRun") != "true" {
				t.Fatal(r.URL)
			}
		case 4:
			if r.Method != "GET" || r.URL.Path != "/api/v1/nodes/file-labels" ||
				r.URL.Query().Get("libraryId") != "3" || r.URL.Query().Get("nodeIds") != "9,15" {
				t.Fatal(r.URL)
			}
		case 5:
			if r.Method != "POST" || r.URL.Path != "/api/v1/tags" || r.URL.Query().Get("dryRun") != "true" {
				t.Fatal(r.URL)
			}
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload["usage"] != "file_label" || payload["presetKey"] != "red" {
				t.Fatal(payload)
			}
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":{"entries":[],"hasMore":true,"nextCursor":"next"}}`))}, nil
	})
	page, err := client.ListLibraryTags(context.Background(), LibraryTagQuery{
		LibraryID: 3, NodeID: 9, IDs: "4,5", Keyword: "日语%", Cursor: "opaque+cursor",
		Limit: 20, Usage: "file_label", PresetsOnly: true,
	})
	if err != nil || page["nextCursor"] != "next" {
		t.Fatal(page, err)
	}
	zero := 0
	if _, err := client.SaveLibraryTag(context.Background(), 4, LibraryTagMutation{LibraryID: 3, Enabled: &zero}, true); err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteLibraryTag(context.Background(), 3, 4, true); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListFileLabelBadges(context.Background(), 3, "9,15"); err != nil {
		t.Fatal(err)
	}
	usage, preset, name := "file_label", "red", "红色"
	if _, err := client.SaveLibraryTag(context.Background(), 0, LibraryTagMutation{
		LibraryID: 3, Name: &name, Usage: &usage, PresetKey: &preset,
	}, true); err != nil {
		t.Fatal(err)
	}
	if calls != 5 {
		t.Fatalf("unexpected retry: %d", calls)
	}
}

func TestLibraryTagCLIUsesPartialFieldsAndSinglePage(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method == "PUT" {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if len(body) != 3 || body["description"] != "" || body["enabled"] != float64(0) || body["libraryId"] != float64(3) {
				t.Fatal(body)
			}
			if r.URL.Query().Get("dryRun") != "true" {
				t.Fatal(r.URL)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":"0","data":{"entries":[],"hasMore":true,"nextCursor":"page-2"}}`)
	}))
	defer server.Close()
	t.Setenv(envToken, "test-token")
	t.Setenv(envUsername, "tester")
	for _, args := range [][]string{
		{"tag", "ls", "--library-id", "3", "--keyword", "日语", "--json", "--base-url", server.URL},
		{"tag", "update", "--library-id", "3", "--id", "4", "--description", "", "--enabled", "0", "--dry-run", "--json", "--base-url", server.URL},
	} {
		out, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		if NewApp(out, stderr).Run(args) != 0 {
			t.Fatal(stderr.String())
		}
	}
	if requests != 2 {
		t.Fatalf("unexpected automatic pagination/retry: %d", requests)
	}
}

func TestLibraryTagCLIValidationAndHelp(t *testing.T) {
	out, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	app := NewApp(out, stderr)
	if app.Run([]string{"help", "tag", "create", "--examples"}) != 0 || !strings.Contains(out.String(), "--dry-run") {
		t.Fatal(out.String(), stderr.String())
	}
	for _, args := range [][]string{
		{"tag", "ls"}, {"tag", "ls", "--library-id", "3", "extra"},
		{"tag", "ls", "--library-id", "3", "--limit", "101"},
		{"tag", "ls", "--library-id", "3", "--ids", "0"},
		{"tag", "ls", "--library-id", "3", "--usage", "unknown"},
		{"tag", "ls", "--library-id", "3", "--path", ""},
		{"tag", "ls", "--library-id", "3", "--node-id", "9", "--path", "/样例"},
		{"tag", "badges", "--library-id", "3", "--node-ids", "0"},
		{"tag", "create", "--library-id", "3", "--name", " "},
		{"tag", "update", "--library-id", "3", "--id", "4"},
		{"tag", "update", "--library-id", "3", "--id", "4", "--enabled", "2"},
		{"tag", "rm", "--library-id", "3"},
	} {
		if app.Run(args) == 0 {
			t.Fatal(args)
		}
	}
}

func TestTagListByPathReturnsOnlyMatchingNodeLabels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/nodes/metadata/query":
			io.WriteString(w, `{"code":"0","data":{"entries":[{"id":9,"libraryId":3,"type":"file","path":"/样例.md"}]}}`)
		case "/api/v1/tags":
			query := r.URL.Query()
			if query.Get("nodeId") != "9" || query.Get("libraryId") != "3" || query.Get("usage") != "file_label" {
				t.Errorf("unexpected tag filter %s", r.URL.RawQuery)
			}
			io.WriteString(w, `{"code":"0","data":{"entries":[{"id":6,"name":"红色","color":"#E34D59"}],"hasMore":false}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "test-token")
	t.Setenv(envBaseURL, server.URL)
	var out, stderr bytes.Buffer
	app := NewApp(&out, &stderr)
	if app.Run([]string{"tag", "ls", "--library-id", "3", "--path", "/样例.md", "--usage", "file_label", "--json"}) != 0 ||
		!strings.Contains(out.String(), "红色") {
		t.Fatalf("stdout=%s stderr=%s", out.String(), stderr.String())
	}
}
