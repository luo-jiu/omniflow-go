package handler

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMoveRejectsInvalidDestinationLibrary(t *testing.T) {
	r := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(r)
	ctx.Request = httptest.NewRequest("PATCH", "/api/v1/nodes/move/batch?dryRun=true", strings.NewReader(`{"libraryId":3,"targetLibraryId":0,"newParentId":40,"items":[{"nodeId":32}]}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	NewNodeHandler(nil).MoveNodesBatch(ctx)
	if r.Code != 400 || r.Header().Get(dryRunHeaderKey) != "true" || !strings.Contains(r.Body.String(), "code") {
		t.Fatal(r.Code, r.Body.String())
	}
}
