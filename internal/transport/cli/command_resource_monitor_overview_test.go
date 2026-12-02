package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLibraryOverviewCommand(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "session")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/libraries/3/overview" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer session" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		fmt.Fprint(w, `{"code":"0","data":{"libraryId":3,"generatedAt":"2026-01-01T00:00:00Z","buckets":[]}}`)
	}))
	t.Cleanup(server.Close)
	t.Setenv(envBaseURL, server.URL)
	for _, tc := range []struct {
		args     []string
		succeeds bool
		want     string
	}{
		{[]string{"--library-id", "3", "--json"}, true, `"buckets": []`},
		{[]string{"--library-id", "3"}, true, "library=3"},
		{nil, false, "--library-id"}, {[]string{"--library-id", "3", "x"}, false, "x"},
	} {
		var out, stderr bytes.Buffer
		code := NewApp(&out, &stderr).Run(append([]string{"resource-monitor", "overview"}, tc.args...))
		if (code == 0) != tc.succeeds || !strings.Contains(out.String()+stderr.String(), tc.want) {
			t.Fatal(code, out.String(), stderr.String())
		}
	}
}
