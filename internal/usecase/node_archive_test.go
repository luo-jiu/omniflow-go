package usecase

import (
	"strings"
	"testing"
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

func TestResolveArchiveCardDuration(t *testing.T) {
	t.Parallel()

	const saved = `{"__omniflowViewerStateV1":{"videoPlayer":{"currentTime":12,"duration":95.25}}}`
	const legacy = `{"__omniflow_viewer_state_v1":{"video_player":{"duration":"95.25"}}}`
	const intrinsic = `{"__omniflowNodeMetadataV1":{"media":{"durationSeconds":48.5}},
		"__omniflowViewerStateV1":{"videoPlayer":{"duration":95.25}}}`
	const invalid = `{"__omniflowViewerStateV1":{"videoPlayer":{"duration":"NaN"}}}`
	const infinite = `{"__omniflowViewerStateV1":{"videoPlayer":{"duration":"+Inf"}}}`
	const negative = `{"__omniflowViewerStateV1":{"videoPlayer":{"duration":-95.25}}}`
	cases := []struct {
		name        string
		builtInType string
		cardKind    string
		mediaNodeID uint64
		mediaMeta   string
		want        float64
		wantWarmup  bool
	}{
		{name: "saved video duration", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: saved, want: 95.25, wantWarmup: true},
		{name: "legacy viewer keys", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: legacy, want: 95.25, wantWarmup: true},
		{name: "intrinsic duration wins", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: intrinsic, want: 48.5},
		{name: "invalid duration", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: invalid, wantWarmup: true},
		{name: "infinite duration", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: infinite, wantWarmup: true},
		{name: "negative duration", builtInType: "VIDEO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: negative, wantWarmup: true},
		{name: "video collection", builtInType: "VIDEO", cardKind: "collection", mediaNodeID: 9,
			mediaMeta: intrinsic},
		{name: "audio ignores video playback state", builtInType: "AUDIO", cardKind: "media", mediaNodeID: 9,
			mediaMeta: saved, wantWarmup: true},
		{name: "duration must come from a media node", builtInType: "VIDEO", cardKind: "media",
			mediaMeta: saved},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			duration, warmup := resolveArchiveCardDuration(tc.builtInType, tc.cardKind, tc.mediaNodeID, tc.mediaMeta)
			if duration != tc.want || warmup != tc.wantWarmup {
				t.Fatalf("resolveArchiveCardDuration() = (%v, %t), want (%v, %t)", duration, warmup, tc.want, tc.wantWarmup)
			}
		})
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
