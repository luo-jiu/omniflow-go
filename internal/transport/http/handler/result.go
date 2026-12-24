package handler

import (
	"errors"
	"net/http"

	"omniflow-go/internal/authz"
	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"

	"github.com/gin-gonic/gin"
)

const (
	SuccessCode         = "0"
	ClientErrorCode     = "A000001"
	UnauthorizedCode    = "A00200"
	PermissionDenied    = "A000403"
	ServiceErrorCode    = "B000001"
	dryRunHeaderKey     = "X-Omniflow-Dry-Run"
	defaultSuccessMsg   = "success"
	defaultInternalMsg  = "internal server error"
	defaultBadRequest   = "invalid request parameters"
	defaultUnauthorzied = "user token validation failed"
)

type Result struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Data      any    `json:"data"`
	RequestID string `json:"request_id"`
	Reason    string `json:"reason,omitempty"`
}

func respondUseCase(ctx *gin.Context, data any, err error) {
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	Success(ctx, data)
}

// 仅用于预演时包装结果的接口。只标记预演响应头的接口仍用 respondUseCase。
func respondUseCaseWithDryRun(ctx *gin.Context, dryRun bool, data any, err error) {
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	SuccessWithDryRun(ctx, dryRun, data)
}

func Success(ctx *gin.Context, data any) {
	respond(ctx, http.StatusOK, SuccessCode, defaultSuccessMsg, data)
}

func SuccessNoData(ctx *gin.Context) {
	Success(ctx, nil)
}

// SuccessWithDryRun 在 dry-run 模式下返回统一包装，便于调用方识别“模拟结果”。
func SuccessWithDryRun(ctx *gin.Context, dryRun bool, data any) {
	if !dryRun {
		Success(ctx, data)
		return
	}

	MarkDryRunHeader(ctx, true)
	Success(ctx, map[string]any{
		"dryRun": true,
		"result": data,
	})
}

// SuccessNoDataWithDryRun 在 dry-run 模式下返回明确标记，避免与真实执行混淆。
func SuccessNoDataWithDryRun(ctx *gin.Context, dryRun bool) {
	if !dryRun {
		SuccessNoData(ctx)
		return
	}

	MarkDryRunHeader(ctx, true)
	Success(ctx, map[string]any{
		"dryRun": true,
	})
}

// MarkDryRunHeader 在 dry-run 请求中补充统一响应头，便于中间层/调用方识别模拟执行。
func MarkDryRunHeader(ctx *gin.Context, dryRun bool) {
	if !dryRun {
		return
	}
	ctx.Header(dryRunHeaderKey, "true")
}

func BadRequest(ctx *gin.Context, message string) {
	if message == "" {
		message = defaultBadRequest
	}
	respond(ctx, http.StatusBadRequest, ClientErrorCode, message, nil)
}

func Unauthorized(ctx *gin.Context, message string) {
	if message == "" {
		message = defaultUnauthorzied
	}
	respond(ctx, http.StatusUnauthorized, UnauthorizedCode, message, nil)
}

func Forbidden(ctx *gin.Context, message string) {
	if message == "" {
		message = "permission denied"
	}
	respond(ctx, http.StatusForbidden, PermissionDenied, message, nil)
}

func InternalError(ctx *gin.Context, message string) {
	if message == "" {
		message = defaultInternalMsg
	}
	respond(ctx, http.StatusInternalServerError, ServiceErrorCode, message, nil)
}

func HandleUseCaseError(ctx *gin.Context, err error) {
	if err == nil {
		return
	}
	// 统一挂载到 gin 上下文，供请求日志中间件输出错误摘要。
	_ = ctx.Error(err)

	switch {
	case errors.Is(err, authz.ErrLibraryLocked):
		respond(ctx, http.StatusLocked, "LIBRARY_LOCKED", err.Error(), nil)
	case errors.Is(err, authz.ErrLibraryChallenge):
		respond(ctx, http.StatusConflict, "LIBRARY_CHALLENGE_INVALID", err.Error(), nil)
	case errors.Is(err, authz.ErrLibraryUnlockBusy):
		respond(ctx, http.StatusServiceUnavailable, ServiceErrorCode, err.Error(), nil)
	case errors.Is(err, usecase.ErrInvalidArgument):
		BadRequest(ctx, err.Error())
	case errors.Is(err, usecase.ErrInvalidCredentials):
		Unauthorized(ctx, err.Error())
	case errors.Is(err, usecase.ErrUnauthorized):
		Unauthorized(ctx, "")
	case errors.Is(err, authz.ErrPermissionDenied):
		Forbidden(ctx, "")
	case errors.Is(err, usecase.ErrForbidden):
		Forbidden(ctx, "")
	case errors.Is(err, usecase.ErrNotFound):
		respond(ctx, http.StatusNotFound, ClientErrorCode, err.Error(), nil)
	case errors.Is(err, usecase.ErrNodeNameConflict):
		writeResult(ctx, http.StatusConflict, Result{
			Code:    ClientErrorCode,
			Message: err.Error(),
			Reason:  "NODE_NAME_CONFLICT",
		})
	case errors.Is(err, usecase.ErrConflict):
		respond(ctx, http.StatusConflict, ClientErrorCode, err.Error(), nil)
	case errors.Is(err, usecase.ErrExpired):
		// 直传会话 lease 过期：客户端应重新 init 而不是重试现有 uploadId。
		respond(ctx, http.StatusGone, ClientErrorCode, err.Error(), nil)
	default:
		InternalError(ctx, err.Error())
	}
}

func respond(ctx *gin.Context, statusCode int, code, message string, data any) {
	writeResult(ctx, statusCode, Result{Code: code, Message: message, Data: data})
}

func writeResult(ctx *gin.Context, statusCode int, result Result) {
	result.RequestID = ctx.GetString(middleware.RequestIDKey)
	ctx.JSON(statusCode, result)
}
