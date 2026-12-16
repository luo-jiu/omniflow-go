package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestUploadFileRetriesOnlyFailedSectionAndChecksReceipt(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "test-token")
	filePath := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(filePath, []byte("abcdefghijklm"), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var requests [][]int
	var completion UploadCompleteRequest
	var checked string
	puts := map[string][]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/upload/init":
			io.WriteString(w, `{"code":"0","data":{"uploadId":"fixture","mode":"multipart","partSize":5,"totalParts":3}}`)
		case "/api/v1/upload/parts/sign":
			var requested UploadSignPartsRequest
			if err := json.NewDecoder(r.Body).Decode(&requested); err != nil {
				t.Error(err)
				return
			}
			requests = append(requests, requested.PartNumbers)
			var signed []SignedUploadPart
			for _, n := range requested.PartNumbers {
				signed = append(signed, SignedUploadPart{PartNumber: n, URL: fmt.Sprintf("http://%s/put/%d?attempt=%d", r.Host, n, len(requests))})
			}
			json.NewEncoder(w).Encode(map[string]any{"code": "0", "data": UploadSignPartsResult{Parts: signed}})
		case "/put/1", "/put/2", "/put/3":
			if r.Method != http.MethodPut || r.Header.Get("Authorization") != "" {
				t.Errorf("unexpected PUT headers or method on %s", r.URL.Path)
			}
			part, err := io.ReadAll(r.Body)
			if err != nil || int64(len(part)) != r.ContentLength {
				t.Errorf("bad upload range %s, %v", r.URL.Path, err)
			}
			puts[r.URL.Path] = append(puts[r.URL.Path], string(part))
			if r.URL.Path == "/put/2" && r.URL.Query().Get("attempt") == "1" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("ETag", `"`+r.URL.Path+`"`)
		case "/api/v1/upload/complete":
			if err := json.NewDecoder(r.Body).Decode(&completion); err != nil {
				t.Error(err)
			}
			// 2xx 但回执丢失时同样必须核对，不可报告 ID 为零的节点或丢弃会话。
			io.WriteString(w, `{"code":"0","data":null}`)
		case "/api/v1/upload/complete/status":
			checked = r.URL.Query().Get("clientOperationId")
			io.WriteString(w, `{"code":"0","data":{"state":"committed","node":{"id":24,"libraryId":3,"name":"upload","fileSize":13}}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	var stdout, stderr bytes.Buffer
	code := NewApp(&stdout, &stderr).Run([]string{"upload", "file", "--base-url", server.URL, "--library-id", "3", "--file", filePath, "--json"})
	var node Node
	if code != 0 || json.Unmarshal(stdout.Bytes(), &node) != nil || node.ID != 24 {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, &stdout, &stderr)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 || !slices.Equal(requests[0], []int{1, 2, 3}) || !slices.Equal(requests[1], []int{2}) {
		t.Fatalf("signed %v", requests)
	}
	if !slices.Equal(puts["/put/1"], []string{"abcde"}) || !slices.Equal(puts["/put/2"], []string{"fghij", "fghij"}) || !slices.Equal(puts["/put/3"], []string{"klm"}) {
		t.Fatalf("wrong bytes %v", puts)
	}
	want := []UploadCompletedPart{{1, "/put/1"}, {2, "/put/2"}, {3, "/put/3"}}
	if checked == "" || checked != completion.ClientOperationID || !slices.Equal(completion.Parts, want) {
		t.Fatalf("receipt %q %+v", checked, completion)
	}
}

func TestUploadInvalidBatchDoesNotStartAnyPUT(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/upload/parts/sign" {
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
		fmt.Fprintf(w, `{"code":"0","data":{"parts":[{"partNumber":1,"url":"http://%s/put/1"}]}}`, r.Host)
	}))
	defer server.Close()
	s := uploadFileSource{
		client: NewClient(server.URL, "tester", "test-token"),
		file:   strings.NewReader("abcde"), size: 5,
		plan: UploadInitResult{UploadID: "fixture", Mode: "multipart", PartSize: 4, TotalParts: 2},
	}
	if _, err := s.uploadAllParts(context.Background(), nil); err == nil {
		t.Fatal("accepted missing part signature")
	}
	s.plan.PartSize = 0
	if _, err := s.uploadAllParts(context.Background(), nil); err == nil {
		t.Fatal("accepted zero part size")
	}
}

func TestUploadSingleRejectsRedirectAndRedactsSignedURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/put" {
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
		w.Header().Set("Location", "/rejected")
		w.WriteHeader(http.StatusFound)
		io.WriteString(w, "redaction-marker")
	}))
	client := NewClient(server.URL, "tester", "test-token")
	put := func() error {
		_, err := client.PresignedPut(context.Background(), server.URL+"/put?signature=redaction-marker", strings.NewReader("a"), 1, "")
		if err == nil || strings.Contains(err.Error(), "redaction-marker") {
			t.Errorf("incorrect PUT error %v", err)
		}
		return err
	}
	err := put()
	server.Close()
	if err != nil && !strings.Contains(err.Error(), "302") {
		t.Errorf("redirect: %v", err)
	}
	put()
}

func TestUploadSingleCancelsBeforeCommitAndRetainsUncertainCommit(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "test-token")
	for _, test := range []struct {
		name         string
		changeSource bool
		expected     []string
	}{
		{"source changed", true, []string{"abort"}},
		{"commit uncertain", false, []string{"complete", "status"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), "test.bin")
			if err := os.WriteFile(filePath, []byte("abc"), 0o600); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var events []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.URL.Path {
				case "/api/v1/upload/init":
					io.WriteString(w, `{"code":"0","data":{"uploadId":"fixture","mode":"single","partSize":3,"totalParts":1}}`)
				case "/api/v1/upload/parts/sign":
					fmt.Fprintf(w, `{"code":"0","data":{"parts":[{"partNumber":1,"url":"http://%s/put"}]}}`, r.Host)
				case "/put":
					if payload, err := io.ReadAll(r.Body); err != nil || string(payload) != "abc" {
						t.Errorf("upload payload %q: %v", payload, err)
					}
					if test.changeSource {
						if err := os.WriteFile(filePath, []byte("changed"), 0o600); err != nil {
							t.Error(err)
						}
					}
					w.Header().Set("ETag", "abc")
				case "/api/v1/upload/fixture":
					events = append(events, "abort")
					w.WriteHeader(http.StatusNoContent)
				case "/api/v1/upload/complete":
					events = append(events, "complete")
					w.WriteHeader(http.StatusServiceUnavailable)
				case "/api/v1/upload/complete/status":
					events = append(events, "status")
					io.WriteString(w, `{"code":"0","data":{"state":"unknown"}}`)
				default:
					t.Errorf("unexpected request to %s", r.URL.Path)
				}
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			code := NewApp(&stdout, &stderr).Run([]string{"upload", "file", "--base-url", server.URL, "--library-id", "3", "--file", filePath, "--json"})
			mu.Lock()
			defer mu.Unlock()
			if code != 1 || !slices.Equal(events, test.expected) || stdout.Len() != 0 || stderr.Len() == 0 {
				t.Errorf("code=%d events=%v stdout=%q stderr=%q", code, events, stdout.String(), stderr.String())
			}
		})
	}
}
