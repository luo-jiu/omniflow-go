package node

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// ArchiveCoverNodeID 读取当前及历史版本视图配置中的图片节点引用。
func ArchiveCoverNodeID(viewMeta, builtInType string) uint64 {
	var meta map[string]json.RawMessage
	if json.Unmarshal([]byte(viewMeta), &meta) != nil {
		return 0
	}
	if builtInType == "ASMR" || builtInType == "VIDEO" || builtInType == "AUDIO" {
		return coverReference(meta["coverNodeId"])
	}
	for _, keys := range [][2]string{
		{"__omniflowViewerStateV1", "__omniflow_viewer_state_v1"},
		{"comicArchiveCard", "comic_archive_card"},
	} {
		raw, ok := meta[keys[0]]
		if !ok {
			raw = meta[keys[1]]
		}
		meta = nil
		if json.Unmarshal(raw, &meta) != nil {
			return 0
		}
	}
	if id := coverReference(meta["coverNodeId"]); id > 0 {
		return id
	}
	return coverReference(meta["cover_node_id"])
}

func coverReference(raw json.RawMessage) uint64 {
	text := string(raw)
	if !strings.HasPrefix(text, `"`) && strings.ContainsAny(text, ".eE") {
		// 历史 JSON 数字可以是 10.0 或 1e1，保留有效整型 ID。
		value, err := strconv.ParseFloat(text, 64)
		if err == nil && value > 0 && value < math.MaxInt64 && math.Trunc(value) == value {
			return uint64(value)
		}
		return 0
	}
	if strings.HasPrefix(text, `"`) {
		if json.Unmarshal(raw, &text) != nil {
			return 0
		}
	}
	id, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return uint64(id)
}
