package usecase

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"omniflow-go/internal/repository"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestNormalizeArchiveCardBuiltInType(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "comic", input: "comic", want: "COMIC"},
		{name: "asmr", input: " ASMR ", want: "ASMR"},
		{name: "video", input: "video", want: "VIDEO"},
		{name: "audio", input: "audio", want: "AUDIO"},
		{name: "unsupported", input: "def", want: ""},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := normalizeArchiveCardBuiltInType(tc.input)
			if got != tc.want {
				t.Fatalf("normalizeArchiveCardBuiltInType(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestNormalizeArchiveCardKind(t *testing.T) {
	t.Parallel()

	if got := normalizeArchiveCardKind(" collection "); got != "collection" {
		t.Fatalf("normalizeArchiveCardKind(collection) = %q, want collection", got)
	}
	if got := normalizeArchiveCardKind(""); got != "media" {
		t.Fatalf("normalizeArchiveCardKind(empty) = %q, want media", got)
	}
	if got := normalizeArchiveCardKind("unknown"); got != "media" {
		t.Fatalf("normalizeArchiveCardKind(unknown) = %q, want media", got)
	}
}

func TestShouldWarmupArchiveMediaDuration(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		builtInType    string
		mediaNodeID    uint64
		durationSecond float64
		want           bool
	}{
		{name: "missing video duration", builtInType: "VIDEO", mediaNodeID: 1, want: true},
		{name: "missing audio duration", builtInType: "AUDIO", mediaNodeID: 2, want: true},
		{name: "known audio duration", builtInType: "AUDIO", mediaNodeID: 2, durationSecond: 95.25, want: false},
		{name: "unsupported media type", builtInType: "COMIC", mediaNodeID: 3, want: false},
		{name: "missing media node", builtInType: "AUDIO", want: false},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := shouldWarmupArchiveMediaDuration(tc.builtInType, tc.mediaNodeID, tc.durationSecond); got != tc.want {
				t.Fatalf("shouldWarmupArchiveMediaDuration(%q, %d, %v) = %t, want %t", tc.builtInType, tc.mediaNodeID, tc.durationSecond, got, tc.want)
			}
		})
	}
}

func TestApplyArchiveCardMediaMetadata(t *testing.T) {
	t.Parallel()

	const savedAt = "2026-11-29T00:00:00.123Z"
	const saved = `{"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":12,"duration":95.25,"updatedAt":"` + savedAt + `"}}}`
	const legacy = `{"__omniflowViewerStateV1":null,"__omniflow_viewer_state_v1":{
		"videoPlayer":null,"video_player":{"currentTime":"2","duration":"95.25"}}}`
	const intrinsic = `{"__omniflowNodeMetadataV1":{"media":{"durationSeconds":48.5}},
		"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":10.5,"duration":95.25,"updatedAt":"invalid"}}}`
	const invalid = `{"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":12,"duration":"NaN"}}}`
	const infinite = `{"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":12,"duration":"+Inf"}}}`
	const negative = `{"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":12,"duration":-95.25}}}`
	const tooEarly = `{"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":1.99,"duration":95.25}}}`
	const nearEnd = `{"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":90.25,"duration":95.25,"updatedAt":"` + savedAt + `"}}}`
	const nearEndRatio = `{"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":980,"duration":1000}}}`
	const invalidPosition = `{"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":"Infinity","duration":95.25}}}`
	cases := []struct {
		name          string
		builtInType   string
		cardKind      string
		mediaNodeID   uint64
		mediaMeta     string
		wantDuration  float64
		wantPosition  float64
		wantUpdatedAt string
		wantWarmup    bool
	}{
		{name: "saved video duration", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: saved, wantDuration: 95.25, wantPosition: 12, wantUpdatedAt: savedAt, wantWarmup: true},
		{name: "legacy viewer keys", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: legacy, wantDuration: 95.25, wantPosition: 2, wantWarmup: true},
		{name: "intrinsic duration wins", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: intrinsic, wantDuration: 48.5, wantPosition: 10.5},
		{name: "invalid duration", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: invalid, wantWarmup: true},
		{name: "infinite duration", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: infinite, wantWarmup: true},
		{name: "negative duration", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: negative, wantWarmup: true},
		{name: "too early to resume", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: tooEarly, wantDuration: 95.25, wantWarmup: true},
		{name: "five seconds before end is skipped but carries revision", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: nearEnd, wantDuration: 95.25, wantUpdatedAt: savedAt, wantWarmup: true},
		{name: "98 percent boundary is skipped", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: nearEndRatio, wantDuration: 1000, wantWarmup: true},
		{name: "infinite position", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: invalidPosition, wantDuration: 95.25, wantWarmup: true},
		{name: "video collection", builtInType: "VIDEO", cardKind: "collection", mediaNodeID: 9,
			mediaMeta: saved},
		{name: "audio ignores video playback state", builtInType: "AUDIO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: saved, wantWarmup: true},
		{name: "duration must come from a media node", builtInType: "VIDEO", cardKind: "media",
			mediaMeta: saved},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			item := ArchiveCardItem{CardKind: tc.cardKind, MediaNodeID: tc.mediaNodeID}
			warmup := item.applyMediaMetadata(tc.builtInType, tc.mediaMeta)
			if item.DurationSeconds != tc.wantDuration || item.ResumePositionSeconds != tc.wantPosition ||
				item.PlaybackProgressUpdatedAt != tc.wantUpdatedAt || warmup != tc.wantWarmup {
				t.Fatalf("card duration / position / update / warmup = (%v, %v, %q, %t), want (%v, %v, %q, %t)",
					item.DurationSeconds, item.ResumePositionSeconds, item.PlaybackProgressUpdatedAt, warmup,
					tc.wantDuration, tc.wantPosition, tc.wantUpdatedAt, tc.wantWarmup)
			}
		})
	}
}

func TestListArchiveCardsProjectsSelectedMediaProgress(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	gormDB, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{
		DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		mock.ExpectQuery(`SELECT .* FROM "nodes"`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "library_id", "node_type", "name"}).AddRow(9, 3, 0, "归档"))
	}
	mock.ExpectQuery(`with unit_candidates as .* select count\(\*\) from unit_candidates`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	const folderMeta = `{"coverNodeId":42,"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":25,"duration":120}}}`
	const mediaMeta = `{"__omniflowNodeMetadataV1":{"media":{"durationSeconds":120}},
		"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":12.5,"duration":120,"updatedAt":"2026-11-29T00:00:00.000Z"}}}`
	const finishedMeta = `{"__omniflowNodeMetadataV1":{"media":{"durationSeconds":95.25}},
		"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":0,"duration":95.25,"updatedAt":"2026-11-29T00:01:00.000Z"}}}`
	mock.ExpectQuery(`with unit_candidates as .*paged_units as .*as media_view_meta`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "card_kind", "view_meta", "media_view_meta", "media_node_id"}).
			AddRow(11, "视频文件夹", "media", folderMeta, mediaMeta, 31).
			AddRow(12, "已看完的视频.mp4", "media", folderMeta, finishedMeta, 12).
			AddRow(13, "合集", "collection", folderMeta, "", 0))
	u := NewNodeUseCase(repository.NewNodeRepository(gormDB), nil, nil, nil, nil)
	result, err := u.ListArchiveCards(context.Background(), ListArchiveCardsQuery{
		NodeID: 9, LibraryID: 3, BuiltInType: "VIDEO",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	bytes, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Items []struct {
			Position  *float64 `json:"resumePositionSeconds"`
			UpdatedAt string   `json:"playbackProgressUpdatedAt"`
		} `json:"items"`
	}
	if err := json.Unmarshal(bytes, &decoded); err != nil {
		t.Fatal(err)
	}
	items := decoded.Items
	if len(items) != 3 ||
		items[0].Position == nil || *items[0].Position != 12.5 || items[0].UpdatedAt != "2026-11-29T00:00:00.000Z" ||
		items[1].Position != nil || items[1].UpdatedAt != "2026-11-29T00:01:00.000Z" ||
		items[2].Position != nil || items[2].UpdatedAt != "" {
		t.Fatalf("unexpected archive progress response: %s", bytes)
	}
}

func TestResolveArchiveCoverNodeIDFromMetaSupportsVideoTopLevelCover(t *testing.T) {
	t.Parallel()

	got := resolveArchiveCoverNodeIDFromMeta(`{"coverNodeId":321}`, "VIDEO")
	if got != 321 {
		t.Fatalf("resolveArchiveCoverNodeIDFromMeta() = %d, want 321", got)
	}
}

func TestApplyArchiveCoverNodeIDToMetaSupportsVideoTopLevelCover(t *testing.T) {
	t.Parallel()

	got, changed := applyArchiveCoverNodeIDToMeta(`{"tag":"movie"}`, "VIDEO", 456)
	if !changed {
		t.Fatalf("applyArchiveCoverNodeIDToMeta() changed = false, want true")
	}
	if !strings.Contains(got, `"coverNodeId":456`) {
		t.Fatalf("applyArchiveCoverNodeIDToMeta() = %s, want coverNodeId in payload", got)
	}
}

func TestResolveNodeMediaDurationFromMeta(t *testing.T) {
	t.Parallel()

	got := resolveNodeMediaDurationFromMeta(`{"__omniflowNodeMetadataV1":{"media":{"durationSeconds":95.25}}}`)
	if got != 95.25 {
		t.Fatalf("resolveNodeMediaDurationFromMeta() = %v, want 95.25", got)
	}
}

func TestApplyNodeMediaDurationToMetaPreservesExistingFields(t *testing.T) {
	t.Parallel()

	got, changed := applyNodeMediaDurationToMeta(`{"tagIds":[1,2]}`, 120.5)
	if !changed {
		t.Fatalf("applyNodeMediaDurationToMeta() changed = false, want true")
	}
	if !strings.Contains(got, `"tagIds":[1,2]`) {
		t.Fatalf("applyNodeMediaDurationToMeta() = %s, want tagIds preserved", got)
	}
	if !strings.Contains(got, `"durationSeconds":120.5`) {
		t.Fatalf("applyNodeMediaDurationToMeta() = %s, want durationSeconds", got)
	}
	if !strings.Contains(got, `"source":"ffprobe"`) {
		t.Fatalf("applyNodeMediaDurationToMeta() = %s, want source", got)
	}
}
