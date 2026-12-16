package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestPresignedPutBoundsInactivityOnly(t *testing.T) {
	for _, scenario := range []string{"slow", "stalled", "cancelled", "early-reply", "oversized-reply"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				req, err := http.NewRequestWithContext(ctx, http.MethodPut, "https://storage.invalid", strings.NewReader("abcd"))
				if err != nil {
					t.Fatal(err)
				}
				transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					defer r.Body.Close()
					for range 4 {
						// 总耗时超过限时，每次读之间仍有进展。
						time.Sleep(uploadPartIdleTimeout / 2)
						if _, err := io.ReadFull(r.Body, make([]byte, 1)); err != nil {
							t.Fatal(err)
						}
						if scenario == "early-reply" {
							break
						}
					}
					switch scenario {
					case "cancelled":
						cancel()
						return nil, r.Context().Err()
					case "stalled":
						select {
						case <-r.Context().Done():
							return nil, r.Context().Err()
						case <-time.After(2 * uploadPartIdleTimeout):
							t.Fatal("stalled PUT did not time out")
						}
					}
					res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Etag": {`"ok"`}}, Body: http.NoBody}
					if scenario == "oversized-reply" {
						res.Body = io.NopCloser(strings.NewReader(strings.Repeat("a", maxPutReceiptBytes+1)))
					}
					return res, nil
				})
				etag, err := sendPresignedPut(req, transport)
				switch scenario {
				case "slow":
					if err != nil || etag != "ok" {
						t.Fatalf("slow part: %q, %v", etag, err)
					}
				case "cancelled":
					var failure *presignedPutFailure
					if !errors.Is(err, context.Canceled) || errors.As(err, &failure) {
						t.Fatalf("caller cancellation should not retry: %v", err)
					}
				case "oversized-reply":
					if err == nil || etag != "" {
						t.Fatal("accepted oversized receipt")
					}
				default:
					want := context.DeadlineExceeded
					if scenario == "early-reply" {
						want = io.ErrUnexpectedEOF
					}
					var failure *presignedPutFailure
					if etag != "" || !errors.As(err, &failure) || !failure.retryable() || !errors.Is(err, want) {
						t.Fatalf("expected retryable %v, got tag=%q err=%v", want, etag, err)
					}
				}
			})
		})
	}
}

func TestPresignedPutRejectsTruncatedSuccessResponse(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		w.Header().Set("Content-Length", "10")
		w.Header().Set("ETag", `"tag"`)
		_, _ = io.WriteString(w, "short")
	}))
	defer server.Close()
	client := NewClient(server.URL, "tester", "fixture")
	etag, err := client.PresignedPut(t.Context(), server.URL, strings.NewReader("data"), 4, "")
	var failure *presignedPutFailure
	if etag != "" || !errors.As(err, &failure) || !failure.retryable() || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated success: %q %v", etag, err)
	}
}

func TestPresignedPutStopsLateReadsBeforeReusingPart(t *testing.T) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, "https://storage.invalid", strings.NewReader("part"))
	if err != nil {
		t.Fatal(err)
	}
	var previous io.ReadCloser
	_, err = sendPresignedPut(req, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		previous = r.Body
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
	}))
	if err == nil {
		t.Fatal("expected failed PUT")
	}
	defer previous.Close()
	if n, err := previous.Read(make([]byte, 4)); n != 0 || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("previous request can still consume reused bytes: %d, %v", n, err)
	}
}

func TestUploadInvalidSignedTargetStopsEntireBatch(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/upload/parts/sign" {
			t.Errorf("unexpected PUT to %s", r.URL.Path)
			return
		}
		io.WriteString(w, `{"code":"0","data":{"parts":[{"partNumber":1,"url":"http://`+r.Host+`/put/1"},{"partNumber":2,"url":"http://unexpected@`+r.Host+`/put/2"}]}}`)
	}))
	defer server.Close()
	s := uploadFileSource{client: NewClient(server.URL, "tester", "fixture"), file: strings.NewReader("abcde"), size: 5, plan: UploadInitResult{UploadID: "test", Mode: "multipart", PartSize: 4, TotalParts: 2}}
	if _, err := s.uploadAllParts(t.Context(), nil); err == nil {
		t.Fatal("accepted an invalid URL")
	}
}
