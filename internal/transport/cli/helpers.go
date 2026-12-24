package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

func (a *App) newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	a.commandFlags = fs
	return fs
}

func (a *App) printJSON(v any) error {
	encoder := json.NewEncoder(a.stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(v)
}

func (a *App) printf(format string, args ...any) {
	fmt.Fprintf(a.stdout, format, args...)
}

func (a *App) printMessage(key messageKey, args messageArgs) {
	fmt.Fprintln(a.stdout, a.locale.text(key, args))
}

func (a *App) runCommand(cmd *command, args []string) int {
	a.commandFlags = nil
	err := cmd.Run(args)
	flags := a.commandFlags
	a.commandFlags = nil
	if err == nil {
		return 0
	}
	if flags != nil {
		if option := flags.Lookup("json"); option != nil && option.Value.String() == "true" {
			fmt.Fprintf(a.stderr, "error: %v\n", err)
			return 1
		}
	}
	return a.failErr(err)
}

func (a *App) failErr(err error) int {
	fmt.Fprintf(a.stderr, "error: %s\n", a.locale.errorText(err))
	return 1
}

func (locale cliLocale) errorText(err error) string {
	switch value := err.(type) {
	case cliMessageError:
		label := locale.text(value.key, value.args)
		if value.cause != nil {
			return label + ": " + locale.errorText(value.cause)
		}
		return label
	case renameBatchWriteError:
		return value.localized(locale)
	case *APIError:
		return locale.apiErrorText(value)
	}

	// 兼容已有 fmt.Errorf("阶段: %w", err) 包装，仅在显示时替换末尾的原因。
	original := err.Error()
	cause := errors.Unwrap(err)
	if cause != nil {
		if prefix, ok := strings.CutSuffix(original, cause.Error()); ok {
			return prefix + locale.errorText(cause)
		}
	}
	return original
}

func (locale cliLocale) apiErrorText(err *APIError) string {
	key := apiErrorMessageKey(err)
	var message string
	switch {
	case key != "":
		message = locale.text(key, nil)
	case strings.TrimSpace(err.Message) != "":
		message = locale.text("error.apiFailedWithDetail", messageArgs{"detail": err.Message})
	default:
		message = locale.text("error.apiFailed", nil)
	}

	reference := fmt.Sprintf("http=%d", err.StatusCode)
	if strings.TrimSpace(err.Code) != "" {
		reference = "code=" + err.Code + " " + reference
	}
	if err.RequestID != "" {
		reference += " request_id=" + err.RequestID
	}
	return message + " (" + reference + ")"
}

func apiErrorMessageKey(err *APIError) messageKey {
	switch {
	case err.StatusCode == http.StatusConflict && err.Code == "A000001":
		// 兼容尚未发送 reason 的服务端。其他冲突保持原始诊断。
		if err.Reason == "NODE_NAME_CONFLICT" || (err.Reason == "" && err.Message == "同一目录下已存在同名节点") {
			return "error.nodeNameConflict"
		}
	case err.StatusCode == http.StatusLocked && err.Code == "LIBRARY_LOCKED":
		return "error.libraryLocked"
	}
	return ""
}

func (a *App) resolveClient(baseURL string, needAuth bool) (Session, *Client, error) {
	if a.authorization != nil {
		if strings.TrimSpace(baseURL) != "" && normalizeBaseURL(baseURL) != a.authorization.session.BaseURL {
			return Session{}, nil, cliMessageError{key: "error.cliSession.identity"}
		}
		baseURL = a.authorization.session.BaseURL
	}
	session, err := ResolveSession(baseURL)
	if err != nil {
		return Session{}, nil, err
	}
	if needAuth {
		if err := ensureSession(session); err != nil {
			return Session{}, nil, err
		}
	}
	if grant := a.authorization; grant != nil {
		if grant.session != session || grant.ctx.Err() != nil {
			return Session{}, nil, cliMessageError{key: "error.cliSession.identity"}
		}
		return session, grant.client(), nil
	}
	return session, NewClient(session.BaseURL, session.Username, session.Token), nil
}

func ensureSession(session Session) error {
	if strings.TrimSpace(session.Username) == "" || strings.TrimSpace(session.Token) == "" {
		return cliMessageError{key: "error.noSession"}
	}
	return nil
}

func parseCommandFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	return ensureNoExtraArgs(fs)
}

func ensureNoExtraArgs(fs *flag.FlagSet) error {
	if fs == nil {
		return nil
	}
	if fs.NArg() == 0 {
		return nil
	}
	return cliMessageError{key: "error.unexpectedArguments", args: messageArgs{"arguments": strings.Join(fs.Args(), " ")}}
}

func parseUint64CSV(raw string) ([]uint64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}

	parts := strings.Split(trimmed, ",")
	result := make([]uint64, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		value, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid tag id %q", part)
		}
		result = append(result, value)
	}
	return result, nil
}

func normalizeNodePath(raw string) (string, []string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, errors.New("`--path` is required")
	}

	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	if !strings.HasPrefix(normalized, "/") {
		normalized = "/" + normalized
	}
	for strings.Contains(normalized, "//") {
		normalized = strings.ReplaceAll(normalized, "//", "/")
	}
	if normalized != "/" {
		normalized = strings.TrimRight(normalized, "/")
		if normalized == "" {
			normalized = "/"
		}
	}

	rawSegments := strings.Split(normalized, "/")
	segments := make([]string, 0, len(rawSegments))
	for i, segment := range rawSegments {
		// First segment is empty because normalized path always starts with "/".
		if i == 0 {
			continue
		}
		segment = strings.TrimSpace(segment)
		if segment == "" || segment == "." {
			continue
		}
		if segment == ".." {
			return "", nil, errors.New("path cannot contain `..`")
		}
		segments = append(segments, segment)
	}

	canonical := "/"
	if len(segments) > 0 {
		canonical = "/" + strings.Join(segments, "/")
	}
	return canonical, segments, nil
}
