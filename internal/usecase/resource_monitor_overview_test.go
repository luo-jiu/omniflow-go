package usecase

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	"omniflow-go/internal/config"
	domain "omniflow-go/internal/domain/resourcemonitor"
	"omniflow-go/internal/storage"
)

type countedOverviewProbe struct {
	fakeObjectStorage
	calls *atomic.Int32
}

func (p countedOverviewProbe) Probe(ctx context.Context) error {
	p.calls.Add(1)
	return p.fakeObjectStorage.Probe(ctx)
}

func TestLibraryOverviewCountsVisibleImpactAndOnlyProbesUsedBuckets(t *testing.T) {
	configs := map[string]config.ProviderConfig{}
	counts := map[string]*atomic.Int32{}
	for _, alias := range []string{"home", "travel", "unused"} {
		configs[alias] = config.ProviderConfig{Type: "MINIO", Bucket: "media", Endpoint: "storage.invalid"}
		counts[alias] = &atomic.Int32{}
	}
	registry := storage.NewStorageRegistry()
	_, err := registry.Reload(&config.StorageConfig{DefaultProvider: "home", Providers: configs},
		func(alias string, cfg config.ProviderConfig) (storage.ObjectStorage, func(), error) {
			store := fakeObjectStorage{bucket: cfg.Bucket}
			if alias == "travel" {
				store.err = errors.New("unreachable")
			}
			return countedOverviewProbe{store, counts[alias]}, func() {}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	repo := &fakeResourceMonitorRepository{rows: []domain.StorageDistributionRow{
		{Provider: "home", Bucket: "media", PhysicalBytes: 30, VisibleFileRefCount: 2, FileRefCount: 3},
		{Provider: "travel", Bucket: "media", PhysicalBytes: 50, VisibleFileRefCount: 4, FileRefCount: 6},
		{Provider: "travel", Bucket: "old", PhysicalBytes: 20, VisibleFileRefCount: 5, FileRefCount: 5},
	}}
	uc := NewResourceMonitorUseCase(repo, nil, registry)
	got, err := uc.LibraryOverview(context.Background(), actor.Actor{ID: "88", Kind: actor.KindUser}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.LibraryID != 3 || repo.gotLibrary != 3 || got.GeneratedAt.IsZero() || repo.got != 88 ||
		got.PhysicalBytes != 100 || got.FileCount != 11 || got.UnreachableFileCount != 4 || got.UnknownFileCount != 5 {
		t.Fatalf("unexpected overview: %+v", got)
	}
	if len(got.Buckets) != 3 || got.Buckets[0].Percent != 50 || got.Buckets[0].Status != domain.ProbeStatusError ||
		got.Buckets[1].Status != domain.ProbeStatusOK || got.Buckets[2].Status != domain.ProbeStatusUnknown {
		t.Fatal(got.Buckets)
	}
	if counts["home"].Load() != 1 || counts["travel"].Load() != 1 || counts["unused"].Load() != 0 {
		t.Fatal("incorrect probe scope")
	}
}

type overviewAccessError struct{ err error }

func (a overviewAccessError) Authorize(context.Context, actor.Actor, authz.Resource, authz.Action) error {
	return a.err
}

func TestLibraryOverviewRequiresAuthorizedSingleScope(t *testing.T) {
	for _, denied := range []error{authz.ErrLibraryLocked, authz.ErrPermissionDenied} {
		repo := &fakeResourceMonitorRepository{}
		uc := NewResourceMonitorUseCaseWithAuthorizer(repo, nil, nil, overviewAccessError{denied})
		user := actor.Actor{Kind: actor.KindUser, ID: "42"}
		if _, err := uc.LibraryOverview(context.Background(), user, 3); !errors.Is(err, denied) || repo.gotLibrary != 0 {
			t.Fatal(err)
		}
		if _, err := uc.LibraryOverview(context.Background(), user, 0); !errors.Is(err, ErrInvalidArgument) {
			t.Fatal(err)
		}
	}
}

func TestLibraryOverviewDoesNotPresentStatisticsErrorsAsEmpty(t *testing.T) {
	uc := NewResourceMonitorUseCase(&fakeResourceMonitorRepository{err: errors.New("read failed")}, nil, nil)
	if _, err := uc.LibraryOverview(context.Background(), actor.Actor{Kind: actor.KindUser, ID: "42"}, 4); err == nil {
		t.Fatal("expected statistics error")
	}
}
