package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
)

func TestUploadStreamCLI(t *testing.T) {
	t.Setenv(envUsername, "tester")
	t.Setenv(envToken, "fixture-token")
	for _, tc := range []struct {
		name  string
		input io.Reader
		want  []string
		abort bool
	}{
		{"short-tail", strings.NewReader("abcde"), []string{"abc", "de"}, false},
		{"exact-multiple", iotest.OneByteReader(strings.NewReader("abcdef")), []string{"abc", "def"}, false},
		{"small", strings.NewReader("z"), []string{"z"}, false},
		{"empty", strings.NewReader(""), nil, true},
		{"source-error", io.MultiReader(strings.NewReader("abcd"), iotest.ErrReader(io.ErrUnexpectedEOF)), []string{"abc"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var got []string
			var complete UploadCompleteRequest
			var aborted bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.URL.Path {
				case "/api/v1/upload/init":
					var req UploadInitRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.FileName != "file.bin" || req.StorageProvider != "test" || req.ParentID != 10 || !req.StrictParent || !req.Streaming || req.FileSize != 0 {
						t.Errorf("init=%+v err=%v", req, err)
					}
					io.WriteString(w, `{"code":"0","data":{"uploadId":"fixture","streaming":true,"mode":"multipart","partSize":3,"totalParts":0}}`)
				case "/api/v1/upload/parts/sign":
					var req UploadSignPartsRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !slices.Equal(req.PartNumbers, []int{len(got) + 1}) {
						t.Errorf("sign=%+v err=%v", req, err)
					}
					fmt.Fprintf(w, `{"code":"0","data":{"parts":[{"partNumber":%d,"url":"http://%s/part"}]}}`, len(got)+1, r.Host)
				case "/part":
					b, err := io.ReadAll(r.Body)
					if err != nil || int64(len(b)) != r.ContentLength || r.Method != "PUT" {
						t.Errorf("part=%d err=%v", len(b), err)
					}
					got = append(got, string(b))
					w.Header().Set("ETag", fmt.Sprintf("tag%d", len(got)))
				case "/api/v1/upload/complete":
					if err := json.NewDecoder(r.Body).Decode(&complete); err != nil {
						t.Error(err)
					}
					fmt.Fprintf(w, `{"code":"0","data":{"id":20,"libraryId":3,"parentId":10,"fileSize":%d}}`, complete.FileSize)
				case "/api/v1/upload/fixture":
					if r.Method != http.MethodDelete {
						t.Errorf("unexpected %s", r.Method)
					}
					aborted = true
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected %s", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			var out, diag bytes.Buffer
			app := NewApp(&out, &diag)
			app.stdin = tc.input
			code := app.Run([]string{"upload", "file", "--library-id", "3", "--parent-id", "10", "--storage-provider", "test", "--stdin", "--name", "file.bin", "--base-url", server.URL, "--json"})
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(got, tc.want) || aborted != tc.abort || (code != 0) != tc.abort {
				t.Fatalf("parts=%q aborted=%v code=%d diag=%s", got, aborted, code, &diag)
			}
			if tc.abort {
				if complete.UploadID != "" {
					t.Fatal("submitted incomplete stream")
				}
				return
			}
			wantSize := int64(len(strings.Join(tc.want, "")))
			var node Node
			if complete.ClientOperationID == "" || complete.FileSize != wantSize || len(complete.Parts) != len(got) || json.Unmarshal(out.Bytes(), &node) != nil || node.FileSize != wantSize {
				t.Fatalf("completion=%+v node=%+v", complete, node)
			}
			for i, part := range complete.Parts {
				if part.PartNumber != i+1 || part.ETag != fmt.Sprintf("tag%d", i+1) {
					t.Fatal(part)
				}
			}
		})
	}
}

func TestUploadStreamRejectsIncompatiblePlansBeforeReading(t *testing.T) {
	for _, p := range []UploadInitResult{
		{Mode: "multipart", PartSize: 4},
		{Streaming: true, Mode: "single", PartSize: 4},
		{Streaming: true, Mode: "multipart", PartSize: 4, TotalParts: 1},
		{Streaming: true, Mode: "multipart", PartSize: maxCLIStreamPartBytes + 1},
	} {
		_, _, err := (uploadFileSource{plan: p}).uploadStream(t.Context(), nil, nil)
		if err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
}

func TestUploadStreamRejectsInvalidFlagsWithoutSideEffects(t *testing.T) {
	for _, flags := range [][]string{
		{"--name", "abc"},
		{"--stdin", "--name", "a/b"},
		{"--stdin", "--file", "foo", "--name", "bar"},
		{"--stdin", "--name", "foo", "--parent-id", "0"},
		{"--stdin", "--name", "foo", "--storage-provider", ""},
	} {
		app := NewApp(io.Discard, io.Discard)
		args := append([]string{"--library-id", "3", "--parent-id", "10", "--storage-provider", "test"}, flags...)
		var msg cliMessageError
		if err := app.runUploadFile(args); !errors.As(err, &msg) || msg.key != "error.uploadStreamFlags" {
			t.Fatalf("%q: %v", flags, err)
		}
	}
}
