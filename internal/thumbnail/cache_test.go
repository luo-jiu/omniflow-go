package thumbnail

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestCacheSharesGenerationAcrossCanceledWaiters(t *testing.T) {
	cache := NewCache()
	key := Key{LibraryID: 3, NodeID: 9, StorageKey: "version-one"}
	var calls atomic.Int32
	started := make(chan struct{})
	finish := make(chan struct{})
	generate := func(ctx context.Context) (Rendition, error) {
		if calls.Add(1) != 1 {
			return Rendition{}, errors.New("duplicate generation")
		}
		close(started)
		select {
		case <-ctx.Done():
			return Rendition{}, ctx.Err()
		case <-finish:
			return Rendition{Bytes: []byte("image"), ContentType: "image/jpeg"}, nil
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan error, 1)
	go func() {
		_, err := cache.Get(ctx, key, generate)
		first <- err
	}()
	<-started
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter returned %v", err)
	}
	close(finish)
	for i := 0; i < 2; i++ {
		image, err := cache.Get(context.Background(), key, generate)
		if err != nil || string(image.Bytes) != "image" || image.ContentType != "image/jpeg" {
			t.Fatalf("cache.Get returned %+v, %v", image, err)
		}
	}
	if count := calls.Load(); count != 1 {
		t.Fatalf("generated %d times, want 1", count)
	}
}

func TestCacheEvictsLeastRecentlyUsedImageByBytes(t *testing.T) {
	cache := NewCache()
	image := Rendition{Bytes: make([]byte, cacheByteLimit/3+1)}
	first := Key{LibraryID: 3, NodeID: 1, StorageKey: "one"}
	second := Key{LibraryID: 3, NodeID: 2, StorageKey: "two"}
	third := Key{LibraryID: 3, NodeID: 3, StorageKey: "three"}
	cache.insert(first, image)
	cache.insert(second, image)
	if _, err := cache.Get(context.Background(), first, nil); err != nil {
		t.Fatal(err)
	}
	cache.insert(third, image)
	if cache.entries[first] == nil || cache.entries[second] != nil || cache.entries[third] == nil {
		t.Fatalf("unexpected eviction, cached images: %d", len(cache.entries))
	}
}

func TestCacheCanRetryGenerationFailure(t *testing.T) {
	cache := NewCache()
	key := Key{LibraryID: 3, NodeID: 9, StorageKey: "version-one"}
	ctx := context.Background()
	_, err := cache.Get(ctx, key, func(context.Context) (Rendition, error) {
		panic("decoder failure")
	})
	if !errors.Is(err, errGenerationFailed) {
		t.Fatalf("panic returned %v", err)
	}
	got, err := cache.Get(ctx, key, func(context.Context) (Rendition, error) {
		return Rendition{Bytes: []byte("recovered")}, nil
	})
	if err != nil || string(got.Bytes) != "recovered" {
		t.Fatalf("retry returned %+v, %v", got, err)
	}
}
