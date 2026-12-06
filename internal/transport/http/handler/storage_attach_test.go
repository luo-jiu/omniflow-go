package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAttachStorageOrphansRejectsAmbiguousPreview(t *testing.T) {
	r := gin.New()
	h := &DirectoryHandler{}
	r.POST("/libraries/:libraryId/storage-orphans/attach", h.AttachStorageOrphans)
	const path = "/libraries/42/storage-orphans/attach"
	const folder = `{"folderName":"Recovered"}`
	for _, tc := range []struct{ query, body string }{
		{"?dryRun=false&dryRun=true", folder}, {"?dryRun=", folder}, {"?dryRun=invalid", folder},
		{"?dry-run=true", folder}, {"?dryRun=%zz", folder}, {"?provider=unknown", folder},
		{"", `{"folderName":"Recovered","dryRun":true}`}, {"", folder + " {}"}, {"", `{}`},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", path+tc.query, strings.NewReader(tc.body)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s %s: status %d", tc.query, tc.body, w.Code)
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", path+"?dryRun=true", strings.NewReader(folder)))
	if w.Header().Get(dryRunHeaderKey) != "true" || w.Code != http.StatusInternalServerError {
		t.Fatalf("valid preview should reach the unconfigured service: %d %s", w.Code, w.Body.String())
	}
}
