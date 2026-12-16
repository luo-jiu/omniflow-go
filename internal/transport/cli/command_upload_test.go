package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestRunUploadFileRequiresLibraryID(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"upload", "file", "--file", "/tmp/some-file"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--library-id` is required") {
		t.Fatalf("expected library-id required error, got: %s", stderr.String())
	}
}

func TestRunUploadFileRequiresFile(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"upload", "file", "--library-id", "1"})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "`--file` is required") {
		t.Fatalf("expected file required error, got: %s", stderr.String())
	}
}

func TestRunUploadFileRejectsMissingFile(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{
		"upload", "file",
		"--library-id", "1",
		"--file", "/tmp/__definitely-does-not-exist__.bin",
	})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "stat upload file") {
		t.Fatalf("expected stat error, got: %s", stderr.String())
	}
}

func TestRunUploadFileRejectsExtraArgs(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)
	app.locale = enUS

	exitCode := app.Run([]string{
		"upload", "file",
		"--library-id", "1",
		"--file", "/tmp/x",
		"unexpected",
	})
	if exitCode != 1 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if !strings.Contains(stderr.String(), "unexpected arguments") {
		t.Fatalf("expected unexpected arguments error, got: %s", stderr.String())
	}
}

func TestUploadHelpListsFlags(t *testing.T) {
	t.Parallel()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := NewApp(stdout, stderr)

	exitCode := app.Run([]string{"help", "upload", "file"})
	if exitCode != 0 {
		t.Fatalf("unexpected exit code: %d", exitCode)
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected no stderr, got: %s", stderr.String())
	}

	out := stdout.String()
	for _, want := range []string{
		"--library-id",
		"--file",
		"--parent-id",
		"--storage-provider",
		"--conflict-policy",
		"--content-type",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %s in upload file help, got: %s", want, out)
		}
	}
}

func TestUploadCompletionOutcomeUncertain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "network error", err: errors.New("connection reset"), want: true},
		{name: "request timeout", err: &APIError{StatusCode: 408}, want: true},
		{name: "rate limited", err: &APIError{StatusCode: 429}, want: true},
		{name: "server error", err: &APIError{StatusCode: 503}, want: true},
		{name: "missing session", err: &APIError{StatusCode: 404}, want: false},
		{name: "conflict", err: &APIError{StatusCode: 409}, want: false},
		{name: "expired", err: &APIError{StatusCode: 410}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := uploadCompletionOutcomeUncertain(tt.err); got != tt.want {
				t.Fatalf("uploadCompletionOutcomeUncertain() = %v, want %v", got, tt.want)
			}
		})
	}
}
