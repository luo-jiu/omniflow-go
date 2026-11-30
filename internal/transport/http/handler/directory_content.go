package handler

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"omniflow-go/internal/transport/http/middleware"
	"omniflow-go/internal/usecase"

	"github.com/gin-gonic/gin"
)

func directoryContentURL(request *http.Request, token string) string {
	scheme := "http"
	if request.TLS != nil || strings.EqualFold(request.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	content := url.URL{
		Scheme: scheme, Host: request.Host, Path: middleware.DirectoryContentPath,
		RawQuery: url.Values{"token": {token}}.Encode(),
	}
	return content.String()
}

// ServeDirectoryContent 用短期凭证提供支持 Range 的私有文件流。
func (h *DirectoryHandler) ServeDirectoryContent(ctx *gin.Context) {
	ctx.Header("Access-Control-Allow-Origin", "*")
	ctx.Header("Access-Control-Expose-Headers", "Accept-Ranges, Content-Length, Content-Range, ETag")
	ctx.Header("Cache-Control", "private, no-store")
	ctx.Header("X-Content-Type-Options", "nosniff")
	ctx.Header("Content-Security-Policy", "sandbox; default-src 'none'")
	ctx.Header("Referrer-Policy", "no-referrer")
	if ctx.Request.Method == http.MethodOptions {
		ctx.Header("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		ctx.Header("Access-Control-Allow-Headers", "Range, If-Match, If-Range, If-None-Match")
		ctx.Status(http.StatusNoContent)
		return
	}
	if h.directoryUseCase == nil {
		InternalError(ctx, "directory service not configured")
		return
	}
	content, err := h.directoryUseCase.OpenDirectoryContent(
		ctx.Request.Context(), middleware.DirectoryContentToken(ctx), ctx.Request.Method == http.MethodHead,
	)
	if err != nil {
		HandleUseCaseError(ctx, err)
		return
	}
	defer content.Close()
	serveDirectoryContent(ctx.Writer, ctx.Request, content)
}

func serveDirectoryContent(w http.ResponseWriter, request *http.Request, content usecase.DirectoryContent) {
	if content.Info.ETag != "" && !strings.ContainsAny(content.Info.ETag, "\"\r\n") {
		w.Header().Set("ETag", `"`+content.Info.ETag+`"`)
	}
	contentType := content.Info.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)

	reader := &directoryRangeReader{ReadSeeker: content.Reader, size: content.Info.Size}
	writer := &directoryStreamWriter{ResponseWriter: w, ctx: content.Context, controller: http.NewResponseController(w)}
	http.ServeContent(writer, request, "", time.Time{}, reader)
}

// StatObject 已提供总大小，ServeContent 探测大小时不转发额外的对象请求。
type directoryRangeReader struct {
	io.ReadSeeker
	size      int64
	pos       int64
	streamPos int64
}

func (r *directoryRangeReader) Read(buffer []byte) (int, error) {
	if r.ReadSeeker == nil {
		return 0, io.EOF
	}
	if r.streamPos != r.pos {
		if _, err := r.ReadSeeker.Seek(r.pos, io.SeekStart); err != nil {
			return 0, err
		}
		r.streamPos = r.pos
	}
	read, err := r.ReadSeeker.Read(buffer)
	r.pos += int64(read)
	r.streamPos += int64(read)
	return read, err
}

func (r *directoryRangeReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.pos
	case io.SeekEnd:
		offset += r.size
	default:
		return r.pos, io.ErrUnexpectedEOF
	}
	if offset < 0 || offset > r.size {
		return r.pos, io.ErrUnexpectedEOF
	}
	r.pos = offset
	return r.pos, nil
}

type directoryStreamWriter struct {
	http.ResponseWriter
	ctx        context.Context
	controller *http.ResponseController
}

func (w *directoryStreamWriter) WriteHeader(status int) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.ResponseWriter.WriteHeader(status)
}

func (w *directoryStreamWriter) Write(payload []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	// 小块持续发送时滚动写入超时，并为停滞的客户端保留等待上限。
	_ = w.controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return w.ResponseWriter.Write(payload)
}
