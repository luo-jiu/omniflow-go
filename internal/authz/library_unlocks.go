package authz

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	challengeLifetime  = time.Minute
	grantLifetime      = 5 * time.Minute
	cliSessionLifetime = 30 * time.Minute
	maxUnlockRecords   = 4096
	maxScopeChallenges = 8
	maxUnlockProofs    = 16
	proofLength        = 43
)

// LibraryUnlockHeader carries temporary desktop unlock proofs without changing the login session.
const LibraryUnlockHeader = "X-OmniFlow-Library-Unlock"

var (
	// ErrLibraryLocked indicates that the current request has no live grant for a protected library.
	ErrLibraryLocked = errors.New("library is locked")
	// ErrLibraryChallenge indicates that the challenge or its signature is no longer acceptable.
	ErrLibraryChallenge = errors.New("library unlock challenge is invalid or expired")
	// ErrLibraryUnlockBusy indicates that the bounded unlock store has reached capacity.
	ErrLibraryUnlockBusy = errors.New("library unlock is temporarily unavailable")
)

type libraryUnlockProofKey struct{}

// WithLibraryUnlockProof binds up to sixteen proofs to a request without widening actor permissions.
func WithLibraryUnlockProof(ctx context.Context, header string) context.Context {
	if len(header) > maxUnlockProofs*(proofLength+1)-1 {
		header = ""
	}
	for _, token := range strings.Split(header, ",") {
		if !validUnlockToken(token) {
			header = ""
			break
		}
	}
	return context.WithValue(ctx, libraryUnlockProofKey{}, header)
}

// LibraryUnlockProof returns the bounded proof header carried by the current request.
func LibraryUnlockProof(ctx context.Context) string {
	proof, _ := ctx.Value(libraryUnlockProofKey{}).(string)
	return proof
}

func validUnlockToken(token string) bool {
	if len(token) != proofLength {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(token)
	return err == nil && len(decoded) == 32
}

// LibraryUnlockScope binds grants to one owner, library and persisted policy version.
type LibraryUnlockScope struct {
	OwnerID   uint64
	LibraryID uint64
	Version   int64
}

// LibraryChallenge represents one ephemeral action signed by a registered device.
type LibraryChallenge struct {
	Scope     LibraryUnlockScope
	Action    string
	PublicKey []byte
	Nonce     []byte
	ExpiresAt time.Time
}

type libraryGrant struct {
	scope     LibraryUnlockScope
	expiresAt time.Time
	renewable bool
}

// LibraryUnlocks stores bounded, short-lived challenges and grants in the server process.
type LibraryUnlocks struct {
	mutex      sync.Mutex
	challenges map[[32]byte]LibraryChallenge
	grants     map[[32]byte]libraryGrant
	now        func() time.Time
}

// NewLibraryUnlocks creates the process-local unlock store.
func NewLibraryUnlocks() *LibraryUnlocks {
	return &LibraryUnlocks{
		challenges: make(map[[32]byte]LibraryChallenge),
		grants:     make(map[[32]byte]libraryGrant),
		now:        time.Now,
	}
}

func randomUnlockToken() (string, error) {
	var data [32]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data[:]), nil
}

func (s *LibraryUnlocks) prune(now time.Time) {
	for key, challenge := range s.challenges {
		if !now.Before(challenge.ExpiresAt) {
			delete(s.challenges, key)
		}
	}
	for key, grant := range s.grants {
		if !now.Before(grant.expiresAt) {
			delete(s.grants, key)
		}
	}
}

// NewChallenge registers a bounded, unguessable challenge for the specified action.
func (s *LibraryUnlocks) NewChallenge(scope LibraryUnlockScope, action string, publicKey []byte) (string, []byte, error) {
	id, err := randomUnlockToken()
	if err != nil {
		return "", nil, err
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return "", nil, err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	now := s.now()
	s.prune(now)
	if len(s.challenges) == maxUnlockRecords {
		return "", nil, ErrLibraryUnlockBusy
	}
	scopeChallenges := 0
	for _, pending := range s.challenges {
		if pending.Scope.OwnerID == scope.OwnerID && pending.Scope.LibraryID == scope.LibraryID {
			scopeChallenges++
		}
	}
	if scopeChallenges >= maxScopeChallenges {
		return "", nil, ErrLibraryUnlockBusy
	}
	s.challenges[sha256.Sum256([]byte(id))] = LibraryChallenge{
		Scope: scope, Action: action, PublicKey: publicKey, Nonce: nonce, ExpiresAt: now.Add(challengeLifetime),
	}
	return id, nonce, nil
}

// TakeChallenge verifies ownership and consumes a challenge except during a dry-run.
func (s *LibraryUnlocks) TakeChallenge(id string, ownerID, libraryID uint64, dryRun bool) (LibraryChallenge, error) {
	if !validUnlockToken(id) {
		return LibraryChallenge{}, ErrLibraryChallenge
	}
	key := sha256.Sum256([]byte(id))
	s.mutex.Lock()
	defer s.mutex.Unlock()
	challenge, ok := s.challenges[key]
	if !ok || challenge.Scope.OwnerID != ownerID || challenge.Scope.LibraryID != libraryID || !s.now().Before(challenge.ExpiresAt) {
		return LibraryChallenge{}, ErrLibraryChallenge
	}
	if !dryRun {
		delete(s.challenges, key)
	}
	return challenge, nil
}

// IssueGrant returns an opaque grant for exactly the verified scope.
func (s *LibraryUnlocks) IssueGrant(scope LibraryUnlockScope) (string, time.Time, error) {
	return s.issueGrant(scope, grantLifetime, true)
}

// IssueCLISessionGrant 为当前 CLI 会话单独签发固定到期的授权。
func (s *LibraryUnlocks) IssueCLISessionGrant(scope LibraryUnlockScope) (string, time.Time, error) {
	return s.issueGrant(scope, cliSessionLifetime, false)
}

func (s *LibraryUnlocks) issueGrant(scope LibraryUnlockScope, lifetime time.Duration, renewable bool) (string, time.Time, error) {
	token, err := randomUnlockToken()
	if err != nil {
		return "", time.Time{}, err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	now := s.now()
	s.prune(now)
	if len(s.grants) == maxUnlockRecords {
		return "", time.Time{}, ErrLibraryUnlockBusy
	}
	expiresAt := now.Add(lifetime).UTC()
	s.grants[sha256.Sum256([]byte(token))] = libraryGrant{scope: scope, expiresAt: expiresAt, renewable: renewable}
	return token, expiresAt, nil
}

// Allows checks only grants for the requested scope, using the current expiry.
func (s *LibraryUnlocks) Allows(ctx context.Context, scope LibraryUnlockScope) bool {
	proof := LibraryUnlockProof(ctx)
	if proof == "" || s == nil {
		return false
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	now := s.now()
	for _, token := range strings.Split(proof, ",") {
		grant := s.grants[sha256.Sum256([]byte(token))]
		if grant.scope == scope && now.Before(grant.expiresAt) {
			return true
		}
	}
	return false
}

// RenewGrant extends an existing single grant without reissuing its identity.
func (s *LibraryUnlocks) RenewGrant(ctx context.Context, scope LibraryUnlockScope) (string, time.Time, error) {
	token := LibraryUnlockProof(ctx)
	if !validUnlockToken(token) {
		return "", time.Time{}, ErrLibraryLocked
	}
	key := sha256.Sum256([]byte(token))
	s.mutex.Lock()
	defer s.mutex.Unlock()
	grant := s.grants[key]
	now := s.now()
	if !grant.renewable || grant.scope != scope || !now.Before(grant.expiresAt) {
		return "", time.Time{}, ErrLibraryLocked
	}
	grant.expiresAt = now.Add(grantLifetime).UTC()
	s.grants[key] = grant
	return token, grant.expiresAt, nil
}

// RevokeGrant revokes only the exact proof supplied for an owned library.
func (s *LibraryUnlocks) RevokeGrant(ctx context.Context, ownerID, libraryID uint64) {
	token := LibraryUnlockProof(ctx)
	if !validUnlockToken(token) {
		return
	}
	key := sha256.Sum256([]byte(token))
	s.mutex.Lock()
	defer s.mutex.Unlock()
	grant := s.grants[key]
	if grant.scope.OwnerID == ownerID && grant.scope.LibraryID == libraryID {
		delete(s.grants, key)
	}
}
