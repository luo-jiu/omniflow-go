package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domaintag "omniflow-go/internal/domain/tag"
	"omniflow-go/internal/repository"
)

// LibraryTagsQuery 面向界面、CLI 与 Agent 的统一服务端分页请求。
type LibraryTagsQuery struct {
	Actor              actor.Actor
	LibraryID          uint64
	Keyword, Dimension string
	Enabled            *int
	IDs                []uint64
	NodeID             uint64
	Limit              int
	Cursor             string
}

func normalizeLibraryTagFilter(input LibraryTagsQuery) (repository.LibraryTagFilter, error) {
	filter := repository.LibraryTagFilter{LibraryID: input.LibraryID, Keyword: strings.TrimSpace(input.Keyword),
		Dimension: strings.ToLower(strings.TrimSpace(input.Dimension)), Enabled: input.Enabled, NodeID: input.NodeID}
	if input.LibraryID == 0 || input.LibraryID > math.MaxInt64 || input.NodeID > math.MaxInt64 ||
		len(input.IDs) > 100 || utf8.RuneCountInString(filter.Keyword) > 64 || utf8.RuneCountInString(filter.Dimension) > 64 {
		return filter, fmt.Errorf("%w: invalid library tag query", ErrInvalidArgument)
	}
	if input.Enabled != nil && *input.Enabled != 0 && *input.Enabled != 1 {
		return filter, fmt.Errorf("%w: enabled only supports 0 or 1", ErrInvalidArgument)
	}
	for _, id := range input.IDs {
		if id == 0 || id > math.MaxInt64 {
			return filter, fmt.Errorf("%w: tag ids must be positive", ErrInvalidArgument)
		}
	}
	filter.IDs = normalizePositiveUint64List(input.IDs)
	sort.Slice(filter.IDs, func(i, j int) bool { return filter.IDs[i] < filter.IDs[j] })
	return filter, nil
}

func (u *TagUseCase) authorizeLibraryTag(ctx context.Context, principal actor.Actor, libraryID uint64, action authz.Action) error {
	if err := u.ensureTagsConfigured(); err != nil {
		return err
	}
	if libraryID == 0 || libraryID > math.MaxInt64 {
		return fmt.Errorf("%w: libraryId is required", ErrInvalidArgument)
	}
	if u.authorizer == nil {
		return authz.ErrPermissionDenied
	}
	return u.authorizer.Authorize(ctx, principal, authz.Resource{Kind: "library", ID: strconv.FormatUint(libraryID, 10)}, action)
}

// ListLibraryTags 先授权，再在数据库筛选与分页，游标不代替授权。
func (u *TagUseCase) ListLibraryTags(ctx context.Context, input LibraryTagsQuery) (domaintag.Page, error) {
	page := domaintag.Page{Entries: []domaintag.Tag{}}
	filter, err := normalizeLibraryTagFilter(input)
	if err != nil {
		return page, err
	}
	if input.Limit == 0 {
		input.Limit = 50
	}
	if input.Limit < 1 || input.Limit > 100 || len(input.Cursor) > 256 {
		return page, fmt.Errorf("%w: invalid tag pagination", ErrInvalidArgument)
	}
	if err := u.authorizeLibraryTag(ctx, input.Actor, input.LibraryID, authz.ActionRead); err != nil {
		return page, err
	}
	serialized, _ := json.Marshal(filter)
	hash := sha256.Sum256(serialized)
	scope := hex.EncodeToString(hash[:])
	var cursor metadataCursor
	if input.Cursor != "" {
		data, decodeErr := base64.RawURLEncoding.DecodeString(input.Cursor)
		if decodeErr != nil || json.Unmarshal(data, &cursor) != nil || cursor.Scope != scope || cursor.After == 0 || cursor.After > math.MaxInt64 {
			return page, fmt.Errorf("%w: cursor does not match tag query", ErrInvalidArgument)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := u.tags.ListLibraryTags(ctx, filter, cursor.After, input.Limit+1)
	if err != nil {
		return page, mapLibraryTagError(err)
	}
	page.HasMore = len(rows) > input.Limit
	if page.HasMore {
		rows = rows[:input.Limit]
	}
	page.Entries = rows
	if page.HasMore {
		data, _ := json.Marshal(metadataCursor{After: rows[len(rows)-1].ID, Scope: scope})
		page.NextCursor = base64.RawURLEncoding.EncodeToString(data)
	}
	return page, nil
}

func mapLibraryTagError(err error) error {
	if errors.Is(err, repository.ErrNotFound) {
		return ErrNotFound
	}
	if errors.Is(err, repository.ErrConflict) {
		return ErrConflict
	}
	return err
}
