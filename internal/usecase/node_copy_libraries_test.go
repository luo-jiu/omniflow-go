package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainlibrary "omniflow-go/internal/domain/library"
)

type copyLibraryPolicies map[uint64]domainlibrary.AccessLockPolicy

func (p copyLibraryPolicies) LibraryOwnerID(_ context.Context, id uint64) (uint64, error) {
	return p[id].OwnerID, nil
}

func (p copyLibraryPolicies) LibraryAccessPolicy(_ context.Context, id uint64) (domainlibrary.AccessLockPolicy, error) {
	return p[id], nil
}

func expectCrossCopyLibraries(mock sqlmock.Sqlmock, rows *sqlmock.Rows) {
	mock.ExpectQuery(`SELECT .* FROM "libraries" .*"deleted_at" IS NULL ORDER BY .*"id" ASC FOR SHARE`).
		WithArgs(3, 7).WillReturnRows(rows)
}

func TestCrossLibraryCopy(t *testing.T) {
	for _, dry := range []bool{false, true} {
		t.Run(fmt.Sprintf("dryRun=%t", dry), func(t *testing.T) {
			u, mock, store := newCopyTest(t)
			unlocks := authz.NewLibraryUnlocks()
			policies := copyLibraryPolicies{}
			var proofs []string
			for _, id := range []uint64{3, 7} {
				policies[id] = domainlibrary.AccessLockPolicy{OwnerID: 42, Version: 1, PublicKey: []byte{1}}
				token, _, err := unlocks.IssueGrant(authz.LibraryUnlockScope{OwnerID: 42, LibraryID: id, Version: 1})
				if err != nil {
					t.Fatal(err)
				}
				proofs = append(proofs, token)
			}
			u.authorizer = authz.NewLibraryAuthorizerWithAccessLocks(policies, unlocks)
			cmd := CopyNodeCommand{
				Actor: actor.Actor{Kind: actor.KindUser, ID: "42"}, LibraryID: 3, NodeID: 9,
				TargetLibraryID: 7, ParentID: 10, Recursive: true, DryRun: dry,
			}
			for _, proof := range []string{"", proofs[0], proofs[1]} {
				ctx := authz.WithLibraryUnlockProof(context.Background(), proof)
				if _, err := u.Copy(ctx, cmd); !errors.Is(err, authz.ErrLibraryLocked) || store.stats != 0 {
					t.Fatalf("missing library grant: err=%v storage probes=%d", err, store.stats)
				}
			}

			mock.ExpectBegin()
			expectCrossCopyLibraries(mock, sqlmock.NewRows([]string{"id"}).AddRow(3).AddRow(7))
			expectCopyView(mock, 9, 2, false)
			expectCopyViewInLibrary(mock, 10, 0, 7, false, 0)
			expectCopyView(mock, 11, 9, true)
			expectCopyCreateAt(mock, false, 20, 10, 7, false)
			expectCopyCreateAt(mock, false, 21, 20, 7, true)
			if dry {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}
			ctx := authz.WithLibraryUnlockProof(context.Background(), strings.Join(proofs, ","))
			result, err := u.Copy(ctx, cmd)
			if err != nil {
				t.Fatal(err)
			}
			if result.Node.LibraryID != 7 || result.Node.ParentID != 10 || result.CopiedCount != 2 ||
				len(result.AffectedParentIDs) != 1 || result.AffectedParentIDs[0] != 10 {
				t.Fatal(result)
			}
			if dry {
				if result.Node.ID != 0 || store.stats != 1 || store.uploads != 0 || store.deletes != 0 {
					t.Fatalf("dry run: %+v %+v", result, store)
				}
			} else if store.uploads != 1 || !strings.HasPrefix(store.key, "libraries/7/") || store.content != "hello" {
				t.Fatalf("cross-library object: %+v", store)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCrossLibraryCopyRejectsMissingLibraryAndForeignParent(t *testing.T) {
	for _, missingParent := range []bool{false, true} {
		u, mock, store := newCopyTest(t)
		mock.ExpectBegin()
		libs := sqlmock.NewRows([]string{"id"}).AddRow(3)
		if missingParent {
			libs.AddRow(7)
		}
		expectCrossCopyLibraries(mock, libs)
		if missingParent {
			expectCopyView(mock, 9, 2, true)
			mock.ExpectQuery(`SELECT .* FROM "nodes" .*FOR SHARE`).WithArgs(10, 7, 1).
				WillReturnRows(sqlmock.NewRows([]string{"id"}))
		}
		mock.ExpectRollback()
		_, err := u.Copy(context.Background(), CopyNodeCommand{LibraryID: 3, NodeID: 9, TargetLibraryID: 7, ParentID: 10})
		if !errors.Is(err, ErrNotFound) || store.stats != 0 || store.uploads != 0 {
			t.Fatalf("err=%v, store=%+v", err, store)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCrossLibraryCopyRequiresBothPermissions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		actor  actor.Actor
		source uint64
		target uint64
	}{
		{"foreign source", actor.Actor{Kind: actor.KindUser, ID: "42"}, 17, 42},
		{"foreign target", actor.Actor{Kind: actor.KindUser, ID: "42"}, 42, 17},
		{"missing read scope", actor.Actor{Kind: actor.KindSystem, Scopes: []string{"library:write"}}, 42, 42},
		{"missing write scope", actor.Actor{Kind: actor.KindSystem, Scopes: []string{"library:read"}}, 42, 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, _, store := newCopyTest(t)
			policies := copyLibraryPolicies{3: {OwnerID: tc.source}, 7: {OwnerID: tc.target}}
			u.authorizer = authz.NewLibraryAuthorizerWithAccessLocks(policies, authz.NewLibraryUnlocks())
			for _, dry := range []bool{false, true} {
				_, err := u.Copy(context.Background(), CopyNodeCommand{
					Actor: tc.actor, LibraryID: 3, TargetLibraryID: 7, NodeID: 9, ParentID: 10, DryRun: dry,
				})
				if !errors.Is(err, authz.ErrPermissionDenied) || store.stats != 0 {
					t.Fatalf("dryRun=%t: err=%v, store=%+v", dry, err, store)
				}
			}
		})
	}
}
