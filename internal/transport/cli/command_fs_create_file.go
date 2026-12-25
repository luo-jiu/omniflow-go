package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	domainnode "omniflow-go/internal/domain/node"
)

type emptyFileRequest struct {
	OperationID     string `json:"clientOperationId"`
	LibraryID       uint64 `json:"libraryId"`
	ParentID        uint64 `json:"parentId"`
	Name            string `json:"name"`
	Ext             string `json:"ext"`
	StorageProvider string `json:"storageProvider"`
}

type emptyFileReceipt struct {
	emptyFileRequest
	State    string           `json:"state"`
	Replayed bool             `json:"replayed"`
	Node     *domainnode.Node `json:"node,omitempty"`
}

type emptyFileMode int

const (
	createEmptyFile emptyFileMode = iota
	previewEmptyFile
	queryEmptyFile
)

var (
	emptyFileIDPattern  = regexp.MustCompile(`^ef1-[0-9]{13}-[0-9a-f]{32}$`)
	emptyFileExtPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$`)
)

// 先独立生成操作号，进程中断后仍可用原号和原参数核对。
func (a *App) runFSCreateID(args []string) error {
	fs := a.newFlagSet("fs create-id")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	id := fmt.Sprintf("ef1-%d-%x", time.Now().UnixMilli(), nonce)
	if *jsonOut {
		return a.printJSON(map[string]string{"clientOperationId": id})
	}
	a.printf("%s\n", id)
	return nil
}

// 与桌面端 splitFileBaseNameAndExt 一致。隐藏文件和非标准后缀保留原名。
func splitEmptyFileName(input string) (string, string) {
	name := strings.TrimSpace(input)
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		if ext := strings.TrimSpace(name[i+1:]); emptyFileExtPattern.MatchString(ext) {
			return name[:i], ext
		}
	}
	return name, ""
}

func (a *App) runFSEmptyFile(args []string, statusOnly bool) error {
	command, mode := "fs create-file", createEmptyFile
	if statusOnly {
		command, mode = "fs create-status", queryEmptyFile
	}
	fs := a.newFlagSet(command)
	var input emptyFileRequest
	var dryRun bool
	fs.Uint64Var(&input.LibraryID, "library-id", 0, "library ID")
	fs.Uint64Var(&input.ParentID, "parent-id", 0, "parent directory ID")
	fs.StringVar(&input.Name, "name", "", "full file name")
	fs.StringVar(&input.StorageProvider, "storage-provider", "", "storage provider alias")
	fs.StringVar(&input.OperationID, "operation-id", "", "ID from fs create-id")
	baseURL := fs.String("base-url", "", "API base URL")
	jsonOut := fs.Bool("json", false, "output JSON")
	if !statusOnly {
		fs.BoolVar(&dryRun, "dry-run", false, "validate without writing")
	}
	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}
	input.Name, input.Ext = splitEmptyFileName(input.Name)
	input.StorageProvider = strings.TrimSpace(input.StorageProvider)
	if input.LibraryID == 0 || input.LibraryID > math.MaxInt64 || input.ParentID == 0 || input.ParentID > math.MaxInt64 ||
		input.Name == "" || input.StorageProvider == "" ||
		!utf8.ValidString(input.Name) || !utf8.ValidString(input.StorageProvider) || !emptyFileIDPattern.MatchString(input.OperationID) {
		return cliMessageError{key: "error.emptyFileInputs"}
	}
	if dryRun {
		mode = previewEmptyFile
	}
	_, client, err := a.resolveClient(*baseURL, true)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	out, err := client.emptyFile(ctx, input, mode)
	if err != nil {
		return err
	}
	if *jsonOut {
		return a.printJSON(out)
	}
	values := messageArgs{"operationID": input.OperationID}
	switch out.State {
	case "validated":
		a.printMessage("output.fs.create.preview", values)
	case "unknown":
		a.printMessage("output.fs.create.unknown", values)
	case "uncommitted":
		a.printMessage("output.fs.create.pending", values)
	case "committed":
		values["id"] = out.Node.ID
		values["replayed"] = out.Replayed
		a.printMessage("output.fs.create.committed", values)
	}
	return nil
}

func (c *Client) emptyFile(ctx context.Context, input emptyFileRequest, mode emptyFileMode) (emptyFileReceipt, error) {
	out, err := c.requestEmptyFile(ctx, input, mode)
	if err == nil {
		return out, nil
	}
	key := messageKey("error.emptyFile")
	if mode == createEmptyFile && emptyFileOutcomeUncertain(err) {
		// 仅查询一次，保留原客户端的身份和授权撤销信号。查询可能先于在途创建请求。
		key = "error.emptyFileUncertain"
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if receipt, checkErr := c.requestEmptyFile(checkCtx, input, queryEmptyFile); checkErr == nil && receipt.State == "committed" {
			return receipt, nil
		}
	}
	return emptyFileReceipt{}, cliMessageError{key: key, args: messageArgs{"operationID": input.OperationID}, cause: err}
}

func emptyFileOutcomeUncertain(err error) bool {
	if api, ok := err.(*APIError); ok {
		switch {
		case api.StatusCode == http.StatusUnauthorized || api.StatusCode == http.StatusLocked || api.Code == "A00200":
			return false
		case api.StatusCode == http.StatusGone || api.Code == successCode:
			// 操作号过期不能排除历史提交，HTTP 状态与成功码矛盾时也要核对。
			return true
		}
	}
	return uploadCompletionOutcomeUncertain(err)
}

func (c *Client) requestEmptyFile(ctx context.Context, input emptyFileRequest, mode emptyFileMode) (emptyFileReceipt, error) {
	ctx, release := c.sessionContext(ctx)
	defer release()
	var zero emptyFileReceipt
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	path := "/api/v1/nodes/empty-file"
	if mode == queryEmptyFile {
		path += "/status"
	}
	preview := mode == previewEmptyFile
	req, err := c.newJSONRequest(ctx, http.MethodPost, path, withDryRunQuery(nil, preview), input, true)
	if err != nil {
		return zero, err
	}
	// 禁止重定向转发身份或重投 POST。保留完整响应，核对预演头、外壳和回执。
	client := *c.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return zero, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	// sessionContext 的 AfterFunc 可能尚未调度，撤权后忽略迟到的成功回执。
	if c.authorization != nil && c.authorization.ctx.Err() != nil {
		return zero, c.authorization.ctx.Err()
	}
	var envelope struct {
		apiEnvelope
		Success json.RawMessage `json:"success"`
	}
	decodeErr := json.Unmarshal(body, &envelope)
	if resp.StatusCode != http.StatusOK || (decodeErr == nil && envelope.Code != "" && envelope.Code != successCode) {
		return zero, envelope.apiError(resp.StatusCode)
	}
	invalid := cliMessageError{key: "error.emptyFileReceipt"}
	header := resp.Header.Get("X-Omniflow-Dry-Run")
	if decodeErr != nil || !utf8.Valid(body) || envelope.Code != successCode ||
		(envelope.Success != nil && string(envelope.Success) != "true") ||
		(preview && header != "true") || (!preview && header != "") {
		return zero, invalid
	}
	data := envelope.Data
	if preview {
		var wrapper apiDryRunEnvelope
		if json.Unmarshal(data, &wrapper) != nil || !wrapper.DryRun {
			return zero, invalid
		}
		data = wrapper.Result
	}
	return input.decodeReceipt(data, mode)
}

// 外层 ext 即使为空也必须回显。node 的空后缀和零字节沿用领域模型的省略约定。
func (input emptyFileRequest) decodeReceipt(data json.RawMessage, mode emptyFileMode) (emptyFileReceipt, error) {
	var wire struct {
		emptyFileRequest
		Ext      *string         `json:"ext"`
		State    string          `json:"state"`
		Replayed *bool           `json:"replayed"`
		Node     json.RawMessage `json:"node"`
		DryRun   json.RawMessage `json:"dryRun"`
	}
	invalid := cliMessageError{key: "error.emptyFileReceipt"}
	var zero emptyFileReceipt
	if json.Unmarshal(data, &wire) != nil || wire.Ext == nil || wire.Replayed == nil || wire.DryRun != nil {
		return zero, invalid
	}
	wire.emptyFileRequest.Ext = *wire.Ext
	if wire.emptyFileRequest != input {
		return zero, invalid
	}
	out := emptyFileReceipt{emptyFileRequest: input, State: wire.State, Replayed: *wire.Replayed}
	switch {
	case mode == previewEmptyFile && out.State == "validated", mode == queryEmptyFile && (out.State == "uncommitted" || out.State == "unknown"):
		if out.Replayed || wire.Node != nil {
			return zero, invalid
		}
	case mode != previewEmptyFile && out.State == "committed":
		var n struct {
			domainnode.Node
			Size      json.RawMessage `json:"fileSize"`
			Extension json.RawMessage `json:"ext"`
			Inferred  json.RawMessage `json:"storageBucketInferred"`
		}
		if (mode == queryEmptyFile && !out.Replayed) || json.Unmarshal(wire.Node, &n) != nil {
			return zero, invalid
		}
		if n.Extension != nil && (string(n.Extension) == "null" || json.Unmarshal(n.Extension, &n.Ext) != nil) {
			return zero, invalid
		}
		if n.ID == 0 || n.ID > math.MaxInt64 || n.ID == input.ParentID || n.Type != domainnode.TypeFile ||
			n.LibraryID != input.LibraryID || n.ParentID != input.ParentID ||
			n.Name != input.Name || n.Ext != input.Ext || n.StorageProvider != input.StorageProvider ||
			strings.TrimSpace(n.StorageKey) == "" || strings.TrimSpace(n.StorageBucket) == "" ||
			(n.Inferred != nil && string(n.Inferred) != "false") ||
			n.MIMEType != "text/plain; charset=utf-8" || (n.Size != nil && string(n.Size) != "0") {
			return zero, invalid
		}
		out.Node = &n.Node
	default:
		return zero, invalid
	}
	return out, nil
}
