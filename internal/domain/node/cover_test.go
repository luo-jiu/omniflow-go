package node

import "testing"

func TestArchiveCoverReferenceFormats(t *testing.T) {
	for _, tc := range []struct {
		kind string
		meta string
		want uint64
	}{
		{"AUDIO", `{"coverNodeId":"13"}`, 13},
		{"VIDEO", `{"coverNodeId":14}`, 14},
		{"VIDEO", `{"coverNodeId":14.0}`, 14},
		{"COMIC", `{"__omniflow_viewer_state_v1":{"comic_archive_card":{"cover_node_id":"15"}}}`, 15},
		{"COMIC", `{"__omniflowViewerStateV1":{"comicArchiveCard":{"coverNodeId":16}}}`, 16},
		{"ASMR", `{"coverNodeId":"9999999999999999999999"}`, 0},
	} {
		if id := ArchiveCoverNodeID(tc.meta, tc.kind); id != tc.want {
			t.Fatalf("%s: cover reference %d, want %d", tc.meta, id, tc.want)
		}
	}
}
