package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMoveCLITargetLibrary(t *testing.T) {
	t.Setenv(envToken, "fixture")
	t.Setenv(envUsername, "tester")
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/nodes/library/4/root":
			io.WriteString(w, `{"code":"0","data":90}`)
		case "GET /api/v1/nodes/90/children":
			io.WriteString(w, `{"code":"0","data":[{"id":91,"name":"归宿","libraryId":4,"type":"dir"}]}`)
		case "PATCH /api/v1/nodes/move/batch":
			writes++
			var body MoveNodesBatchRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			if r.URL.Query().Get("dryRun") != "true" || r.Header.Get("Authorization") != "Bearer fixture" || body.LibraryID != 3 || body.TargetLibraryID != 4 || body.NewParentID != 91 || len(body.Items) != 1 || body.Items[0].NodeID != 11 {
				t.Errorf("invalid transfer request: %+v", body)
			}
			io.WriteString(w, `{"code":"0","data":{"movedCount":1,"movedNodeIds":[11],"affectedParentIds":[30,91],"transferredNodeIds":[11,12]}}`)
		default:
			t.Error("unexpected route", r.URL)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	t.Setenv(envBaseURL, server.URL)
	var out, stderr bytes.Buffer
	if code := NewApp(&out, &stderr).Run([]string{"fs", "mv", "--library-id", "3", "--node-id", "11", "--target-library-id", "4", "--new-parent-path", "/归宿", "--dry-run", "--json"}); code != 0 || writes != 1 || !strings.Contains(out.String(), "transferredNodeIds") {
		t.Fatalf("%d %s %s", code, &out, &stderr)
	}
}
