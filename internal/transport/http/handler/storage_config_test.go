package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniflow-go/internal/config"
	"omniflow-go/internal/storage"

	"github.com/gin-gonic/gin"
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

func TestStorageConfigUpdateProvider(t *testing.T) {
	original := config.ProviderConfig{
		Type: "minio", Endpoint: "origin.invalid", PublicEndpoint: "public.invalid",
		UseSSL: true, Bucket: "files", Region: "east", Label: "old",
		AccessKey: "old-id", SecretKey: "old-value",
	}
	other, anonymous, partial, untrimmed := original, original, original, original
	other.AccessKey, other.SecretKey = "other-id", "other-value"
	anonymous.AccessKey, anonymous.SecretKey = "", ""
	partial.SecretKey = ""
	untrimmed.Bucket = " files "

	for _, tc := range []struct {
		name           string
		before         config.ProviderConfig
		fields         map[string]any
		access, secret string
	}{
		{"rename", original, map[string]any{"accessKey": "", "secretKey": ""}, original.AccessKey, original.SecretKey},
		{"omitted", original, nil, original.AccessKey, original.SecretKey},
		{"null", original, map[string]any{"accessKey": nil, "secretKey": nil}, original.AccessKey, original.SecretKey},
		{"whitespace", original, map[string]any{"endpoint": " origin.invalid ", "accessKey": " \t", "secretKey": " "}, original.AccessKey, original.SecretKey},
		{"access only", original, map[string]any{"accessKey": " new-id ", "secretKey": ""}, "new-id", original.SecretKey},
		{"secret only", original, map[string]any{"secretKey": " new-value "}, original.AccessKey, "new-value"},
		{"both", original, map[string]any{"accessKey": " new-id ", "secretKey": " new-value "}, "new-id", "new-value"},
		{"anonymous", anonymous, nil, "", ""},
		{"complete partial", partial, map[string]any{"secretKey": "new-value"}, original.AccessKey, "new-value"},
		{"keep partial", partial, nil, original.AccessKey, ""},
		{"untrimmed original", untrimmed, nil, "", ""},
		{"type", original, map[string]any{"type": "MINIO"}, "", ""},
		{"endpoint", original, map[string]any{"endpoint": "next.invalid"}, "", ""},
		{"public endpoint", original, map[string]any{"publicEndpoint": ""}, "", ""},
		{"TLS", original, map[string]any{"useSSL": false}, "", ""},
		{"bucket", original, map[string]any{"bucket": "new"}, "", ""},
		{"region", original, map[string]any{"region": "west"}, "", ""},
		{"new target partial", original, map[string]any{"bucket": "new", "secretKey": " new-value "}, "", "new-value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "storage.yaml")
			registry := storage.NewStorageRegistry()
			t.Cleanup(registry.Close)
			initial := &config.StorageConfig{
				DefaultProvider: "other",
				Providers:       map[string]config.ProviderConfig{"test": tc.before, "other": other},
			}
			_, err := registry.Reload(initial, func(_ string, _ config.ProviderConfig) (storage.ObjectStorage, func(), error) {
				return &struct{ storage.ObjectStorage }{}, nil, nil
			})
			if err != nil {
				t.Fatal("fixture reload failed")
			}
			h := NewStorageConfigHandler(registry, path)
			router := gin.New()
			router.PUT("/providers/:alias", h.UpdateProvider)
			router.GET("/providers", h.ListProviders)
			fields := map[string]any{
				"type": original.Type, "endpoint": original.Endpoint, "publicEndpoint": original.PublicEndpoint,
				"useSSL": original.UseSSL, "bucket": original.Bucket, "region": original.Region, "label": " new ",
			}
			maps.Copy(fields, tc.fields)
			body, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/providers/test", bytes.NewReader(body)))
			if w.Code != http.StatusOK {
				t.Fatalf("update status %d", w.Code)
			}
			saved, err := config.LoadStorageConfig(path)
			if err != nil || !maps.Equal(saved.Providers, registry.RawStorageConfig().Providers) ||
				saved.DefaultProvider != "other" || saved.Providers["other"] != other {
				t.Fatal("saved and active providers must agree without changing the other alias")
			}
			got := saved.Providers["test"]
			if got.Label != "new" || got.AccessKey != tc.access || got.SecretKey != tc.secret {
				t.Fatalf("mismatch: label=%t access=%t secret=%t", got.Label != "new", got.AccessKey != tc.access, got.SecretKey != tc.secret)
			}
			w = httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/providers", nil))
			var list struct {
				Data struct{ Providers []providerResponse }
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Data.Providers) != 2 {
				t.Fatal("could not read back provider list")
			}
			masked := saved.MaskSecrets()
			for _, p := range list.Data.Providers {
				raw := saved.Providers[p.Alias]
				if p != toProviderResponse(p.Alias, masked.Providers[p.Alias]) ||
					p.AccessKey == raw.AccessKey || p.SecretKey == raw.SecretKey {
					t.Fatal("listed provider must use masked credentials")
				}
				delete(masked.Providers, p.Alias)
			}
		})
	}
}

func TestStorageConfigUpdateProviderFailures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "storage.yaml")
	registry := storage.NewStorageRegistry()
	t.Cleanup(registry.Close)
	before := config.ProviderConfig{Type: "test", Endpoint: "a.invalid", Bucket: "files", AccessKey: "old-id", SecretKey: "old-value"}
	initial := &config.StorageConfig{DefaultProvider: "test", Providers: map[string]config.ProviderConfig{"test": before}}
	_, err := registry.Reload(initial, func(_ string, p config.ProviderConfig) (storage.ObjectStorage, func(), error) {
		if p != before {
			return nil, nil, errors.New("provider unavailable")
		}
		return &struct{ storage.ObjectStorage }{}, nil, nil
	})
	if err != nil {
		t.Fatal("fixture reload failed")
	}
	router := gin.New()
	router.PUT("/providers/:alias", NewStorageConfigHandler(registry, path).UpdateProvider)
	put := func(alias, body string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/providers/"+alias, strings.NewReader(body)))
		if w.Code != status || registry.RawStorageConfig().Providers["test"] != before {
			t.Fatalf("expected status %d and unchanged active provider, got status %d", status, w.Code)
		}
	}
	const update = `{"type":"test","endpoint":"a.invalid","bucket":"files","accessKey":"new-id","secretKey":""}`
	put("test", `{"type":"test"}`, http.StatusBadRequest)
	put("missing", update, http.StatusNotFound)
	put("TEST", update, http.StatusNotFound)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected requests must not save a config")
	}

	// 保持先落盘再重载。工厂失败后文件已更新，运行实例仍用旧值。
	put("test", update, http.StatusInternalServerError)
	saved, err := config.LoadStorageConfig(path)
	want := before
	want.AccessKey = "new-id"
	if err != nil || saved.Providers["test"] != want {
		t.Fatal("saved configuration must include the retained field even on reload failure")
	}
}
