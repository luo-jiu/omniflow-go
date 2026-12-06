package usecase

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"testing"
	"time"
)

func TestMigrationProgressBeforeSingleObjectCommit(t *testing.T) {
	const fileSize = 12
	var deltas []int64
	r := newMigrationProgressReader(bytes.NewReader(make([]byte, fileSize)), fileSize, func(delta int64) error {
		deltas = append(deltas, delta)
		return nil
	})
	buf := make([]byte, 3)
	for i := 0; i < 4; i++ {
		if i == 2 {
			r.lastReport = time.Now().Add(-migrationProgressInterval)
		}
		if n, err := r.Read(buf); err != nil || n != len(buf) {
			t.Fatalf("read %d: %d, %v", i, n, err)
		}
	}
	if !slices.Equal(deltas, []int64{6}) {
		t.Fatalf("expected one intermediate update for a single file, got %v", deltas)
	}
	r.lastReport = time.Now().Add(-migrationProgressInterval)
	if _, err := r.Read(buf); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if !slices.Equal(deltas, []int64{6, 5}) || fileSize-r.reported != 1 {
		t.Fatalf("tail reserved for the commit: reported %d, deltas %v", r.reported, deltas)
	}
}

func TestMigrationProgressStopsAfterRejectedUpdate(t *testing.T) {
	canceled := errors.New("task canceled")
	calls := 0
	r := newMigrationProgressReader(bytes.NewReader(make([]byte, 12)), 12, func(delta int64) error {
		calls++
		return canceled
	})
	buf := make([]byte, 3)
	if _, err := r.Read(buf); err != nil {
		t.Fatal(err)
	}
	r.lastReport = time.Now().Add(-migrationProgressInterval)
	for range 2 {
		if n, err := r.Read(buf); n != 0 || !errors.Is(err, canceled) {
			t.Fatalf("read after cancellation: %d, %v", n, err)
		}
	}
	if calls != 1 || r.reported != 0 || r.read != 3 {
		t.Fatalf("rejected delta unexpectedly retried: calls=%d, reported=%d, read=%d", calls, r.reported, r.read)
	}
}

func TestMigrationProgressCapsAtPlannedSize(t *testing.T) {
	for _, planned := range []int64{0, 1, 5} {
		var reported int64
		r := newMigrationProgressReader(bytes.NewReader(make([]byte, 9)), planned, func(delta int64) error {
			reported += delta
			return nil
		})
		buf := make([]byte, 2)
		for {
			r.lastReport = time.Now().Add(-migrationProgressInterval)
			if _, err := r.Read(buf); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				t.Fatal(err)
			}
		}
		if reported != max(planned-1, 0) {
			t.Fatalf("planned %d bytes, reported %d", planned, reported)
		}
	}
}
