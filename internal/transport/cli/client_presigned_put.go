package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	uploadPartIdleTimeout = time.Minute
	maxPutReceiptBytes    = 8 << 10
)

// 预签名地址包含临时凭据，错误诊断不能把 URL 或对象存储响应体写到终端。
type presignedPutFailure struct {
	status int
	cause  error
}

func (e *presignedPutFailure) Error() string {
	if e.status == 0 {
		return "presigned put: transport failure"
	}
	return fmt.Sprintf("presigned put failed: http %d", e.status)
}

func (e *presignedPutFailure) Unwrap() error { return e.cause }

func (e *presignedPutFailure) retryable() bool {
	return e.status == 0 || e.status == http.StatusRequestTimeout ||
		e.status == http.StatusTooManyRequests || e.status >= http.StatusInternalServerError
}

func validPresignedTarget(raw string) bool {
	target, err := url.Parse(raw)
	return err == nil && (target.Scheme == "https" || target.Scheme == "http") &&
		target.Hostname() != "" && target.User == nil && target.Fragment == ""
}

// PresignedPut 使用独立的裸 PUT 请求，不携带服务端认证，不跟随重定向。
func (c *Client) PresignedPut(
	ctx context.Context,
	presignedURL string,
	body io.Reader,
	contentLength int64,
	contentType string,
) (string, error) {
	if !validPresignedTarget(presignedURL) || body == nil || contentLength <= 0 {
		return "", fmt.Errorf("invalid presigned put request")
	}
	ctx, release := c.sessionContext(ctx)
	defer release()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, presignedURL, body)
	if err != nil {
		return "", fmt.Errorf("invalid presigned put request")
	}
	req.ContentLength = contentLength
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return sendPresignedPut(req, http.DefaultTransport)
}

// HTTP 传输层异步读取请求体。只在读取新字节时重置空闲计时，不能用固定总时限截断大分片。
type uploadPartBody struct {
	io.ReadCloser
	mu   sync.Mutex
	idle *time.Timer
	sent int64
}

func (b *uploadPartBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.idle == nil {
		return 0, io.ErrClosedPipe
	}
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.sent += int64(n)
		b.idle.Reset(uploadPartIdleTimeout)
	}
	return n, err
}

// 服务器可以提前应答。等待在途读取结束并阻止迟到的读取，调用方随后才能复用流式分片缓冲区。
func (b *uploadPartBody) finish() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.idle.Stop()
	b.idle = nil
	return b.sent
}

func sendPresignedPut(req *http.Request, transport http.RoundTripper) (string, error) {
	parent := req.Context()
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	idle := time.AfterFunc(uploadPartIdleTimeout, func() { cancel(context.DeadlineExceeded) })

	req = req.WithContext(ctx)
	body := &uploadPartBody{ReadCloser: req.Body, idle: idle}
	req.Body = body
	res, err := transport.RoundTrip(req)
	if err == nil {
		defer res.Body.Close()
		if res.StatusCode < http.StatusOK || res.StatusCode >= http.StatusMultipleChoices {
			body.finish()
			return "", &presignedPutFailure{status: res.StatusCode}
		}
		// 只丢弃少量响应数据。2xx 但响应中断时，不能仅凭 ETag 报告成功。
		var bytes int64
		bytes, err = io.Copy(io.Discard, io.LimitReader(res.Body, maxPutReceiptBytes+1))
		if bytes > maxPutReceiptBytes {
			err = fmt.Errorf("presigned put: oversized receipt")
		}
	}
	sent := body.finish()
	if parent.Err() != nil {
		return "", parent.Err()
	}
	if ctx.Err() != nil {
		return "", &presignedPutFailure{cause: context.Cause(ctx)}
	}
	if err != nil {
		return "", &presignedPutFailure{cause: err}
	}
	if sent != req.ContentLength {
		return "", &presignedPutFailure{cause: io.ErrUnexpectedEOF}
	}
	return strings.Trim(strings.TrimSpace(res.Header.Get("ETag")), "\""), nil
}
