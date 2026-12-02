package usecase

import (
	"testing"

	"omniflow-go/internal/config"
	domainnode "omniflow-go/internal/domain/node"
	"omniflow-go/internal/storage"
)

func TestNodePropertiesDistinguishRecordedAndConfiguredBuckets(t *testing.T) {
	registry := storage.NewStorageRegistry()
	_, err := registry.Reload(&config.StorageConfig{
		DefaultProvider: "local",
		Providers: map[string]config.ProviderConfig{
			"local": {Type: "MINIO", Endpoint: "localhost", Bucket: "current"},
		},
	}, func(string, config.ProviderConfig) (storage.ObjectStorage, func(), error) {
		return &contentTestStorage{}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	u := &NodeUseCase{registry: registry}
	for _, tc := range []struct {
		provider, recorded, displayed string
		inferred                      bool
	}{
		{"local", "original", "original", false},
		{"local", "current", "current", false},
		{"local", "", "current", true},
		{"removed", "", "", false},
		{"", "", "", false},
	} {
		node := u.enrichStorageMetadata(domainnode.Node{StorageProvider: tc.provider, StorageBucket: tc.recorded})
		if node.StorageBucket != tc.displayed || node.StorageBucketInferred != tc.inferred {
			t.Errorf("provider=%q bucket=%q: got %q, inferred=%t", tc.provider, tc.recorded, node.StorageBucket, node.StorageBucketInferred)
		}
	}
}
