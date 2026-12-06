package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestRecoveryWritesOneFileUsingForegroundSession(t *testing.T) {
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	testData := bytes.Repeat([]byte("12345678"), maxRecoveryFileSize/8)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Query().Get("provider") != "fixture-local" ||
			r.Header.Get("Authorization") != "Bearer fixture-token" || r.Header.Get(sessionTestHeader) != "fixture-proof" {
			t.Error("missing library session or provider scope")
		}
		w.Header().Set("X-OmniFlow-Storage-Object-Id", "76")
		w.Header().Set("Content-Disposition", "attachment; filename=untrusted.html")
		switch r.URL.Path {
		case "/api/v1/libraries/42/storage-orphans/image":
			w.Header().Set("Content-Type", "image/png")
			w.Write(img.Bytes())
		case "/api/v1/libraries/42/storage-orphans/file":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(testData)
		default:
			t.Error("unexpected path", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envUsername, "fixture-user")
	t.Setenv(envToken, "fixture-token")
	t.Setenv(envBaseURL, api.URL)
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	a := NewApp(&stdout, &stderr)
	a.authorization = &cliAuthorization{
		session: Session{Username: "fixture-user", Token: "fixture-token", BaseURL: api.URL},
		token:   "fixture-proof", ctx: context.Background(),
	}
	for _, tc := range []struct {
		kind, ext string
		data      []byte
	}{
		{"image", "png", img.Bytes()}, {"file", "bin", testData},
	} {
		args := []string{"storage", "recover-" + tc.kind, "--library-id", "42", "--provider", "fixture-local", "--output-dir", dir, "--json"}
		path := filepath.Join(dir, "recovered-76."+tc.ext)
		if code := a.Run(append(args, "--dry-run")); code != 0 {
			t.Fatalf("dry-run code %d: %s", code, stderr.String())
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dry-run created file: %v", err)
		}
		stdout.Reset()
		if code := a.Run(args); code != 0 {
			t.Fatalf("recover code %d: %s", code, stderr.String())
		}
		var record struct {
			Path            string
			StorageObjectID int64
			Size            int
			DryRun          bool
		}
		if err := json.Unmarshal(stdout.Bytes(), &record); err != nil || record.Path != path || record.Size != len(tc.data) || record.StorageObjectID != 76 || record.DryRun {
			t.Fatalf("unexpected stdout %s", stdout.String())
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, tc.data) {
			t.Fatal("incorrect file")
		}
		info, err := os.Stat(path)
		if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
			t.Fatal("unexpected file mode", err)
		}
		if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
		if code := a.Run(args); code == 0 {
			t.Fatal("overwrote existing file")
		}
		got, err = os.ReadFile(path)
		if err != nil || string(got) != "existing" {
			t.Fatal("touched existing file")
		}
		stdout.Reset()
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("unexpected files", entries, err)
	}
}

func TestRecoveryRejectsUntrustedOrIncompleteResponse(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed redirect carrying credentials") }))
	defer target.Close()
	for _, tc := range []struct {
		name, kind string
		write      func(http.ResponseWriter)
	}{
		{"locked", "file", func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusLocked)
			io.WriteString(w, `{"code":"LOCKED","message":"locked"}`)
		}},
		{"redirect", "file", func(w http.ResponseWriter) { w.Header().Set("Location", target.URL); w.WriteHeader(http.StatusFound) }},
		{"invalid id", "file", func(w http.ResponseWriter) {
			w.Header().Set("X-OmniFlow-Storage-Object-Id", "../../test")
			io.WriteString(w, "sample")
		}},
		{"unsafe MIME", "file", func(w http.ResponseWriter) { w.Header().Set("Content-Type", "text/html"); io.WriteString(w, "sample") }},
		{"malformed image", "image", func(w http.ResponseWriter) { w.Header().Set("Content-Type", "image/png"); io.WriteString(w, "<svg/>") }},
		{"length cap", "file", func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", strconv.Itoa(maxRecoveryFileSize+1))
			io.WriteString(w, "x")
		}},
		{"stream cap", "file", func(w http.ResponseWriter) {
			w.(http.Flusher).Flush()
			io.CopyN(w, strings.NewReader(strings.Repeat("x", maxRecoveryFileSize+1)), maxRecoveryFileSize+1)
		}},
		{"truncated", "file", func(w http.ResponseWriter) { w.Header().Set("Content-Length", "10"); io.WriteString(w, "x") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("X-OmniFlow-Storage-Object-Id", "76")
				tc.write(w)
			}))
			defer api.Close()
			client := NewClient(api.URL, "fixture", "fixture")
			_, _, _, err := client.readRecoveryFile(context.Background(), 42, "", tc.kind)
			if err == nil {
				t.Fatal("invalid response accepted")
			}
			if tc.name == "locked" {
				var apiErr *APIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != 423 || apiErr.Code != "LOCKED" {
					t.Fatalf("lost backend error: %v", err)
				}
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	if err := saveRecoveryFile(ctx, filepath.Join(dir, "stopped.bin"), []byte{1}, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatal("partial output survived cancellation")
	}
}
