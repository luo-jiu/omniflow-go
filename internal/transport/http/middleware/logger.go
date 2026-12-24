package middleware

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"omniflow-go/internal/actor"

	"github.com/gin-gonic/gin"
)

// logQuery 仅保留已知的数值和布尔诊断参数，不回显自由文本、凭证和未知参数。
func logQuery(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	var safe strings.Builder
	redacted := false
	for field := range strings.SplitSeq(raw, "&") {
		key, value, _ := strings.Cut(field, "=")
		keep := false
		switch key {
		case "limit", "offset", "size", "lastId", "libraryId", "library_id", "nodeId", "node_id", "expiry":
			_, err := strconv.ParseUint(value, 10, 64)
			keep = err == nil
		case "dryRun", "dry_run", "visibleOnly", "enabled", "presetsOnly":
			_, err := strconv.ParseBool(value)
			keep = err == nil
		}
		if !keep {
			redacted = true
			continue
		}
		safe.WriteString(field)
		safe.WriteByte('&')
	}
	if !redacted {
		return raw, false
	}
	safe.WriteString("[redacted]")
	return safe.String(), true
}

// Logger 记录请求诊断信息，不修改业务处理所收到的请求。
func Logger(logger *slog.Logger) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		start := time.Now()
		path := ctx.Request.URL.Path
		query, redacted := logQuery(ctx.Request.URL.RawQuery)

		ctx.Next()

		principal := ActorFromContext(ctx)
		actorID := principal.ID
		actorKind := principal.Kind
		if principal.IsZero() {
			actorID = actor.Anonymous().ID
			actorKind = actor.Anonymous().Kind
		}

		args := []any{
			"method", ctx.Request.Method,
			"path", path,
			"query", query,
			"status", ctx.Writer.Status(),
			"latency", time.Since(start),
			"client_ip", ctx.ClientIP(),
			"request_id", ctx.GetString(RequestIDKey),
			"actor_id", actorID,
			"actor_kind", actorKind,
			"dry_run", strings.EqualFold(ctx.Writer.Header().Get("X-Omniflow-Dry-Run"), "true"),
		}
		if len(ctx.Errors) > 0 {
			args = append(args, "error_count", len(ctx.Errors))
			// 错误消息和元数据也可能包含原始请求地址。
			if redacted {
				args = append(args, "errors", fmt.Sprintf("%T", ctx.Errors.Last().Err))
			} else {
				args = append(args, "errors", strings.TrimSpace(ctx.Errors.String()))
			}
		}

		logger.Info("http request", args...)
	}
}
