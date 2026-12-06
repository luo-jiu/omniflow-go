package usecase

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainlibrary "omniflow-go/internal/domain/library"
	"omniflow-go/internal/repository"
)

const (
	libraryLockEnable     = "enable"
	libraryLockUnlock     = "unlock"
	libraryLockDisable    = "disable"
	libraryLockCLISession = "cli-session"
)

// LibraryAccessStatus describes the persisted setting and access for this request.
type LibraryAccessStatus struct {
	AccessLocked bool `json:"accessLocked"`
	Unlocked     bool `json:"unlocked"`
}

// LibraryAccessResult is the result of proof verification or a grant renewal.
type LibraryAccessResult struct {
	AccessLocked bool       `json:"accessLocked"`
	UnlockToken  string     `json:"unlockToken,omitempty"`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty"`
}

func (u *LibraryUseCase) ownedAccessPolicy(
	ctx context.Context, principal actor.Actor, libraryID uint64,
) (domainlibrary.AccessLockPolicy, authz.LibraryUnlockScope, error) {
	var policy domainlibrary.AccessLockPolicy
	var scope authz.LibraryUnlockScope
	if libraryID == 0 || libraryID > math.MaxInt64 {
		return policy, scope, ErrInvalidArgument
	}
	if u.libraries == nil || u.unlocks == nil {
		return policy, scope, authz.ErrLibraryUnlockBusy
	}
	ownerID, err := actorIDToUint64(principal)
	if err != nil || principal.Kind != actor.KindUser {
		return policy, scope, authz.ErrPermissionDenied
	}
	policy, err = u.libraries.LibraryAccessPolicy(ctx, libraryID)
	if errors.Is(err, repository.ErrNotFound) || (err == nil && policy.OwnerID != ownerID) {
		return policy, scope, authz.ErrPermissionDenied
	}
	if err != nil {
		return policy, scope, err
	}
	scope = authz.LibraryUnlockScope{OwnerID: ownerID, LibraryID: libraryID, Version: policy.Version}
	return policy, scope, nil
}

// LibraryAccessStatus reports lock status independently of access to library contents.
func (u *LibraryUseCase) LibraryAccessStatus(
	ctx context.Context, principal actor.Actor, libraryID uint64,
) (LibraryAccessStatus, error) {
	policy, scope, err := u.ownedAccessPolicy(ctx, principal, libraryID)
	if err != nil {
		return LibraryAccessStatus{}, err
	}
	locked := len(policy.PublicKey) != 0
	return LibraryAccessStatus{AccessLocked: locked, Unlocked: !locked || u.unlocks.Allows(ctx, scope)}, nil
}

// CreateLibraryAccessChallenge prepares a single device authentication operation.
func (u *LibraryUseCase) CreateLibraryAccessChallenge(
	ctx context.Context, principal actor.Actor, libraryID uint64, action string, publicKey []byte,
) (string, []byte, error) {
	policy, scope, err := u.ownedAccessPolicy(ctx, principal, libraryID)
	if err != nil {
		return "", nil, err
	}
	switch action {
	case libraryLockEnable:
		if len(policy.PublicKey) != 0 {
			return "", nil, ErrConflict
		}
		if x, _ := elliptic.Unmarshal(elliptic.P256(), publicKey); x == nil {
			return "", nil, fmt.Errorf("%w: invalid P-256 public key", ErrInvalidArgument)
		}
	case libraryLockUnlock, libraryLockDisable, libraryLockCLISession:
		if len(publicKey) != 0 {
			return "", nil, fmt.Errorf("%w: a public key is only accepted when enabling access lock", ErrInvalidArgument)
		}
		if len(policy.PublicKey) == 0 {
			return "", nil, ErrConflict
		}
		publicKey = policy.PublicKey
	default:
		return "", nil, fmt.Errorf("%w: invalid library access lock action", ErrInvalidArgument)
	}
	return u.unlocks.NewChallenge(scope, action, publicKey)
}

// VerifyLibraryAccessChallenge verifies the signature and applies its one-time action.
func (u *LibraryUseCase) VerifyLibraryAccessChallenge(
	ctx context.Context, principal actor.Actor, libraryID uint64, challengeID string, signature []byte, dryRun bool,
) (result LibraryAccessResult, err error) {
	policy, scope, err := u.ownedAccessPolicy(ctx, principal, libraryID)
	if err != nil {
		return LibraryAccessResult{}, err
	}
	challenge, err := u.unlocks.TakeChallenge(challengeID, scope.OwnerID, libraryID, dryRun)
	if err != nil {
		return LibraryAccessResult{}, err
	}
	if challenge.Action == libraryLockCLISession {
		defer func() {
			_ = u.writeAudit(ctx, principal, "library.access_lock.cli-session", err == nil, map[string]any{
				"library_id": libraryID, "dry_run": dryRun, "mode": resolveMutationMode(dryRun),
			})
		}()
	}
	if challenge.Scope != scope || !validLibraryAccessSignature(challenge, signature) {
		return LibraryAccessResult{}, authz.ErrLibraryChallenge
	}

	switch challenge.Action {
	case libraryLockUnlock, libraryLockCLISession:
		if dryRun {
			return LibraryAccessResult{AccessLocked: true}, nil
		}
		issue := u.unlocks.IssueGrant
		if challenge.Action == libraryLockCLISession {
			issue = u.unlocks.IssueCLISessionGrant
		}
		token, expiresAt, err := issue(scope)
		if err != nil {
			return LibraryAccessResult{}, err
		}
		return LibraryAccessResult{AccessLocked: true, UnlockToken: token, ExpiresAt: &expiresAt}, nil
	case libraryLockEnable, libraryLockDisable:
		// 只有这两个操作会更新资料库的保护策略。
	default:
		return LibraryAccessResult{}, authz.ErrLibraryChallenge
	}

	locked := challenge.Action == libraryLockEnable
	if locked == (len(policy.PublicKey) != 0) {
		return LibraryAccessResult{}, authz.ErrLibraryChallenge
	}
	var newKey []byte
	if locked {
		newKey = challenge.PublicKey
	}
	err = u.withinMutationTx(ctx, dryRun, func(txCtx context.Context) error {
		updated, err := u.libraries.UpdateLibraryAccessPolicy(txCtx, libraryID, scope.OwnerID, scope.Version, newKey)
		if err != nil {
			return err
		}
		if !updated {
			return ErrConflict
		}
		return nil
	})
	_ = u.writeAudit(ctx, principal, "library.access_lock."+challenge.Action, err == nil, map[string]any{
		"library_id": libraryID, "dry_run": dryRun, "mode": resolveMutationMode(dryRun),
	})
	return LibraryAccessResult{AccessLocked: locked}, err
}

func validLibraryAccessSignature(challenge authz.LibraryChallenge, signature []byte) bool {
	x, y := elliptic.Unmarshal(elliptic.P256(), challenge.PublicKey)
	if x == nil || len(signature) == 0 || len(signature) > 72 {
		return false
	}
	digest := sha256.Sum256(challenge.Nonce)
	return ecdsa.VerifyASN1(&ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, digest[:], signature)
}

// RenewLibraryAccess extends one matching grant for a protected library.
func (u *LibraryUseCase) RenewLibraryAccess(
	ctx context.Context, principal actor.Actor, libraryID uint64,
) (LibraryAccessResult, error) {
	policy, scope, err := u.ownedAccessPolicy(ctx, principal, libraryID)
	if err != nil {
		return LibraryAccessResult{}, err
	}
	if len(policy.PublicKey) == 0 {
		return LibraryAccessResult{}, ErrConflict
	}
	token, expiresAt, err := u.unlocks.RenewGrant(ctx, scope)
	if err != nil {
		return LibraryAccessResult{}, err
	}
	return LibraryAccessResult{AccessLocked: true, UnlockToken: token, ExpiresAt: &expiresAt}, nil
}

// RevokeLibraryAccess closes the specified temporary grant without affecting other clients.
func (u *LibraryUseCase) RevokeLibraryAccess(ctx context.Context, principal actor.Actor, libraryID uint64) error {
	_, scope, err := u.ownedAccessPolicy(ctx, principal, libraryID)
	if err != nil {
		return err
	}
	proof := authz.LibraryUnlockProof(ctx)
	if proof == "" || strings.Contains(proof, ",") {
		return fmt.Errorf("%w: one unlock proof is required", ErrInvalidArgument)
	}
	u.unlocks.RevokeGrant(ctx, scope.OwnerID, libraryID)
	return nil
}
