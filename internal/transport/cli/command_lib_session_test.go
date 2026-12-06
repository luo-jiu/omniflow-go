package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const sessionTestHeader = "X-OmniFlow-Library-Unlock"

func TestLibrarySessionCommandsAndRevocation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	proof := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	var content, revoked atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(sessionTestHeader) != proof || r.Header.Get("Authorization") != "Bearer fixture-bearer" {
			t.Error("missing fixture authorization")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/libraries/42/tree-revision":
			content.Add(1)
			io.WriteString(w, `{"code":"0","data":{"treeRevision":"1","labelRevision":"2"}}`)
		case "DELETE /api/v1/libraries/42/access-lock/unlock":
			revoked.Add(1)
			io.WriteString(w, `{"code":"0"}`)
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer api.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envUsername, "fixture-user")
	t.Setenv(envToken, "fixture-bearer")
	owner := Session{Username: "fixture-user", Token: "fixture-bearer", BaseURL: api.URL}
	client, broker := net.Pipe()
	defer broker.Close()
	req := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(broker).ReadString('\n')
		req <- line
		_ = json.NewEncoder(broker).Encode(cliSessionReply{OK: true, Token: proof, ExpiresAt: time.Now().Add(time.Minute)})
	}()
	app := NewApp(&stdout, &stderr)
	app.stdin = strings.NewReader("lib tree-revision --library-id 42 --json\n[\"of\",\"lib\",\"tree-revision\",\"--library-id\",\"42\",\"--json\"]\nexit\n")
	if err := app.serveLibrarySession(context.Background(), client, owner, 42); err != nil {
		t.Fatal(err)
	}
	line := <-req
	var request cliSessionRequest
	if json.Unmarshal([]byte(line), &request) != nil || request.Version != 1 || request.LibraryID != 42 || request.BaseURL != api.URL || request.Username != owner.Username || !regexp.MustCompile(`^[0-9]{6}$`).MatchString(request.Code) {
		t.Fatal("incorrect approval payload")
	}
	if strings.Contains(line, owner.Token) || strings.Contains(stdout.String()+stderr.String(), proof) || !strings.Contains(stderr.String(), request.Code) {
		t.Fatal("incorrect confirmation disclosure")
	}
	if content.Load() != 2 || revoked.Load() != 1 {
		t.Fatalf("content %d, revoked %d", content.Load(), revoked.Load())
	}
	_, ordinary, err := app.resolveClient(api.URL, true)
	if err != nil || ordinary.authorization != nil {
		t.Fatal("parent inherited nested session")
	}
}

func TestLibrarySessionRejectsDeniedInvalidOrExpired(t *testing.T) {
	valid := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	for _, response := range []cliSessionReply{
		{Error: "denied"}, {OK: true, Token: "invalid", ExpiresAt: time.Now().Add(time.Minute)},
		{OK: true, Token: valid, ExpiresAt: time.Now().Add(-time.Minute)},
		{OK: true, Token: valid, ExpiresAt: time.Now().Add(time.Hour)},
	} {
		client, broker := net.Pipe()
		go func() {
			defer broker.Close()
			_, _ = bufio.NewReader(broker).ReadString('\n')
			_ = json.NewEncoder(broker).Encode(response)
		}()
		app := NewApp(io.Discard, io.Discard)
		app.stdin = strings.NewReader("health\n")
		if err := app.serveLibrarySession(context.Background(), client, Session{BaseURL: "http://example.invalid"}, 42); err == nil {
			t.Fatal("accepted rejected authorization")
		}
		client.Close()
	}
}

func TestLibrarySessionDisconnectCancelsInFlightRequest(t *testing.T) {
	received := make(chan struct{})
	aborted := make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			io.WriteString(w, `{"code":"0"}`)
			return
		}
		close(received)
		<-r.Context().Done()
		close(aborted)
	}))
	defer api.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envUsername, "u")
	t.Setenv(envToken, "token")
	client, broker := net.Pipe()
	defer broker.Close()
	go func() {
		_, _ = bufio.NewReader(broker).ReadString('\n')
		_ = json.NewEncoder(broker).Encode(cliSessionReply{OK: true, Token: strings.Repeat("A", 43), ExpiresAt: time.Now().Add(time.Minute)})
		<-received
		broker.Close()
	}()
	app := NewApp(io.Discard, io.Discard)
	input, writer := io.Pipe()
	defer writer.Close()
	app.stdin = input
	go func() { _, _ = io.WriteString(writer, "lib get --library-id 42\n") }()
	done := make(chan error, 1)
	go func() {
		done <- app.serveLibrarySession(context.Background(), client, Session{BaseURL: api.URL, Username: "u", Token: "token"}, 42)
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("disconnect reported success")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("session did not terminate")
	}
	select {
	case <-aborted:
	case <-time.After(time.Second):
		t.Fatal("in-flight request still active")
	}
}

func TestLibrarySessionPinsIdentityAndStripsObjectCredentials(t *testing.T) {
	var direct, redirected atomic.Int32
	object := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(sessionTestHeader) != "" || r.Header.Get("Authorization") != "" || r.Header.Get("username") != "" {
			t.Error("credentials on object endpoint")
		}
		if r.URL.Path == "/object" {
			direct.Add(1)
		} else {
			redirected.Add(1)
		}
		io.WriteString(w, "fixture")
	}))
	defer object.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(sessionTestHeader) == "" {
			t.Error("missing grant on API request")
		}
		if r.URL.Path == "/api/v1/directory/link" {
			io.WriteString(w, `{"code":"0","data":`+strconv.Quote(object.URL+"/object")+`}`)
			return
		}
		http.Redirect(w, r, object.URL+"/redirect", http.StatusTemporaryRedirect)
	}))
	defer api.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envUsername, "u")
	t.Setenv(envToken, "token")
	app := NewApp(io.Discard, io.Discard)
	app.authorization = &cliAuthorization{session: Session{BaseURL: api.URL, Username: "u", Token: "token"}, ctx: context.Background(), token: "fixture-grant"}
	_, client, err := app.resolveClient("", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.readTextFile(context.Background(), 42, 7); err != nil {
		t.Fatal(err)
	}
	if _, err = client.GetLibrary(context.Background(), 42); err == nil {
		t.Fatal("accepted redirected API request")
	}
	if _, _, err = app.resolveClient(object.URL, true); err == nil {
		t.Fatal("accepted a different API")
	}
	t.Setenv(envToken, "rotated")
	if _, _, err = app.resolveClient("", true); err == nil {
		t.Fatal("accepted new login with previous approval")
	}
	if direct.Load() != 1 || redirected.Load() != 0 {
		t.Fatal("incorrect request destinations")
	}
}
