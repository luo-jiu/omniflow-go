package usecase

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"omniflow-go/internal/repository"
)

type warmupMetadataArgument struct{}

func (warmupMetadataArgument) Match(value driver.Value) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	var meta map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &meta) != nil {
		return false
	}
	var intrinsic struct {
		Media struct {
			DurationSeconds float64 `json:"durationSeconds"`
			Codec           string  `json:"codec"`
			Source          string  `json:"source"`
		} `json:"media"`
	}
	if json.Unmarshal(meta[nodeMetadataKey], &intrinsic) != nil {
		return false
	}
	return string(meta["tagIds"]) == `[1,99]` && string(meta["tag"]) == "" &&
		string(meta["large"]) == `9007199254740993` &&
		string(meta[viewMetaViewerStateKey]) == `{"audio":{"position":42}}` &&
		intrinsic.Media.DurationSeconds == 120.5 && intrinsic.Media.Codec == "flac" &&
		intrinsic.Media.Source == "ffprobe"
}

func TestArchiveDurationWarmupMergesMetadataReadUnderLock(t *testing.T) {
	u, mock := newTagDeltaTest(t)
	// 探测开始后用户改了标签、播放位置；持久化必须合并此时读取到的值，并保留大整数。
	current := `{"tagIds":[1,99],"large":9007199254740993,"__omniflowViewerStateV1":{"audio":{"position":42}},"__omniflowNodeMetadataV1":{"media":{"codec":"flac"}}}`
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "nodes" .*FOR UPDATE`).WithArgs(int64(9), int64(3), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "library_id", "view_meta"}).AddRow(9, 3, current))
	mock.ExpectExec(`UPDATE "nodes" SET`).
		WithArgs(sqlmock.AnyArg(), warmupMetadataArgument{}, int64(9), int64(3)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := u.persistArchiveMediaDuration(context.Background(), 3, 9, 120.5); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveDurationWarmupKeepsConcurrentDurationAndRollsBackFailures(t *testing.T) {
	for _, scenario := range []string{"already-filled", "deleted", "write-failed", "commit-unknown"} {
		t.Run(scenario, func(t *testing.T) {
			u, mock := newTagDeltaTest(t)
			mock.ExpectBegin()
			rows := sqlmock.NewRows([]string{"id", "library_id", "view_meta"})
			switch scenario {
			case "already-filled":
				rows.AddRow(9, 3, `{"__omniflowNodeMetadataV1":{"media":{"durationSeconds":121}}}`)
			case "deleted":
			default:
				rows.AddRow(9, 3, `{}`)
			}
			mock.ExpectQuery(`SELECT .* FROM "nodes" .*FOR UPDATE`).WillReturnRows(rows)
			switch scenario {
			case "already-filled":
				mock.ExpectCommit()
			case "deleted":
				mock.ExpectRollback()
			case "write-failed":
				mock.ExpectExec(`UPDATE "nodes" SET`).WillReturnError(errors.New("write unavailable"))
				mock.ExpectRollback()
			case "commit-unknown":
				mock.ExpectExec(`UPDATE "nodes" SET`).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit().WillReturnError(errors.New("connection lost"))
			}
			err := u.persistArchiveMediaDuration(context.Background(), 3, 9, 120.5)
			if scenario == "already-filled" && err != nil {
				t.Fatal(err)
			}
			if scenario != "already-filled" && err == nil {
				t.Fatal("persistence failure reported success")
			}
			if scenario == "deleted" && !errors.Is(err, repository.ErrNotFound) {
				t.Fatalf("expected missing node, got %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestArchiveDurationWarmupRequiresTransaction(t *testing.T) {
	u, mock := newTagDeltaTest(t)
	u.tx = nil
	if err := u.persistArchiveMediaDuration(context.Background(), 3, 9, 120.5); err == nil {
		t.Fatal("warmup must not write without a transaction")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
