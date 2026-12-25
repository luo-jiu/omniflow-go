package storage

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"omniflow-go/internal/config"
)

func registryConfig(endpoint string) *config.StorageConfig {
	return &config.StorageConfig{
		DefaultProvider: "test",
		Providers: map[string]config.ProviderConfig{
			"test": {Type: "test", Endpoint: endpoint, Bucket: "files"},
		},
	}
}

func TestRegistryExactSelectionAfterReload(t *testing.T) {
	registry := NewStorageRegistry()
	t.Cleanup(registry.Close)
	factory := func(string, config.ProviderConfig) (ObjectStorage, func(), error) {
		return &struct{ ObjectStorage }{}, nil, nil
	}
	cfg := registryConfig("original.invalid")
	if _, err := registry.Reload(cfg, factory); err != nil {
		t.Fatal(err)
	}
	if store, err := registry.GetExact("test"); err != nil || store == nil {
		t.Fatalf("missing original selection: %v", err)
	}
	replacement := &config.StorageConfig{
		DefaultProvider: "Other",
		Providers: map[string]config.ProviderConfig{
			"Other": {Type: "test", Endpoint: "other.invalid", Bucket: "other"},
		},
	}
	if _, err := registry.Reload(replacement, nil); err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"test", "other"} {
		if _, err := registry.GetExact(alias); !errors.Is(err, ErrProviderUnknown) {
			t.Fatalf("exact lookup accepted %q after reload: %v", alias, err)
		}
		if _, err := registry.Get(alias); err != nil {
			t.Fatalf("legacy lookup rejected %q: %v", alias, err)
		}
	}
}

func TestRegistryReusesSuccessfulFactory(t *testing.T) {
	registry := NewStorageRegistry()
	first := registryConfig("first.invalid")
	second := registryConfig("second.invalid")
	if _, err := registry.Reload(first, nil); err == nil || registry.RawStorageConfig() != nil {
		t.Fatal("uninitialized registry accepted a missing factory")
	}
	calls := 0
	factory := func(string, config.ProviderConfig) (ObjectStorage, func(), error) {
		calls++
		return &struct{ ObjectStorage }{}, nil, nil
	}
	if _, err := registry.Reload(first, factory); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Reload(first, nil); err != nil || calls != 1 {
		t.Fatalf("unchanged provider was not reused: calls=%d err=%v", calls, err)
	}
	fail := errors.New("factory failed")
	if _, err := registry.Reload(second, func(string, config.ProviderConfig) (ObjectStorage, func(), error) {
		return nil, nil, fail
	}); !errors.Is(err, fail) {
		t.Fatalf("factory error lost: %v", err)
	}
	if _, err := registry.Reload(second, nil); err != nil || calls != 2 {
		t.Fatalf("failed reload displaced the working factory: calls=%d err=%v", calls, err)
	}
	registry.Close()
	if _, err := registry.Reload(first, nil); err == nil {
		t.Fatal("closed registry retained the factory")
	}
}

func TestRegistryReloadPublicEndpoint(t *testing.T) {
	registry := NewStorageRegistry()
	t.Cleanup(registry.Close)
	var created []string
	factory := func(_ string, cfg config.ProviderConfig) (ObjectStorage, func(), error) {
		created = append(created, cfg.PublicEndpoint)
		return &struct{ ObjectStorage }{}, nil, nil
	}
	if _, err := registry.Reload(registryConfig("private.invalid"), factory); err != nil {
		t.Fatal(err)
	}
	update := registry.RawStorageConfig()
	provider := update.Providers["test"]
	provider.PublicEndpoint = "public.invalid"
	update.Providers["test"] = provider
	if _, err := registry.Reload(update, nil); err != nil {
		t.Fatal(err)
	}
	if len(created) != 2 || created[1] != provider.PublicEndpoint {
		t.Fatalf("public endpoint change did not rebuild the signing client: %v", created)
	}
	update = registry.RawStorageConfig()
	provider.Label = "renamed"
	update.Providers["test"] = provider
	if _, err := registry.Reload(update, nil); err != nil || len(created) != 2 {
		t.Fatalf("label change should reuse the client: created=%v err=%v", created, err)
	}
}

func TestRegistryReloadCleanup(t *testing.T) {
	registry := NewStorageRegistry()
	t.Cleanup(registry.Close)
	closed := map[string]int{}
	factory := func(alias string, cfg config.ProviderConfig) (ObjectStorage, func(), error) {
		return &struct{ ObjectStorage }{}, func() { closed[alias+":"+cfg.Endpoint]++ }, nil
	}
	first := registryConfig("old.invalid")
	first.Providers["extra"] = first.Providers["test"]
	if _, err := registry.Reload(first, factory); err != nil {
		t.Fatal(err)
	}
	removed, err := registry.Reload(registryConfig("new.invalid"), nil)
	if err != nil || len(removed) != 1 || removed[0] != "extra" {
		t.Fatalf("only deleted aliases should be reported: removed=%v err=%v", removed, err)
	}
	if closed["test:old.invalid"] != 1 || closed["extra:old.invalid"] != 1 || len(closed) != 2 {
		t.Fatalf("replaced and deleted providers must both be released: %v", closed)
	}
	registry.Close()
	registry.Close()
	if closed["test:new.invalid"] != 1 || closed["test:old.invalid"] != 1 || closed["extra:old.invalid"] != 1 {
		t.Fatalf("each provider should close exactly once: %v", closed)
	}
}

func TestRegistryFailedReloadKeepsActiveProviders(t *testing.T) {
	registry := NewStorageRegistry()
	t.Cleanup(registry.Close)
	active := &struct{ ObjectStorage }{}
	var activeClosed, stagedClosed, attempts int
	if _, err := registry.Reload(registryConfig("active.invalid"), func(string, config.ProviderConfig) (ObjectStorage, func(), error) {
		return active, func() { activeClosed++ }, nil
	}); err != nil {
		t.Fatal(err)
	}
	next := registry.RawStorageConfig()
	next.Providers["x"] = next.Providers["test"]
	next.Providers["y"] = next.Providers["test"]
	fail := errors.New("second creation failed")
	_, err := registry.Reload(next, func(string, config.ProviderConfig) (ObjectStorage, func(), error) {
		attempts++
		if attempts == 2 {
			return nil, nil, fail
		}
		return &struct{ ObjectStorage }{}, func() { stagedClosed++ }, nil
	})
	if !errors.Is(err, fail) || stagedClosed != 1 || activeClosed != 0 {
		t.Fatalf("failed reload closed staged=%d active=%d err=%v", stagedClosed, activeClosed, err)
	}
	if got, _, err := registry.Default(); err != nil || got != active || len(registry.RawStorageConfig().Providers) != 1 {
		t.Fatalf("failed reload changed the active registry: %v", err)
	}
	registry.Close()
	if activeClosed != 1 || stagedClosed != 1 {
		t.Fatalf("unexpected cleanup counts: active=%d staged=%d", activeClosed, stagedClosed)
	}
}

func TestRegistryConcurrentReload(t *testing.T) {
	registry := NewStorageRegistry()
	t.Cleanup(registry.Close)
	var live atomic.Int32
	factory := func(string, config.ProviderConfig) (ObjectStorage, func(), error) {
		live.Add(1)
		return &struct{ ObjectStorage }{}, func() { live.Add(-1) }, nil
	}
	if _, err := registry.Reload(registryConfig("first.invalid"), factory); err != nil {
		t.Fatal(err)
	}
	// 模拟文件监听显式传入工厂，同时 HTTP 复用当前工厂。
	var wg sync.WaitGroup
	for _, f := range []ProviderFactory{factory, nil} {
		wg.Go(func() {
			for i := range 20 {
				cfg := registryConfig([]string{"first.invalid", "second.invalid"}[i%2])
				if _, err := registry.Reload(cfg, f); err != nil {
					t.Error(err)
					return
				}
				if store, _, err := registry.Default(); err != nil || store == nil {
					t.Errorf("default provider unavailable during reload: %v", err)
					return
				}
			}
		})
	}
	wg.Wait()
	if got := live.Load(); got != 1 {
		t.Fatalf("expected only the active provider to remain, got %d", got)
	}
}
