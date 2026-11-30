package usecase

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"unicode/utf8"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domaintag "omniflow-go/internal/domain/tag"
	"omniflow-go/internal/repository"
)

// LibraryTagCreateCommand 创建资料库共享的资源标签。
type LibraryTagCreateCommand struct {
	Actor                                          actor.Actor
	LibraryID                                      uint64
	Name, Dimension, Color, TextColor, Description string
	Usage, PresetKey                               string
	SortOrder, Enabled                             *int
	DryRun                                         bool
}

// LibraryTagUpdateCommand 只更新出现的字段，空 textColor/description 表示清空。
type LibraryTagUpdateCommand struct {
	Actor                                          actor.Actor
	LibraryID, TagID                               uint64
	Name, Dimension, Color, TextColor, Description *string
	SortOrder, Enabled                             *int
	DryRun                                         bool
}

// LibraryTagDeleteCommand 软删除库内定义，保留节点关系供回显清理。
type LibraryTagDeleteCommand struct {
	Actor            actor.Actor
	LibraryID, TagID uint64
	DryRun           bool
}

func normalizeLibraryTagName(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || utf8.RuneCountInString(value) > 64 {
		return "", fmt.Errorf("%w: name must contain 1 to 64 characters", ErrInvalidArgument)
	}
	return value, nil
}

func normalizeLibraryTagUsage(rawUsage, rawPreset string) (string, *string, error) {
	usage := strings.TrimSpace(rawUsage)
	if usage == "" {
		usage = domaintag.UsageContent
	}
	key := strings.TrimSpace(rawPreset)
	if usage != domaintag.UsageContent && usage != domaintag.UsageFileLabel {
		return "", nil, fmt.Errorf("%w: invalid tag usage", ErrInvalidArgument)
	}
	if key == "" {
		return usage, nil, nil
	}
	if usage == domaintag.UsageFileLabel {
		switch key {
		case "red", "orange", "yellow", "green", "blue", "indigo", "violet":
			return usage, &key, nil
		}
	}
	return "", nil, fmt.Errorf("%w: invalid tag presetKey", ErrInvalidArgument)
}

func normalizeLibraryTagDimension(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		value = "custom"
	}
	if utf8.RuneCountInString(value) > 64 {
		return "", fmt.Errorf("%w: dimension must contain at most 64 characters", ErrInvalidArgument)
	}
	return value, nil
}

func normalizeLibraryTagDescription(raw string) (*string, error) {
	value := strings.TrimSpace(raw)
	if utf8.RuneCountInString(value) > 255 {
		return nil, fmt.Errorf("%w: description must contain at most 255 characters", ErrInvalidArgument)
	}
	if value == "" {
		return nil, nil
	}
	return &value, nil
}

func validateLibraryTagSort(value *int) error {
	if value != nil && (*value < math.MinInt32 || *value > math.MaxInt32) {
		return fmt.Errorf("%w: sortOrder is out of range", ErrInvalidArgument)
	}
	return nil
}

func (u *TagUseCase) prepareLibraryTagMutation(ctx context.Context, principal actor.Actor, libraryID, id uint64) error {
	if id > math.MaxInt64 {
		return ErrInvalidArgument
	}
	if err := u.authorizeLibraryTag(ctx, principal, libraryID, authz.ActionWrite); err != nil {
		return err
	}
	if u.tx == nil {
		return fmt.Errorf("tag mutation requires transaction manager")
	}
	return nil
}

// CreateLibraryTag 与真实写入共用所有校验，dry-run 由事务回滚。
func (u *TagUseCase) CreateLibraryTag(ctx context.Context, cmd LibraryTagCreateCommand) (domaintag.Tag, error) {
	var result domaintag.Tag
	if err := u.prepareLibraryTagMutation(ctx, cmd.Actor, cmd.LibraryID, 0); err != nil {
		return result, err
	}
	ownerID, err := actorIDToUint64(cmd.Actor)
	if err != nil {
		return result, err
	}
	name, err := normalizeLibraryTagName(cmd.Name)
	if err != nil {
		return result, err
	}
	usage, preset, err := normalizeLibraryTagUsage(cmd.Usage, cmd.PresetKey)
	if err != nil {
		return result, err
	}
	dimension, err := normalizeLibraryTagDimension(cmd.Dimension)
	if err != nil {
		return result, err
	}
	color, err := normalizeTagColor(cmd.Color, true)
	if err != nil {
		return result, err
	}
	textColor, err := normalizeOptionalTagColor(cmd.TextColor)
	if err != nil {
		return result, err
	}
	description, err := normalizeLibraryTagDescription(cmd.Description)
	if err != nil {
		return result, err
	}
	enabled, err := normalizeEnabled(cmd.Enabled)
	if err != nil {
		return result, err
	}
	if err := validateLibraryTagSort(cmd.SortOrder); err != nil {
		return result, err
	}
	err = u.withinMutationTx(ctx, cmd.DryRun, func(txCtx context.Context) error {
		var writeErr error
		result, writeErr = u.tags.CreateLibraryTag(txCtx, cmd.LibraryID, ownerID, repository.CreateTagInput{
			Name: name, Dimension: dimension, Usage: usage, PresetKey: preset, Color: color, TextColor: textColor,
			Description: description, Enabled: enabled, SortOrder: normalizeSortOrder(cmd.SortOrder)})
		return writeErr
	})
	slog.InfoContext(ctx, "tag.library.create", "library_id", cmd.LibraryID, "tag_id", result.ID, "mode", resolveMutationMode(cmd.DryRun), "success", err == nil)
	return result, mapLibraryTagError(err)
}

func libraryTagPatch(cmd LibraryTagUpdateCommand) (repository.LibraryTagPatch, error) {
	var patch repository.LibraryTagPatch
	if cmd.Name != nil {
		value, err := normalizeLibraryTagName(*cmd.Name)
		if err != nil {
			return patch, err
		}
		patch.Name = &value
	}
	if cmd.Dimension != nil {
		value, err := normalizeLibraryTagDimension(*cmd.Dimension)
		if err != nil {
			return patch, err
		}
		patch.Dimension = &value
	}
	if cmd.Color != nil {
		value, err := normalizeTagColor(*cmd.Color, true)
		if err != nil {
			return patch, err
		}
		patch.Color = &value
	}
	if cmd.TextColor != nil {
		value, err := normalizeOptionalTagColor(*cmd.TextColor)
		if err != nil {
			return patch, err
		}
		patch.TextColor = &value
	}
	if cmd.Description != nil {
		value, err := normalizeLibraryTagDescription(*cmd.Description)
		if err != nil {
			return patch, err
		}
		patch.Description = &value
	}
	if cmd.Enabled != nil {
		value, err := normalizeEnabled(cmd.Enabled)
		if err != nil {
			return patch, err
		}
		patch.Enabled = &value
	}
	if err := validateLibraryTagSort(cmd.SortOrder); err != nil {
		return patch, err
	}
	patch.SortOrder = cmd.SortOrder
	return patch, nil
}

// UpdateLibraryTag 在行锁内应用补丁，省略字段不覆盖并发变更。
func (u *TagUseCase) UpdateLibraryTag(ctx context.Context, cmd LibraryTagUpdateCommand) (domaintag.Tag, error) {
	var result domaintag.Tag
	if cmd.TagID == 0 {
		return result, ErrInvalidArgument
	}
	if err := u.prepareLibraryTagMutation(ctx, cmd.Actor, cmd.LibraryID, cmd.TagID); err != nil {
		return result, err
	}
	patch, err := libraryTagPatch(cmd)
	if err != nil {
		return result, err
	}
	err = u.withinMutationTx(ctx, cmd.DryRun, func(txCtx context.Context) error {
		tag, err := u.tags.FindLibraryTag(txCtx, cmd.LibraryID, cmd.TagID, true)
		if err != nil {
			return err
		}
		if tag.PresetKey != nil &&
			((patch.Name != nil && *patch.Name != tag.Name) || (patch.Color != nil && *patch.Color != tag.Color)) {
			return fmt.Errorf("%w: file label preset names and colors cannot be changed", ErrConflict)
		}
		var writeErr error
		result, writeErr = u.tags.UpdateLibraryTag(txCtx, cmd.LibraryID, cmd.TagID, patch)
		return writeErr
	})
	slog.InfoContext(ctx, "tag.library.update", "library_id", cmd.LibraryID, "tag_id", cmd.TagID, "mode", resolveMutationMode(cmd.DryRun), "success", err == nil)
	return result, mapLibraryTagError(err)
}

// DeleteLibraryTag 不删除关联记录，因此停用或删除的标签仍可在节点上被移除。
func (u *TagUseCase) DeleteLibraryTag(ctx context.Context, cmd LibraryTagDeleteCommand) error {
	if cmd.TagID == 0 {
		return ErrInvalidArgument
	}
	if err := u.prepareLibraryTagMutation(ctx, cmd.Actor, cmd.LibraryID, cmd.TagID); err != nil {
		return err
	}
	err := u.withinMutationTx(ctx, cmd.DryRun, func(txCtx context.Context) error {
		tag, err := u.tags.FindLibraryTag(txCtx, cmd.LibraryID, cmd.TagID, true)
		if err != nil {
			return err
		}
		if tag.PresetKey != nil {
			return fmt.Errorf("%w: file label presets can be disabled but cannot be deleted", ErrConflict)
		}
		return u.tags.DeleteLibraryTag(txCtx, cmd.LibraryID, cmd.TagID)
	})
	slog.InfoContext(ctx, "tag.library.delete", "library_id", cmd.LibraryID, "tag_id", cmd.TagID, "mode", resolveMutationMode(cmd.DryRun), "success", err == nil)
	return mapLibraryTagError(err)
}
