package authz

import (
	"context"
	"errors"
	"testing"
	"time"

	"omniflow-go/internal/actor"
	domainlibrary "omniflow-go/internal/domain/library"
)

type accessPolicyFixture struct {
	policy domainlibrary.AccessLockPolicy
}

func (f *accessPolicyFixture) LibraryOwnerID(context.Context, uint64) (uint64, error) {
	return f.policy.OwnerID, nil
}

func (f *accessPolicyFixture) LibraryAccessPolicy(context.Context, uint64) (domainlibrary.AccessLockPolicy, error) {
	return f.policy, nil
}

func TestLibraryUnlockProofIsBoundToOwnerLibraryAndPolicyGeneration(t *testing.T) {
	ctx := context.Background()
	sessions := NewLibraryUnlocks()
	fixture := &accessPolicyFixture{policy: domainlibrary.AccessLockPolicy{OwnerID: 42, Version: 4, PublicKey: []byte{1}}}
	authorizer := NewLibraryAuthorizerWithAccessLocks(fixture, sessions)
	user := actor.Actor{Kind: actor.KindUser, ID: "42"}

	if err := authorizer.AuthorizeLibrarySummary(ctx, user, 7); err != nil {
		t.Fatalf("locked library summary: %v", err)
	}
	if _, err := authorizer.AuthorizeLibraryContent(ctx, user, 7); !errors.Is(err, ErrLibraryLocked) {
		t.Fatalf("bearer alone gained content access: %v", err)
	}
	unrelated, _, err := sessions.IssueGrant(LibraryUnlockScope{OwnerID: 42, LibraryID: 8, Version: 4})
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := sessions.IssueGrant(LibraryUnlockScope{OwnerID: 42, LibraryID: 7, Version: 4})
	if err != nil {
		t.Fatal(err)
	}
	proved := WithLibraryUnlockProof(ctx, unrelated+","+token)
	if version, err := authorizer.AuthorizeLibraryContent(proved, user, 7); err != nil || version != 4 {
		t.Fatalf("authorized generation = %d, %v", version, err)
	}
	if _, err := authorizer.AuthorizeLibraryContent(WithLibraryUnlockProof(ctx, token), user, 8); !errors.Is(err, ErrLibraryLocked) {
		t.Fatalf("different library accepted proof: %v", err)
	}
	for _, other := range []actor.Actor{
		{Kind: actor.KindUser, ID: "43"},
		{Kind: actor.KindAgent, ID: "42"},
		{Kind: actor.KindSystem, Scopes: []string{"library:*"}},
	} {
		if _, err := authorizer.AuthorizeLibraryContent(proved, other, 7); !errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("different actor accepted proof: %v", err)
		}
	}
	fixture.policy.Version++
	if err := authorizer.Authorize(proved, user, Resource{Kind: "library", ID: "7"}, ActionWrite); !errors.Is(err, ErrLibraryLocked) {
		t.Fatalf("stale grant accepted after the generation changed: %v", err)
	}
}

func TestLibraryUnlockGrantRenewalExpiryAndRevocation(t *testing.T) {
	now := time.Now()
	sessions := NewLibraryUnlocks()
	sessions.now = func() time.Time { return now }
	scope := LibraryUnlockScope{OwnerID: 42, LibraryID: 7, Version: 4}
	token, expires, err := sessions.IssueGrant(scope)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithLibraryUnlockProof(context.Background(), token)
	now = now.Add(time.Minute)
	renewedToken, renewedExpiry, err := sessions.RenewGrant(ctx, scope)
	if err != nil || renewedToken != token || !renewedExpiry.After(expires) {
		t.Fatalf("renew returned a different identity or stale expiry: %v", err)
	}
	now = expires
	if !sessions.Allows(ctx, scope) {
		t.Fatal("renewed grant expired at its former expiry")
	}
	sessions.RevokeGrant(ctx, scope.OwnerID, scope.LibraryID+1)
	if !sessions.Allows(ctx, scope) {
		t.Fatal("another library revoked the grant")
	}
	sessions.RevokeGrant(ctx, scope.OwnerID, scope.LibraryID)
	if sessions.Allows(ctx, scope) {
		t.Fatal("revoked grant retained access")
	}
	other, expiry, err := sessions.IssueGrant(scope)
	if err != nil {
		t.Fatal(err)
	}
	now = expiry
	if sessions.Allows(WithLibraryUnlockProof(context.Background(), other), scope) {
		t.Fatal("expired grant retained access")
	}
}
