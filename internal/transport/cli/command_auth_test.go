package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
)

func TestLoginSendsPasswordFromOneLineOrFlag(t *testing.T) {
	const credential = "fixture value !$"
	for _, test := range []struct {
		name, input string
		flags       []string
	}{
		{"piped line", credential + "\nignored", []string{"--password-stdin"}},
		{"CRLF", credential + "\r\nignored", []string{"--password-stdin"}},
		{"EOF without newline", credential, []string{"--password-stdin"}},
		{"existing flag", "", []string{"--password", credential}},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/login" {
					t.Error("unexpected login route")
				}
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["username"] != "sample" || body["password"] != credential {
					t.Error("incorrect credentials in request body")
				}
				// 模拟服务端拒绝登录，避免测试覆盖开发者现有的本地会话。
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"code":"LOGIN_FAILED","message":"fixture login rejected"}`)
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			app := NewApp(&stdout, &stderr)
			app.stdin = strings.NewReader(test.input)
			args := append([]string{"auth", "login", "--username", "sample", "--base-url", server.URL}, test.flags...)
			if app.Run(args) == 0 || !strings.Contains(stderr.String(), "fixture login rejected") {
				t.Fatal("expected server login response")
			}
			if strings.Contains(stdout.String()+stderr.String(), credential) {
				t.Error("credential was printed")
			}
		})
	}
}

func TestLoginRejectsInvalidPasswordInput(t *testing.T) {
	for _, test := range []struct {
		name  string
		flags []string
		input io.Reader
		want  string
	}{
		{"missing", nil, nil, "non-empty password"},
		{"empty stdin", []string{"--password-stdin"}, strings.NewReader(""), "non-empty password"},
		{"empty first line", []string{"--password-stdin"}, strings.NewReader("\r\nignored"), "non-empty password"},
		{"read failure", []string{"--password-stdin"}, iotest.ErrReader(io.ErrUnexpectedEOF), "could not read"},
		{"conflict", []string{"--password", "fixture", "--password-stdin"}, nil, "cannot be used together"},
		{"explicit empty conflict", []string{"--password=", "--password-stdin"}, nil, "cannot be used together"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stderr bytes.Buffer
			app := NewApp(io.Discard, &stderr)
			app.stdin = test.input
			if app.Run(append([]string{"auth", "login", "--username", "sample"}, test.flags...)) == 0 ||
				!strings.Contains(stderr.String(), test.want) {
				t.Errorf("expected %q, got %q", test.want, stderr.String())
			}
		})
	}
}
