package usecase

import (
	"context"
	"encoding/json"
	"testing"
)

type avatarScopeTestStore struct {
	legacyFileKeyTestStore
	deleted []string
}

func (s *avatarScopeTestStore) Delete(_ context.Context, key string) error {
	s.deleted = append(s.deleted, key)
	return nil
}

func TestAvatarObjectScopeGuardsPresignAndCleanup(t *testing.T) {
	const userID = 4099
	const canonical = "user/4099/avatar/2026/11/synthetic.png"
	const registered = "user/4099/avatar/2026/11/library-import.png"
	const legacyURL = "https://fixture.example/legacy.png"
	store := &avatarScopeTestStore{}
	useCase := &UserUseCase{storage: store, libraryKeys: legacyFileKeyLookup{"synthetic/" + registered: true}}
	for _, key := range []string{
		"libraries/42/synthetic.png", "user/4100/avatar/2026/11/other.png",
		"user/4099/avatar/../../libraries/42/synthetic.png", registered,
	} {
		ext, err := json.Marshal(map[string]string{userAvatarExtKey: key, userAvatarLegacyExtKey: legacyURL})
		if err != nil {
			t.Fatal(err)
		}
		if got := useCase.resolveAvatarURL(t.Context(), userID, string(ext)); got != legacyURL {
			t.Fatalf("unsafe key %q did not retain the plain legacy URL: %q", key, got)
		}
		useCase.removePreviousAvatar(t.Context(), userID, key)
	}
	if len(store.signed) != 0 || len(store.deleted) != 0 {
		t.Fatal("unsafe avatar keys reached object storage")
	}
	ext, err := json.Marshal(map[string]string{userAvatarExtKey: canonical})
	if err != nil {
		t.Fatal(err)
	}
	if got := useCase.resolveAvatarURL(t.Context(), userID, string(ext)); got != "http://example.test/"+canonical {
		t.Fatalf("legitimate canonical avatar did not resolve: %q", got)
	}
	useCase.removePreviousAvatar(t.Context(), userID, canonical)
	if len(store.signed) != 1 || store.signed[0] != canonical || len(store.deleted) != 1 || store.deleted[0] != canonical {
		t.Fatal("managed avatar did not use its canonical object key")
	}
}
