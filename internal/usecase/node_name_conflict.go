package usecase

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	domainnode "omniflow-go/internal/domain/node"
)

// ErrNodeNameConflict 表示同一目录的节点显示名称冲突。
var ErrNodeNameConflict = &clientMessageError{cause: ErrConflict, message: "同一目录下已存在同名节点"}

// NodeNameConflictPolicy 定义创建节点遇到同级重名时的处理策略。
type NodeNameConflictPolicy string

const (
	// NodeNameConflictError 表示重名时直接返回 409。
	NodeNameConflictError NodeNameConflictPolicy = "error"
	// NodeNameConflictAutoRename 表示重名时自动追加序号。
	NodeNameConflictAutoRename NodeNameConflictPolicy = "auto_rename"
	// NodeNameConflictReplace 表示重名时替换已有文件的存储内容（仅限文件节点）。
	NodeNameConflictReplace NodeNameConflictPolicy = "replace"

	maxNodeNameLength             = 255
	maxAutoRenameCandidateAttempt = 10000
)

func normalizeNodeNameConflictPolicy(input NodeNameConflictPolicy) (NodeNameConflictPolicy, error) {
	switch strings.ToLower(strings.TrimSpace(string(input))) {
	case "", string(NodeNameConflictError):
		return NodeNameConflictError, nil
	case string(NodeNameConflictAutoRename), "auto-rename", "autorename":
		return NodeNameConflictAutoRename, nil
	case string(NodeNameConflictReplace):
		return NodeNameConflictReplace, nil
	default:
		return "", fmt.Errorf("%w: conflictPolicy only supports error, auto_rename, or replace", ErrInvalidArgument)
	}
}

func (u *NodeUseCase) resolveCreateNodeName(
	ctx context.Context,
	parentID uint64,
	libraryID uint64,
	name string,
	ext string,
	nodeType domainnode.Type,
	policy NodeNameConflictPolicy,
) (string, error) {
	normalizedPolicy, err := normalizeNodeNameConflictPolicy(policy)
	if err != nil {
		return "", err
	}
	if normalizedPolicy == NodeNameConflictError {
		return name, nil
	}

	children, err := u.nodes.ListDirectChildren(ctx, parentID, libraryID)
	if err != nil {
		return "", err
	}
	return resolveAutoRenamedNodeName(name, ext, nodeType, children)
}

func resolveAutoRenamedNodeName(
	name string,
	ext string,
	nodeType domainnode.Type,
	siblings []domainnode.Node,
) (string, error) {
	existingNames := make(map[string]struct{}, len(siblings))
	for _, sibling := range siblings {
		existingNames[nodeVisibleName(sibling.Name, sibling.Ext, sibling.Type)] = struct{}{}
	}

	originalVisibleName := nodeVisibleName(name, ext, nodeType)
	if _, exists := existingNames[originalVisibleName]; !exists {
		return name, nil
	}
	for index := 1; index <= maxAutoRenameCandidateAttempt; index++ {
		suffix := fmt.Sprintf(" (%d)", index)
		candidate := truncateNodeNameForSuffix(name, suffix) + suffix
		if _, exists := existingNames[nodeVisibleName(candidate, ext, nodeType)]; !exists {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%w: no available node name after auto rename", ErrConflict)
}

func nodeVisibleName(name string, ext string, nodeType domainnode.Type) string {
	trimmedName := strings.TrimSpace(name)
	normalizedExt := normalizeNodeExt(ext)
	if nodeType == domainnode.TypeFile && normalizedExt != "" {
		return trimmedName + "." + normalizedExt
	}
	return trimmedName
}

func truncateNodeNameForSuffix(name string, suffix string) string {
	availableRunes := maxNodeNameLength - utf8.RuneCountInString(suffix)
	if availableRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(name) <= availableRunes {
		return name
	}
	runes := []rune(name)
	return string(runes[:availableRunes])
}
