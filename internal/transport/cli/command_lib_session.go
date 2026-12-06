package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const cliSessionLifetime = 30 * time.Minute

type cliAuthorization struct {
	session Session
	token   string
	ctx     context.Context
}

func (grant *cliAuthorization) client() *Client {
	client := NewClient(grant.session.BaseURL, grant.session.Username, grant.session.Token)
	client.authorization = grant
	client.httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client
}

// 将前台会话的撤销信号合入请求，包括已开始的对象直传或下载。
func (c *Client) sessionContext(ctx context.Context) (context.Context, func()) {
	if c.authorization == nil {
		return ctx, func() {}
	}
	merged, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.authorization.ctx, cancel)
	if c.authorization.ctx.Err() != nil {
		cancel()
	}
	return merged, func() { stop(); cancel() }
}

type cliSessionRequest struct {
	Version   int    `json:"version"`
	LibraryID uint64 `json:"libraryId"`
	Username  string `json:"username"`
	BaseURL   string `json:"baseUrl"`
	Code      string `json:"code"`
}

type cliSessionReply struct {
	OK        bool      `json:"ok"`
	Error     string    `json:"error"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (a *App) runLibrarySession(args []string) error {
	fs := a.newFlagSet("lib session")
	baseURL := fs.String("base-url", "", "API base URL")
	id := fs.Uint64("library-id", 0, "library ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if *id == 0 || *id > 1<<53-1 {
		return cliMessageError{key: "error.cliSession.libraryID"}
	}
	session, _, err := a.resolveClient(*baseURL, true)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	conn, err := dialCLIAuthorization(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return a.serveLibrarySession(ctx, conn, session, *id)
}

func (a *App) serveLibrarySession(ctx context.Context, conn net.Conn, session Session, libraryID uint64) error {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	reader := bufio.NewReaderSize(conn, 4096)
	reply, err := a.requestCLIAuthorization(conn, reader, session, libraryID)
	if err != nil {
		return err
	}
	active, cancel := context.WithDeadline(ctx, reply.ExpiresAt)
	defer cancel()
	grant := &cliAuthorization{session: session, token: reply.Token, ctx: active}
	defer func() {
		_ = conn.Close()
		// 桌面端也监听连接；桌面进程若已退出，CLI 仍可独立撤销本次授权。
		cleanup, done := context.WithTimeout(context.Background(), 2*time.Second)
		defer done()
		revoking := cliAuthorization{session: session, token: reply.Token, ctx: cleanup}
		path := fmt.Sprintf("/api/v1/libraries/%d/access-lock/unlock", libraryID)
		_ = revoking.client().doJSON(cleanup, http.MethodDelete, path, nil, nil, true, nil)
	}()
	go func() {
		// 协议交付一次授权。后续断开或非预期数据均结束会话。
		_, _ = reader.ReadByte()
		cancel()
	}()
	if source, ok := a.stdin.(io.ReadCloser); ok {
		interrupt := context.AfterFunc(active, func() { _ = source.Close() })
		defer interrupt()
	}

	commands := NewApp(a.stdout, a.stderr)
	commands.locale = a.locale
	commands.stdin = strings.NewReader("")
	commands.authorization = grant
	fmt.Fprintln(a.stderr, a.locale.text("output.cliSession.ready", messageArgs{
		"libraryID": libraryID, "time": reply.ExpiresAt.Local().Format("15:04:05"),
	}))
	lines := make(chan string)
	scanned := make(chan error, 1)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(a.stdin)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			select {
			case lines <- line:
				if line == "exit" {
					return
				}
			case <-active.Done():
				return
			}
		}
		scanned <- scanner.Err()
	}()

	failed := false
read:
	for {
		select {
		case <-active.Done():
			return cliMessageError{key: "error.cliSession.ended"}
		case line, ok := <-lines:
			if active.Err() != nil {
				return cliMessageError{key: "error.cliSession.ended"}
			}
			if !ok {
				if err := <-scanned; err != nil {
					return err
				}
				break read
			}
			if line == "exit" {
				break read
			}
			if line == "" {
				continue
			}
			args, err := parseSessionCommand(line)
			if err != nil {
				a.failErr(err)
				failed = true
				continue
			}
			if commands.Run(args) != 0 {
				failed = true
			}
		}
	}
	if failed {
		return cliMessageError{key: "error.cliSession.commands"}
	}
	return nil
}

func (a *App) requestCLIAuthorization(conn net.Conn, reader *bufio.Reader, session Session, id uint64) (cliSessionReply, error) {
	var reply cliSessionReply
	number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return reply, err
	}
	code := fmt.Sprintf("%06d", number.Int64())
	fmt.Fprintln(a.stderr, a.locale.text("output.cliSession.confirm", messageArgs{"code": code, "libraryID": id}))
	if err := conn.SetDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		return reply, err
	}
	req := cliSessionRequest{Version: 1, LibraryID: id, Username: session.Username, BaseURL: session.BaseURL, Code: code}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return reply, cliMessageError{key: "error.cliSession.unavailable"}
	}
	line, err := reader.ReadSlice('\n')
	if err != nil || json.Unmarshal(line, &reply) != nil {
		return reply, cliMessageError{key: "error.cliSession.unavailable"}
	}
	if !reply.OK {
		keys := map[string]messageKey{
			"busy": "error.cliSession.busy", "identity-mismatch": "error.cliSession.identity",
			"denied": "error.cliSession.denied", "cancelled": "error.cliSession.denied",
			"expired": "error.cliSession.ended",
		}
		if key := keys[reply.Error]; key != "" {
			return reply, cliMessageError{key: key}
		}
		return reply, cliMessageError{key: "error.cliSession.unavailable"}
	}
	token, err := base64.RawURLEncoding.Strict().DecodeString(reply.Token)
	now := time.Now()
	if err != nil || len(reply.Token) != 43 || len(token) != 32 || !reply.ExpiresAt.After(now) || reply.ExpiresAt.After(now.Add(cliSessionLifetime+5*time.Second)) {
		return reply, cliMessageError{key: "error.cliSession.unavailable"}
	}
	return reply, conn.SetDeadline(time.Time{})
}

// 简单命令按空白分词，复杂参数使用 JSON 数组。两种形式都不经过 shell。
func parseSessionCommand(line string) ([]string, error) {
	var args []string
	if strings.HasPrefix(line, "[") {
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			return nil, cliMessageError{key: "error.cliSession.arguments"}
		}
	} else {
		args = strings.Fields(line)
	}
	if len(args) > 0 && args[0] == "of" {
		args = args[1:]
	}
	if len(args) == 0 {
		return nil, cliMessageError{key: "error.cliSession.arguments"}
	}
	if len(args) >= 2 && (args[0] == "lib" && args[1] == "session" || args[0] == "auth" && (args[1] == "login" || args[1] == "logout")) {
		return nil, cliMessageError{key: "error.cliSession.nested"}
	}
	return args, nil
}
