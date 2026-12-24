package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"

	"omniflow-go/internal/authz"
	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"
)

func TestUseCaseResultKeepsPlainDataWithDryRunHeader(t *testing.T) {
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	MarkDryRunHeader(ctx, true)
	respondUseCase(ctx, false, nil)

	var body Result
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Data != false || rec.Header().Get(dryRunHeaderKey) != "true" {
		t.Fatalf("unexpected plain result: %s", rec.Body)
	}
}

func TestUseCaseResultRegistersFailureOnce(t *testing.T) {
	for _, wrapped := range []bool{false, true} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		err := fmt.Errorf("wrapped: %w", usecase.ErrNodeNameConflict)
		if wrapped {
			respondUseCaseWithDryRun(ctx, true, "ignored", err)
		} else {
			respondUseCase(ctx, "ignored", err)
		}
		if len(ctx.Errors) != 1 || ctx.Errors[0].Err != err || rec.Code != http.StatusConflict || rec.Header().Get(dryRunHeaderKey) != "" {
			t.Fatalf("wrapped=%t: unexpected error response %d, errors=%v", wrapped, rec.Code, ctx.Errors)
		}
	}
}

func TestSuccessWithDryRun(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)

	SuccessWithDryRun(ctx, true, map[string]any{"name": "demo"})

	if got := rec.Header().Get(dryRunHeaderKey); got != "true" {
		t.Fatalf("expected dry-run header=true, got %q", got)
	}

	var resp Result
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	dataMap, ok := resp.Data.(map[string]any)
	if !ok {
		t.Fatalf("expected map data, got %T", resp.Data)
	}
	if dry, ok := dataMap["dryRun"].(bool); !ok || !dry {
		t.Fatalf("expected dryRun=true in response data, got %v", dataMap["dryRun"])
	}
}

func TestSuccessNoDataWithDryRun(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)

	SuccessNoDataWithDryRun(ctx, true)

	if got := rec.Header().Get(dryRunHeaderKey); got != "true" {
		t.Fatalf("expected dry-run header=true, got %q", got)
	}

	var resp Result
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	dataMap, ok := resp.Data.(map[string]any)
	if !ok {
		t.Fatalf("expected map data, got %T", resp.Data)
	}
	if dry, ok := dataMap["dryRun"].(bool); !ok || !dry {
		t.Fatalf("expected dryRun=true in response data, got %v", dataMap["dryRun"])
	}
}

func TestMarkDryRunHeader(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)

	MarkDryRunHeader(ctx, false)
	if got := rec.Header().Get(dryRunHeaderKey); got != "" {
		t.Fatalf("expected empty header when dryRun=false, got %q", got)
	}

	MarkDryRunHeader(ctx, true)
	if got := rec.Header().Get(dryRunHeaderKey); got != "true" {
		t.Fatalf("expected dry-run header=true, got %q", got)
	}
}

func TestErrorResultKeepsLegacyEnvelope(t *testing.T) {
	for _, scenario := range []struct {
		name, code, message, reason string
		status                      int
		err                         error
	}{
		{"duplicate", "A000001", "同一目录下已存在同名节点", "NODE_NAME_CONFLICT", 409, usecase.ErrNodeNameConflict},
		{"wrapped", "A000001", "create node: 同一目录下已存在同名节点", "NODE_NAME_CONFLICT", 409,
			fmt.Errorf("create node: %w", usecase.ErrNodeNameConflict)},
		{"stale", "A000001", "resource conflict: stale version", "", 409,
			fmt.Errorf("%w: stale version", usecase.ErrConflict)},
		{"locked", "LIBRARY_LOCKED", authz.ErrLibraryLocked.Error(), "", 423, authz.ErrLibraryLocked},
		{"unauthenticated", "A00200", "user token validation failed", "", 401, usecase.ErrUnauthorized},
		{"other", "B000001", "other error", "", 500, errors.New("other error")},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Set(middleware.RequestIDKey, "test-request")
			HandleUseCaseError(ctx, scenario.err)

			if recorder.Code != scenario.status {
				t.Fatalf("status %d: %s", recorder.Code, recorder.Body)
			}
			var body map[string]any
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			legacyFields := map[string]any{
				"code": scenario.code, "message": scenario.message, "data": nil, "request_id": "test-request",
			}
			if scenario.reason != "" {
				legacyFields["reason"] = scenario.reason
			}
			if !reflect.DeepEqual(body, legacyFields) {
				t.Fatalf("unexpected envelope: %#v", body)
			}
		})
	}
}

func TestUnauthorizedMiddlewareKeepsLegacyEnvelope(t *testing.T) {
	router := gin.New()
	router.Use(middleware.Auth(middleware.AuthOptions{}))
	router.GET("/protected", func(ctx *gin.Context) { t.Error("unauthenticated request reached handler") })
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/protected", nil))
	if recorder.Code != http.StatusUnauthorized ||
		recorder.Body.String() != `{"code":"A00200","message":"user token validation failed","data":null,"request_id":""}` {
		t.Fatalf("unexpected unauthorized response: %d %s", recorder.Code, recorder.Body)
	}
}
