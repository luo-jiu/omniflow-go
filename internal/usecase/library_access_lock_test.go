package usecase

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"testing"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/repository"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newLibraryAccessLockFixture(t *testing.T) (*LibraryUseCase, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{
		DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := repository.NewLibraryRepository(gdb)
	unlocks := authz.NewLibraryUnlocks()
	authorizer := authz.NewLibraryAuthorizerWithAccessLocks(repo, unlocks)
	return NewLibraryUseCaseWithAccessLocks(repo, repository.NewTransactor(gdb), authorizer, nil, unlocks), mock
}

func expectLibraryAccessPolicy(mock sqlmock.Sqlmock, key []byte, version int64) {
	mock.ExpectQuery(`SELECT .* FROM "libraries" .*"id".*"deleted_at"`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "access_lock_public_key", "access_lock_version"}).
			AddRow(int64(42), key, version))
}

func createLibraryLockTestKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func signLibraryLockTestChallenge(t *testing.T, key *ecdsa.PrivateKey, challenge []byte) []byte {
	t.Helper()
	digest := sha256.Sum256(challenge)
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signature
}

func TestLibraryAccessLockEnableAndDisableProveDeviceAndVersion(t *testing.T) {
	u, mock := newLibraryAccessLockFixture(t)
	ctx := context.Background()
	owner := actor.Actor{ID: "42", Kind: actor.KindUser}
	device := createLibraryLockTestKey(t)
	publicKey := elliptic.Marshal(device.Curve, device.X, device.Y)
	expectLibraryAccessPolicy(mock, nil, 0)
	id, challenge, err := u.CreateLibraryAccessChallenge(ctx, owner, 7, libraryLockEnable, publicKey)
	if err != nil {
		t.Fatal(err)
	}
	signature := signLibraryLockTestChallenge(t, device, challenge)
	for _, dryRun := range []bool{true, false} {
		expectLibraryAccessPolicy(mock, nil, 0)
		mock.ExpectBegin()
		mock.ExpectExec(`UPDATE "libraries" SET .*"access_lock_public_key".*"access_lock_version"`).WillReturnResult(sqlmock.NewResult(0, 1))
		if dryRun {
			mock.ExpectRollback()
		} else {
			mock.ExpectCommit()
		}
		result, err := u.VerifyLibraryAccessChallenge(ctx, owner, 7, id, signature, dryRun)
		if err != nil || !result.AccessLocked || result.UnlockToken != "" {
			t.Fatalf("enable, dryRun=%t: %+v %v", dryRun, result, err)
		}
	}

	expectLibraryAccessPolicy(mock, publicKey, 1)
	id, challenge, err = u.CreateLibraryAccessChallenge(ctx, owner, 7, libraryLockDisable, nil)
	if err != nil {
		t.Fatal(err)
	}
	expectLibraryAccessPolicy(mock, publicKey, 1)
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "libraries" SET .*"access_lock_public_key".*"access_lock_version"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	result, err := u.VerifyLibraryAccessChallenge(ctx, owner, 7, id, signLibraryLockTestChallenge(t, device, challenge), false)
	if err != nil || result.AccessLocked || result.UnlockToken != "" {
		t.Fatalf("disable: %+v %v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryAccessLockRejectsWrongDeviceAndCannotReplayChallenge(t *testing.T) {
	u, mock := newLibraryAccessLockFixture(t)
	ctx := context.Background()
	owner := actor.Actor{ID: "42", Kind: actor.KindUser}
	device := createLibraryLockTestKey(t)
	publicKey := elliptic.Marshal(device.Curve, device.X, device.Y)
	expectLibraryAccessPolicy(mock, publicKey, 4)
	id, challenge, err := u.CreateLibraryAccessChallenge(ctx, owner, 7, libraryLockUnlock, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []*ecdsa.PrivateKey{createLibraryLockTestKey(t), device} {
		expectLibraryAccessPolicy(mock, publicKey, 4)
		if _, err := u.VerifyLibraryAccessChallenge(ctx, owner, 7, id, signLibraryLockTestChallenge(t, key, challenge), false); !errors.Is(err, authz.ErrLibraryChallenge) {
			t.Fatalf("wrong or reused proof: %v", err)
		}
	}

	expectLibraryAccessPolicy(mock, publicKey, 4)
	id, challenge, err = u.CreateLibraryAccessChallenge(ctx, owner, 7, libraryLockUnlock, nil)
	if err != nil {
		t.Fatal(err)
	}
	expectLibraryAccessPolicy(mock, publicKey, 4)
	result, err := u.VerifyLibraryAccessChallenge(ctx, owner, 7, id, signLibraryLockTestChallenge(t, device, challenge), false)
	if err != nil || !result.AccessLocked || result.UnlockToken == "" || result.ExpiresAt == nil {
		t.Fatalf("unlock: %+v %v", result, err)
	}
	expectLibraryAccessPolicy(mock, publicKey, 4)
	proved := authz.WithLibraryUnlockProof(ctx, result.UnlockToken)
	status, err := u.LibraryAccessStatus(proved, owner, 7)
	if err != nil || !status.AccessLocked || !status.Unlocked {
		t.Fatalf("status: %+v %v", status, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryCLISessionRequiresCurrentRegisteredDevice(t *testing.T) {
	u, mock := newLibraryAccessLockFixture(t)
	ctx := context.Background()
	owner := actor.Actor{ID: "42", Kind: actor.KindUser}
	device := createLibraryLockTestKey(t)
	publicKey := elliptic.Marshal(device.Curve, device.X, device.Y)
	expectLibraryAccessPolicy(mock, nil, 0)
	if _, _, err := u.CreateLibraryAccessChallenge(ctx, owner, 7, libraryLockCLISession, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("unprotected library accepted session authorization: %v", err)
	}
	expectLibraryAccessPolicy(mock, publicKey, 4)
	if _, _, err := u.CreateLibraryAccessChallenge(ctx, owner, 7, libraryLockCLISession, publicKey); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("client-supplied key: %v", err)
	}
	for _, tc := range []struct {
		key            *ecdsa.PrivateKey
		currentVersion int64
	}{
		{createLibraryLockTestKey(t), 4},
		{device, 5},
	} {
		expectLibraryAccessPolicy(mock, publicKey, 4)
		id, challenge, err := u.CreateLibraryAccessChallenge(ctx, owner, 7, libraryLockCLISession, nil)
		if err != nil {
			t.Fatal(err)
		}
		expectLibraryAccessPolicy(mock, publicKey, tc.currentVersion)
		_, err = u.VerifyLibraryAccessChallenge(ctx, owner, 7, id, signLibraryLockTestChallenge(t, tc.key, challenge), false)
		if !errors.Is(err, authz.ErrLibraryChallenge) {
			t.Fatalf("wrong device or changed policy accepted: %v", err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryAccessVerificationRejectsUnknownStoredAction(t *testing.T) {
	u, mock := newLibraryAccessLockFixture(t)
	ctx := context.Background()
	owner := actor.Actor{ID: "42", Kind: actor.KindUser}
	device := createLibraryLockTestKey(t)
	publicKey := elliptic.Marshal(device.Curve, device.X, device.Y)
	scope := authz.LibraryUnlockScope{OwnerID: 42, LibraryID: 7, Version: 4}
	id, nonce, err := u.unlocks.NewChallenge(scope, "unknown-action", publicKey)
	if err != nil {
		t.Fatal(err)
	}
	expectLibraryAccessPolicy(mock, publicKey, 4)
	_, err = u.VerifyLibraryAccessChallenge(ctx, owner, 7, id, signLibraryLockTestChallenge(t, device, nonce), false)
	if !errors.Is(err, authz.ErrLibraryChallenge) {
		t.Fatalf("unknown action: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
