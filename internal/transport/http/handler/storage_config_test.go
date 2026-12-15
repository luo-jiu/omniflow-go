package handler

import (
	"errors"
	"path/filepath"
	"testing"

	"omniflow-go/internal/config"
	"omniflow-go/internal/storage"
)

func TestStorageConfigSaveAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "storage.yaml")
	registry := storage.NewStorageRegistry()
	t.Cleanup(registry.Close)
	fail := errors.New("provider unavailable")
	initial := &config.StorageConfig{
		DefaultProvider: "test",
		Providers: map[string]config.ProviderConfig{
			"test": {Type: "test", Endpoint: "initial.invalid", Bucket: "files"},
		},
	}
	calls := 0
	_, err := registry.Reload(initial, func(alias string, provider config.ProviderConfig) (storage.ObjectStorage, func(), error) {
		calls++
		if calls > 1 {
			saved, err := config.LoadStorageConfig(path)
			if err != nil || saved.Providers[alias] != provider {
				t.Fatalf("provider created before config was saved: %v", err)
			}
		}
		if provider.Endpoint == "fail.invalid" {
			return nil, nil, fail
		}
		return &struct{ storage.ObjectStorage }{}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h := NewStorageConfigHandler(registry, path)
	if err := h.saveAndReload(&config.StorageConfig{}); !errors.Is(err, config.ErrStorageConfigInvalid) {
		t.Fatalf("invalid config: %v", err)
	}
	update := registry.RawStorageConfig()
	provider := update.Providers["test"]
	provider.Endpoint = "next.invalid"
	update.Providers["test"] = provider
	missing := NewStorageConfigHandler(registry, filepath.Join(t.TempDir(), "missing", "storage.yaml"))
	if err := missing.saveAndReload(update); err == nil || calls != 1 {
		t.Fatalf("failed save must not reload: calls=%d err=%v", calls, err)
	}
	if err := h.saveAndReload(update); err != nil || calls != 2 {
		t.Fatalf("reload did not use the configured factory: calls=%d err=%v", calls, err)
	}
	broken := registry.RawStorageConfig()
	provider.Endpoint = "fail.invalid"
	broken.Providers["test"] = provider
	if err := h.saveAndReload(broken); !errors.Is(err, fail) || registry.RawStorageConfig().Providers["test"].Endpoint != "next.invalid" {
		t.Fatalf("failed reload should preserve the active provider: %v", err)
	}
}
