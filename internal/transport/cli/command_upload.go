package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

func (a *App) runUploadFile(args []string) error {
	fs := a.newFlagSet("upload file")

	var (
		baseURL         string
		libraryID       uint64
		parentID        uint64
		filePath        string
		stdin           bool
		name            string
		storageProvider string
		conflictPolicy  string
		contentType     string
		jsonOut         bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.Uint64Var(&libraryID, "library-id", 0, "library id (required)")
	fs.Uint64Var(&parentID, "parent-id", 0, "parent node id (optional, default root)")
	fs.StringVar(&filePath, "file", "", "local file path to upload")
	fs.BoolVar(&stdin, "stdin", false, "stream from standard input")
	fs.StringVar(&name, "name", "", "file name for standard input")
	fs.StringVar(&storageProvider, "storage-provider", "", "storage provider id (optional)")
	fs.StringVar(&conflictPolicy, "conflict-policy", "", "name conflict strategy: error / auto_rename / replace")
	fs.StringVar(&contentType, "content-type", "", "override content type (optional)")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}
	if libraryID == 0 {
		return errors.New("`--library-id` is required")
	}

	filePath = strings.TrimSpace(filePath)
	name = strings.TrimSpace(name)
	storageProvider = strings.TrimSpace(storageProvider)
	contentType = strings.TrimSpace(contentType)
	var stat os.FileInfo
	var file *os.File
	var size int64
	if stdin {
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || parentID == 0 || storageProvider == "" || filePath != "" {
			return cliMessageError{key: "error.uploadStreamFlags"}
		}
	} else {
		if name != "" {
			return cliMessageError{key: "error.uploadStreamFlags"}
		}
		var err error
		file, stat, err = openUploadSource(filePath)
		if err != nil {
			return err
		}
		defer file.Close()
		name, size = filepath.Base(filePath), stat.Size()
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	// 信号只取消在途工作，等待分片收尾。进入 complete 后，提交结果不明时不能并发 abort。
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	initRes, err := client.UploadInit(ctx, UploadInitRequest{
		LibraryID:       libraryID,
		ParentID:        parentID,
		FileName:        name,
		FileSize:        size,
		Streaming:       stdin,
		StrictParent:    stdin,
		ContentType:     contentType,
		StorageProvider: storageProvider,
	})
	if err != nil {
		return cliMessageError{key: "error.uploadInit", cause: err}
	}

	uploadID := initRes.UploadID
	if strings.TrimSpace(uploadID) == "" {
		return cliMessageError{key: "error.uploadInvalidPlan"}
	}

	doAbort := func() {
		abortCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if abortErr := client.UploadAbort(abortCtx, uploadID); abortErr != nil {
			fmt.Fprintf(a.stderr, "warning: abort upload session failed: %v\n", abortErr)
		}
	}

	// 进度反馈：JSON 模式下静默（stdout 留给结构化结果）；否则每完成一个 part 在 stderr 用 \r 原地刷新。
	var progress *uploadProgressPrinter
	if !jsonOut {
		progress = newUploadProgressPrinter(a.stderr, size, a.locale)
	}

	source := uploadFileSource{
		file: file, size: size, contentType: contentType,
		plan: initRes, client: client,
	}
	var parts []UploadCompletedPart
	var streamSize int64
	if stdin {
		parts, streamSize, err = source.uploadStream(ctx, a.stdin, progress)
		initRes.TotalParts = len(parts)
	} else {
		parts, err = source.uploadAllParts(ctx, progress)
		if err == nil {
			err = verifyUploadSource(file, stat)
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if progress != nil {
		progress.finish(err == nil)
	}
	if err != nil {
		doAbort()
		return err
	}

	completeReq := UploadCompleteRequest{
		UploadID:          uploadID,
		FileSize:          streamSize,
		ClientOperationID: uuid.NewString(),
		ConflictPolicy:    strings.TrimSpace(conflictPolicy),
		Parts:             parts,
	}
	node, err := client.UploadComplete(ctx, completeReq)
	if err == nil && node.ID == 0 {
		err = errors.New("missing upload receipt")
	}
	if err != nil && uploadCompletionOutcomeUncertain(err) {
		reconcileCtx, reconcileCancel := context.WithTimeout(context.Background(), 10*time.Second)
		status, statusErr := client.UploadCompletionStatus(reconcileCtx, completeReq.ClientOperationID)
		reconcileCancel()
		if statusErr == nil && status.State == "committed" && status.Node != nil && status.Node.ID > 0 {
			node = *status.Node
			err = nil
		} else {
			return cliMessageError{
				key:   "error.uploadCompleteUncertain",
				args:  messageArgs{"operationID": completeReq.ClientOperationID},
				cause: err,
			}
		}
	}
	if err != nil {
		doAbort()
		return cliMessageError{key: "error.uploadComplete", cause: err}
	}

	if jsonOut {
		return a.printJSON(node)
	}
	a.printMessage("output.upload.succeeded", messageArgs{
		"id":        node.ID,
		"name":      node.Name,
		"libraryID": node.LibraryID,
		"parentID":  node.ParentID,
		"size":      node.FileSize,
		"mode":      initRes.Mode,
		"parts":     initRes.TotalParts,
	})
	return nil
}

func uploadCompletionOutcomeUncertain(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return true
	}
	switch apiErr.StatusCode {
	case 408, 429:
		return true
	default:
		return apiErr.StatusCode < 400 || apiErr.StatusCode >= 500
	}
}
