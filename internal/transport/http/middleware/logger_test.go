package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestLoggerQueryPrivacy(t *testing.T) {
	const marker = "synthetic-private-marker"
	for _, tc := range []struct {
		name, method, path, raw, want string
		status                        int
	}{
		{"status", "GET", "/api/v1/auth/status", "username=" + marker + "&token=" + marker, "[redacted]", 200},
		{"logout failure", "DELETE", "/api/v1/auth/logout", "token=" + marker + "&dryRun=true&token=" + marker, "dryRun=true&[redacted]", 403},
		{"encoded and mixed case", "GET", "/read", "to%6ben=" + marker + "&ToKeN=" + marker + "&limit=20", "limit=20&[redacted]", 200},
		{"nested and unnamed", "GET", "/read", "url=https%3A%2F%2Fexample.invalid%2F%3Ftoken%3D" + marker + "&" + marker, "[redacted]", 400},
		{"malformed", "GET", "/read", "offset=%xy" + marker + "&limit=2;token=" + marker, "[redacted]", 400},
		{"pagination", "GET", "/read", "libraryId=3&limit=10&offset=0&visibleOnly=true", "libraryId=3&limit=10&offset=0&visibleOnly=true", 200},
		{"missing", "GET", "/read", "", "", 200},
		{"ordinary failure", "GET", "/read", "", "", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			router := gin.New()
			router.Use(RequestID(), Logger(slog.New(slog.NewJSONHandler(&buf, nil))))
			router.Handle(tc.method, tc.path, func(c *gin.Context) {
				if c.Request.URL.RawQuery != tc.raw || c.Request.RequestURI != c.Request.URL.RequestURI() {
					t.Fatal("request changed before reaching handler")
				}
				if c.Query("dryRun") == "true" {
					c.Header("X-Omniflow-Dry-Run", "true")
				}
				if tc.status >= 400 {
					_ = c.Error(errors.New("failed request: " + c.Request.RequestURI))
				}
				c.String(tc.status, "unchanged")
			})
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.URL.RawQuery = tc.raw
			req.RequestURI = req.URL.RequestURI()
			req.Header.Set("X-Request-ID", "check-id")
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			if res.Code != tc.status || res.Body.String() != "unchanged" || req.URL.RawQuery != tc.raw {
				t.Fatal("request or response changed")
			}
			if strings.Contains(buf.String(), marker) {
				t.Fatal("synthetic private value reached the request log")
			}
			var entry map[string]any
			if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
				t.Fatal(err)
			}
			if entry["query"] != tc.want || entry["status"] != float64(tc.status) || entry["method"] != tc.method ||
				entry["path"] != tc.path || entry["request_id"] != "check-id" || entry["actor_kind"] != "anonymous" ||
				entry["dry_run"] != (req.URL.Query().Get("dryRun") == "true") || entry["latency"] == nil {
				t.Fatal("request diagnostics changed")
			}
			if tc.status >= http.StatusBadRequest {
				msg, ok := entry["errors"].(string)
				if !ok || msg == "" || entry["error_count"] != float64(1) || (tc.raw == "" && !strings.Contains(msg, "failed request")) {
					t.Fatal("missing error diagnostics")
				}
			}
		})
	}
}
