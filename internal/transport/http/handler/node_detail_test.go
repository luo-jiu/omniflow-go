package handler

import (
	"encoding/json"
	"testing"
	"time"

	domainnode "omniflow-go/internal/domain/node"
)

func TestNodeDetailResponseIncludesTimestamps(t *testing.T) {
	createdAt := time.Date(2026, time.August, 25, 12, 30, 15, 0, time.UTC)
	updatedAt := createdAt.Add(90 * time.Minute)
	response := newNodeDetailResponse(domainnode.Node{
		ID:        42,
		Name:      "notes",
		Type:      domainnode.TypeFile,
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	})

	payload, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal node detail response: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("unmarshal node detail response: %v", err)
	}
	if decoded["createdAt"] != createdAt.Format(time.RFC3339) {
		t.Fatalf("createdAt = %v, want %s", decoded["createdAt"], createdAt.Format(time.RFC3339))
	}
	if decoded["updatedAt"] != updatedAt.Format(time.RFC3339) {
		t.Fatalf("updatedAt = %v, want %s", decoded["updatedAt"], updatedAt.Format(time.RFC3339))
	}
}

func TestNodeDetailResponseFileSize(t *testing.T) {
	for _, tc := range []struct {
		size  int64
		known bool
	}{{0, true}, {42, true}, {0, false}, {-1, false}} {
		data, err := json.Marshal(newNodeDetailResponse(domainnode.Node{Type: domainnode.TypeFile, FileSize: tc.size, FileSizeKnown: tc.known}))
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			FileSize *int64 `json:"fileSize"`
		}
		if err = json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		if tc.known != (out.FileSize != nil) || out.FileSize != nil && *out.FileSize != tc.size {
			t.Fatal(string(data))
		}
	}
}
