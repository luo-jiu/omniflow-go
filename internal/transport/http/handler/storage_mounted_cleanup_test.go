package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMountedCleanupRejectsAmbiguousRequests(t *testing.T) {
	r := gin.New()
	h := &DirectoryHandler{}
	r.POST("/libraries/:libraryId/storage-orphans/cleanup-mounted", h.CleanupMountedStorage)
	const route = "/libraries/9/storage-orphans/cleanup-mounted"
	const previewBody = `{"folderId":100,"deleteBytesFrom":"A","keepBytesFrom":"B"}`
	executeBody := strings.TrimSuffix(previewBody, "}") + `,"plan":"` + strings.Repeat("a", 64) + `"}`
	for _, tc := range []struct{ query, body string }{
		{"", executeBody}, {"?dryRun=false&dryRun=true", executeBody}, {"?dryRun=false&x=y", executeBody},
		{"?dry-run=true", executeBody}, {"?dryRun=", executeBody}, {"?dryRun=invalid", executeBody},
		{"?dryRun=false", previewBody}, {"?dryRun=false", strings.ReplaceAll(executeBody, strings.Repeat("a", 64), strings.Repeat("z", 64))},
		{"?dryRun=true", executeBody}, {"?dryRun=true", previewBody + " {}"}, {"?dryRun=true", strings.Replace(previewBody, `"B"`, `"a"`, 1)},
		{"?dryRun=true", strings.TrimSuffix(previewBody, "}") + `,"dryRun":false}`},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", route+tc.query, strings.NewReader(tc.body)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s %s: got %d", tc.query, tc.body, w.Code)
		}
	}
	for _, tc := range []struct{ query, body string }{{"?dryRun=true", previewBody}, {"?dryRun=false", executeBody}} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", route+tc.query, strings.NewReader(tc.body)))
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected to reach unconfigured usecase: %d", w.Code)
		}
	}
}
