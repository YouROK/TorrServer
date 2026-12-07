package manualcache

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

func TestEvictionSkipsPieceWithOpenHandle(t *testing.T) {
	path := t.TempDir()
	s := openTestStore(t, path, 8)
	hash := metainfo.HashBytes([]byte(t.Name()))
	d, err := s.Begin(hash, map[int]int64{0: 4, 1: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 0, "held")
	publishTestPiece(t, d, 1, "cold")
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(path, directory, (pieceKey{hash, 0}).filename(completeSuffix))
	held, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	d, err = s.Begin(hash, map[int]int64{2: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 2, "next")
	if s.Has(hash, 1, 4) || !s.Has(hash, 0, 4) || !s.Has(hash, 2, 4) {
		t.Fatal("eviction did not skip the least recently used piece held open without delete sharing")
	}
}

func TestDamagedPieceIsUnavailableWhenDeletionIsBlocked(t *testing.T) {
	path := t.TempDir()
	s := openTestStore(t, path, 4)
	hash := metainfo.HashBytes([]byte(t.Name()))
	d, err := s.Begin(hash, map[int]int64{0: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 0, "data")
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(path, directory, (pieceKey{hash, 0}).filename(completeSuffix))
	held, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	if err := os.Truncate(name, 3); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ReadPieceAt(hash, 0, 4, make([]byte, 4), 0); n != 0 || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read a damaged piece: %d bytes, %v", n, err)
	}
	cached, pieces, used, _, _ := s.SnapshotWithUsage(hash, 1, 4, 4)
	if cached != 0 || len(pieces) != 0 || used != 4 {
		t.Fatalf("damaged piece still advertised or its reservation was released: cached %d (%v), used %d", cached, pieces, used)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear(hash); err != nil {
		t.Fatal(err)
	}
	if used, _, _ := s.Usage(); used != 0 {
		t.Fatalf("clearing the damaged piece left %d bytes accounted for", used)
	}
}

func TestBlockedInvalidationSurvivesReopen(t *testing.T) {
	path := t.TempDir()
	s := openTestStore(t, path, 4)
	hash := metainfo.HashBytes([]byte(t.Name()))
	d, err := s.Begin(hash, map[int]int64{0: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 0, "data")
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	key := pieceKey{hash, 0}
	name := filepath.Join(path, directory, key.filename(completeSuffix))
	marker := filepath.Join(path, directory, key.filename(invalidSuffix))
	held, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	if invalidated, err := s.Invalidate(hash, 0); !invalidated || err == nil {
		t.Fatalf("invalidation should only remove the locked piece from completion: %t, %v", invalidated, err)
	}
	if err := s.Close(); err == nil {
		t.Fatal("close removed a locked piece")
	}
	s = openTestStore(t, path, 4)
	if n, err := s.ReadPieceAt(hash, 0, 4, make([]byte, 4), 0); n != 0 || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restart returned %d bytes from a piece that failed verification: %v", n, err)
	}
	cached, pieces, used, _, _ := s.SnapshotWithUsage(hash, 1, 4, 4)
	if cached != 0 || len(pieces) != 0 || used != 4 {
		t.Fatalf("restart miscounted a locked invalid piece: cached %d (%v), used %d", cached, pieces, used)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	d, err = s.Begin(hash, map[int]int64{0: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 0, "good")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid marker remained after successful replacement: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path, 4)
	got := make([]byte, 4)
	if n, err := s.ReadPieceAt(hash, 0, 4, got, 0); n != 4 || err != nil || string(got) != "good" {
		t.Fatalf("restart did not recover the verified replacement: %d bytes (%q), %v", n, got, err)
	}
}
