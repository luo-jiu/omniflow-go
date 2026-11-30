package authz

import (
	"context"
	"strconv"
	"strings"

	"omniflow-go/internal/actor"
	domainlibrary "omniflow-go/internal/domain/library"
)

// LibraryOwnerLookup 查询资料库归属用户。
// 实现位于 repository 层，授权器只依赖这个最小端口。
type LibraryOwnerLookup interface {
	LibraryOwnerID(ctx context.Context, libraryID uint64) (uint64, error)
}

// LibraryAccessLookup returns both the owner and the access-lock generation.
type LibraryAccessLookup interface {
	LibraryOwnerLookup
	LibraryAccessPolicy(ctx context.Context, libraryID uint64) (domainlibrary.AccessLockPolicy, error)
}

// LibraryAuthorizer 按资料库 owner 和 actor scope 执行 fail-closed 授权。
type LibraryAuthorizer struct {
	libraries LibraryOwnerLookup
	policies  LibraryAccessLookup
	unlocks   *LibraryUnlocks
}

// NewLibraryAuthorizer 创建资料库授权器。
func NewLibraryAuthorizer(libraries LibraryOwnerLookup) *LibraryAuthorizer {
	return &LibraryAuthorizer{libraries: libraries}
}

// NewLibraryAuthorizerWithAccessLocks creates the production authorizer with a content gate.
func NewLibraryAuthorizerWithAccessLocks(libraries LibraryAccessLookup, unlocks *LibraryUnlocks) *LibraryAuthorizer {
	return &LibraryAuthorizer{libraries: libraries, policies: libraries, unlocks: unlocks}
}

// Authorize 检查 actor 是否可以访问指定资料库。
func (a *LibraryAuthorizer) Authorize(ctx context.Context, principal actor.Actor, resource Resource, action Action) error {
	if a == nil || a.libraries == nil || resource.Kind != "library" {
		return ErrPermissionDenied
	}

	libraryID, err := strconv.ParseUint(strings.TrimSpace(resource.ID), 10, 64)
	if err != nil || libraryID == 0 {
		return ErrPermissionDenied
	}

	_, err = a.authorizeLibrary(ctx, principal, libraryID, action, false)
	return err
}

// AuthorizeLibrarySummary allows the owner to locate and unlock a protected library.
func (a *LibraryAuthorizer) AuthorizeLibrarySummary(ctx context.Context, principal actor.Actor, libraryID uint64) error {
	_, err := a.authorizeLibrary(ctx, principal, libraryID, ActionRead, true)
	return err
}

// AuthorizeLibraryContent returns the generation of an authorized content read.
func (a *LibraryAuthorizer) AuthorizeLibraryContent(ctx context.Context, principal actor.Actor, libraryID uint64) (int64, error) {
	return a.authorizeLibrary(ctx, principal, libraryID, ActionRead, false)
}

func (a *LibraryAuthorizer) authorizeLibrary(
	ctx context.Context, principal actor.Actor, libraryID uint64, action Action, summary bool,
) (int64, error) {
	if a == nil || a.libraries == nil || libraryID == 0 {
		return 0, ErrPermissionDenied
	}
	scoped := hasLibraryScope(principal, action)
	userID, _ := strconv.ParseUint(strings.TrimSpace(principal.ID), 10, 64)
	user := userID != 0 && (principal.Kind == actor.KindUser || principal.Kind == actor.KindAgent)
	if !scoped && !user {
		return 0, ErrPermissionDenied
	}
	if a.policies == nil {
		if scoped {
			return 0, nil
		}
		ownerID, err := a.libraries.LibraryOwnerID(ctx, libraryID)
		if err != nil || ownerID != userID {
			return 0, ErrPermissionDenied
		}
		return 0, nil
	}
	policy, err := a.policies.LibraryAccessPolicy(ctx, libraryID)
	if err != nil || (!scoped && policy.OwnerID != userID) {
		return 0, ErrPermissionDenied
	}
	if len(policy.PublicKey) == 0 {
		return policy.Version, nil
	}
	// 受保护库的摘要和临时授权仅属于发起交互的所有者。
	if principal.Kind != actor.KindUser || policy.OwnerID != userID {
		return 0, ErrPermissionDenied
	}
	scope := LibraryUnlockScope{OwnerID: userID, LibraryID: libraryID, Version: policy.Version}
	if !summary && !a.unlocks.Allows(ctx, scope) {
		return 0, ErrLibraryLocked
	}
	return policy.Version, nil
}

func hasLibraryScope(principal actor.Actor, action Action) bool {
	wanted := "library:" + string(action)
	for _, scope := range principal.Scopes {
		scope = strings.TrimSpace(scope)
		if scope == "library:*" || scope == wanted {
			return true
		}
	}
	return false
}
