package manualcache

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

func TestManualCachePublishesAndReopensVerifiedPieces(t *testing.T) {
	path := t.TempDir()
	s := openTestStore(t, path, 8)
	hash := metainfo.HashBytes([]byte("test"))
	d, err := s.Begin(hash, map[int]int64{0: 4, 1: 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Begin(hash, map[int]int64{0: 4}); !errors.Is(err, ErrBusy) {
		t.Fatalf("second job returned %v", err)
	}
	info := &metainfo.Info{PieceLength: 4, Length: 12, Pieces: make([]byte, 3*metainfo.HashSize)}
	storage, err := d.OpenTorrent(info, hash)
	if err != nil {
		t.Fatal(err)
	}
	first := storage.Piece(info.Piece(0))
	if _, err := first.WriteAt([]byte("ab"), 0); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 4)
	if _, err := s.ReadAt(hash, 0, got, 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged piece was visible through completed storage: %v", err)
	}
	if err := first.MarkComplete(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("partial piece was accepted: %v", err)
	}
	if _, err := first.WriteAt([]byte("cd"), 2); err != nil {
		t.Fatal(err)
	}
	if err := first.MarkComplete(); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.Piece(info.Piece(1)).WriteAt([]byte("x"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.Piece(info.Piece(2)).WriteAt([]byte("x"), 0); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("unselected piece could be written: %v", err)
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	if s.reserved != 0 {
		t.Fatalf("ended download still has a reservation of %d bytes", s.reserved)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path, 8)
	if n, err := s.ReadAt(hash, 0, got, 0); err != nil || n != 4 || string(got) != "abcd" {
		t.Fatalf("reopened store returned %d bytes %q, %v", n, got, err)
	}
	if got := s.CachedBytes(hash); got != 4 {
		t.Fatalf("reopened store counted %d bytes", got)
	}
	if _, err := s.ReadAt(hash, 1, got, 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete piece remained after reopen: %v", err)
	}
}

func TestManualCacheKeepsPlannedPiecesWhenEvicting(t *testing.T) {
	s := openTestStore(t, t.TempDir(), 8)
	hash := metainfo.HashBytes([]byte("test"))
	d, err := s.Begin(hash, map[int]int64{0: 4, 1: 4})
	if err != nil {
		t.Fatal(err)
	}
	for index := range 2 {
		publishTestPiece(t, d, index, "abcd")
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	d, err = s.Begin(hash, map[int]int64{0: 4, 2: 4})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 4)
	if _, err := s.ReadAt(hash, 1, got, 0); err != nil {
		t.Fatalf("starting a download evicted data before the first write: %v", err)
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	if got := s.CachedBytes(hash); got != 8 {
		t.Fatalf("canceling before the first piece write left %d cached bytes", got)
	}
	d, err = s.Begin(hash, map[int]int64{0: 4, 2: 4})
	if err != nil {
		t.Fatal(err)
	}
	next := &piece{download: d, key: pieceKey{hash, 2}, length: 4}
	if _, err := next.WriteAt([]byte("w"), 0); err != nil {
		t.Fatal(err)
	}
	if s.used != 4 || s.reserved != 4 {
		t.Fatalf("first byte should reserve a whole piece: completed=%d, reserved=%d", s.used, s.reserved)
	}
	if _, err = s.ReadAt(hash, 0, got, 0); err != nil {
		t.Fatalf("selected cached piece was evicted: %v", err)
	}
	if _, err := s.ReadAt(hash, 1, got, 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unselected piece was retained: %v", err)
	}
	if _, err := next.WriteAt([]byte("xyz"), 1); err != nil {
		t.Fatal(err)
	}
	if err := next.MarkComplete(); err != nil {
		t.Fatal(err)
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	if s.reserved != 0 {
		t.Fatalf("published piece still has a reservation of %d bytes", s.reserved)
	}
	if got := s.CachedBytes(hash); got != 8 {
		t.Fatalf("reserved job used %d bytes instead of 8", got)
	}
	if _, err := s.Begin(hash, map[int]int64{0: 9}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("oversized individual piece returned %v", err)
	}
}

func TestManualCacheSharesBudgetAcrossTorrents(t *testing.T) {
	s := openTestStore(t, t.TempDir(), 8)
	first := metainfo.HashBytes([]byte("first"))
	second := metainfo.HashBytes([]byte("second"))
	for _, hash := range []metainfo.Hash{first, second} {
		d, err := s.Begin(hash, map[int]int64{0: 4})
		if err != nil {
			t.Fatal(err)
		}
		publishTestPiece(t, d, 0, "abcd")
		if err := d.End(); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := s.CachedBytes(first), s.CachedBytes(second); a != 4 || b != 4 {
		t.Fatalf("two torrents that fit together should coexist, got %d and %d bytes", a, b)
	}
	d, err := s.Begin(second, map[int]int64{0: 4, 1: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 1, "efgh")
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	if a, b := s.CachedBytes(first), s.CachedBytes(second); a != 0 || b != 8 {
		t.Fatalf("the current plan should evict old pieces across torrents, got %d and %d bytes", a, b)
	}
}

func TestOversizedSelectionUsesRollingLRUAndReportsEviction(t *testing.T) {
	s := openTestStore(t, t.TempDir(), 8)
	hash := metainfo.HashBytes([]byte(t.Name()))
	d, err := s.Begin(hash, map[int]int64{0: 4, 1: 4, 2: 4, 3: 4})
	if err != nil {
		t.Fatal(err)
	}
	var removed []int
	s.SetCompletionListener(func(_ metainfo.Hash, index int) { removed = append(removed, index) })
	publishTestPiece(t, d, 0, "aaaa")
	publishTestPiece(t, d, 1, "bbbb")
	// Give older entries distinct timestamps even on filesystems and clocks
	// whose timestamp resolution is coarser than this small test.
	for index := range 2 {
		key := pieceKey{hash, index}
		cached := s.entries[key]
		cached.accessed = time.Unix(int64(index), 0)
		s.entries[key] = cached
	}
	if _, err := s.ReadAt(hash, 0, make([]byte, 4), 0); err != nil {
		t.Fatal(err)
	}
	// Accessing piece zero makes piece one the least recently used entry.
	publishTestPiece(t, d, 2, "cccc")
	if !s.Has(hash, 0, 4) || s.Has(hash, 1, 4) || !s.Has(hash, 2, 4) {
		t.Fatal("rolling download did not evict the least recently read piece")
	}
	publishTestPiece(t, d, 3, "dddd")
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	if s.Has(hash, 0, 4) || !s.Has(hash, 2, 4) || !s.Has(hash, 3, 4) {
		t.Fatal("oversized download did not retain its last two verified pieces")
	}
	if len(removed) != 2 || removed[0] != 1 || removed[1] != 0 {
		t.Fatalf("rolling eviction failed to publish native completion changes: %v", removed)
	}
	if used, capacity, evicted := s.Usage(); used != 8 || capacity != 8 || evicted != 8 {
		t.Fatalf("usage = %d / %d, evicted %d; want 8 / 8, evicted 8", used, capacity, evicted)
	}
	if err := s.Clear(hash); err != nil {
		t.Fatal(err)
	}
	if used, _, evicted := s.Usage(); used != 0 || evicted != 8 {
		t.Fatalf("explicit clear changed eviction statistics: used %d, evicted %d", used, evicted)
	}
}

func TestUsageCountsOnlyVerifiedBytes(t *testing.T) {
	s := openTestStore(t, t.TempDir(), 4)
	hash := metainfo.HashBytes([]byte(t.Name()))
	d, err := s.Begin(hash, map[int]int64{0: 4})
	if err != nil {
		t.Fatal(err)
	}
	p := &piece{download: d, key: pieceKey{hash, 0}, length: 4}
	if _, err := p.WriteAt([]byte("data"), 0); err != nil {
		t.Fatal(err)
	}
	if used, capacity, evicted := s.Usage(); used != 0 || capacity != 4 || evicted != 0 || s.reserved != 4 {
		t.Fatalf("unverified data appeared in usage: used %d, capacity %d, evicted %d, reserved %d", used, capacity, evicted, s.reserved)
	}
	if err := p.MarkComplete(); err != nil {
		t.Fatal(err)
	}
	if used, _, _ := s.Usage(); used != 4 || s.reserved != 0 {
		t.Fatalf("verified data was not counted: used %d, reserved %d", used, s.reserved)
	}
	if _, err := s.Invalidate(hash, 0); err != nil {
		t.Fatal(err)
	}
	if used, _, evicted := s.Usage(); used != 0 || evicted != 0 {
		t.Fatalf("invalidation was counted as capacity eviction: used %d, evicted %d", used, evicted)
	}
}

func TestReopenWithSmallerLimitEvictsOldCompletedPieces(t *testing.T) {
	path := t.TempDir()
	s := openTestStore(t, path, 12)
	hash := metainfo.HashBytes([]byte(t.Name()))
	d, err := s.Begin(hash, map[int]int64{0: 4, 1: 4, 2: 4})
	if err != nil {
		t.Fatal(err)
	}
	for index := range 3 {
		publishTestPiece(t, d, index, "data")
		name := filepath.Join(path, directory, (pieceKey{hash, index}).filename(completeSuffix))
		stamp := time.Unix(1_700_000_000+int64(index), 0)
		if err := os.Chtimes(name, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path, 4)
	if s.Has(hash, 0, 4) || s.Has(hash, 1, 4) || !s.Has(hash, 2, 4) {
		t.Fatal("reopening with a reduced limit failed to retain only the newest piece")
	}
	if used, capacity, evicted := s.Usage(); used != 4 || capacity != 4 || evicted != 8 {
		t.Fatalf("usage after reducing the limit = %d / %d, evicted %d", used, capacity, evicted)
	}
}

func TestReopenWithSmallerLimitKeepsRecentlyReadPiece(t *testing.T) {
	path := t.TempDir()
	s := openTestStore(t, path, 8)
	hash := metainfo.HashBytes([]byte(t.Name()))
	d, err := s.Begin(hash, map[int]int64{0: 4, 1: 4})
	if err != nil {
		t.Fatal(err)
	}
	for index := range 2 {
		publishTestPiece(t, d, index, "data")
		name := filepath.Join(path, directory, (pieceKey{hash, index}).filename(completeSuffix))
		stamp := time.Unix(1_700_000_000+int64(index), 0)
		if err := os.Chtimes(name, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadPieceAt(hash, 0, 4, make([]byte, 4), 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path, 4)
	if !s.Has(hash, 0, 4) || s.Has(hash, 1, 4) {
		t.Fatal("reducing the limit after playback evicted the most recently read piece")
	}
}

func TestReplaceWrongSizedPieceWithoutEvictingValidPiece(t *testing.T) {
	s := openTestStore(t, t.TempDir(), 8)
	hash := metainfo.HashBytes([]byte(t.Name()))
	d, err := s.Begin(hash, map[int]int64{0: 3, 1: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 1, "cold")
	publishTestPiece(t, d, 0, "bad")
	if err := d.End(); err != nil {
		t.Fatal(err)
	}

	got := make([]byte, 4)
	if n, err := s.ReadPieceAt(hash, 0, 4, got, 0); n != 0 || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read returned %d bytes from a wrong-sized piece: %v", n, err)
	}
	d, err = s.Begin(hash, map[int]int64{0: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 0, "good")
	if n, err := s.ReadPieceAt(hash, 0, 4, got, 0); n != 4 || err != nil || string(got) != "good" {
		t.Fatalf("read returned %d bytes from the replaced piece (%q): %v", n, got, err)
	}
	cached, pieces, used, capacity, evicted := s.SnapshotWithUsage(hash, 2, 4, 4)
	if cached != 8 || len(pieces) != 2 || used != 8 || capacity != 8 || evicted != 0 {
		t.Fatalf("replacement lost unrelated data: cached %d (%v), used %d / %d, evicted %d", cached, pieces, used, capacity, evicted)
	}
}

func TestManualCacheClearTargetsOnlyOneTorrent(t *testing.T) {
	path := t.TempDir()
	s := openTestStore(t, path, 16)
	first := metainfo.HashBytes([]byte("first"))
	second := metainfo.HashBytes([]byte("second"))
	d, err := s.Begin(first, map[int]int64{0: 4, 1: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 0, "abcd")
	publishTestPiece(t, d, 1, "efgh")
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	d, err = s.Begin(second, map[int]int64{0: 4, 1: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 0, "ijkl")
	staged := &piece{download: d, key: pieceKey{second, 1}, length: 4}
	if _, err := staged.WriteAt([]byte("m"), 0); err != nil {
		t.Fatal(err)
	}

	unrelated := filepath.Join(path, directory, (pieceKey{first, 1}).filename(completeSuffix))
	if err := os.Remove(unrelated); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(unrelated, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear(second); !errors.Is(err, ErrBusy) {
		t.Fatalf("clear during a matching download returned %v", err)
	}
	if err := s.Clear(first); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear(first); err != nil {
		t.Fatalf("clearing again returned %v", err)
	}
	if n := s.CachedBytes(first); n != 0 {
		t.Fatalf("cleared torrent still accounts for %d bytes", n)
	}
	if n := s.CachedBytes(second); n != 4 || s.reserved != 4 {
		t.Fatalf("other torrent changed: completed=%d, reserved=%d", n, s.reserved)
	}
	name := filepath.Join(path, directory, (pieceKey{first, 0}).filename(completeSuffix))
	if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("completed piece remained after clear: %v", err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("unrelated directory changed: %v", err)
	}
}

func TestManualCacheClearRetriesFailedStagingCleanup(t *testing.T) {
	path := t.TempDir()
	s := openTestStore(t, path, 8)
	hash := metainfo.HashBytes([]byte("retry"))
	d, err := s.Begin(hash, map[int]int64{0: 4, 1: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 0, "abcd")
	staged := &piece{download: d, key: pieceKey{hash, 1}, length: 4}
	if _, err := staged.WriteAt([]byte("e"), 0); err != nil {
		t.Fatal(err)
	}
	if err := s.root.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.End(); err == nil {
		t.Fatal("ending the download succeeded with a closed filesystem handle")
	}
	if s.reserved != 4 {
		t.Fatalf("failed cleanup released the staged reservation: %d", s.reserved)
	}
	root, err := os.OpenRoot(filepath.Join(path, directory))
	if err != nil {
		t.Fatal(err)
	}
	s.root = root
	if err := s.Clear(hash); err != nil {
		t.Fatalf("clearing after the filesystem recovered: %v", err)
	}
	if cached := s.CachedBytes(hash); cached != 0 || s.reserved != 0 || s.active != nil {
		t.Fatalf("clear left cached=%d, reserved=%d, active=%t", cached, s.reserved, s.active != nil)
	}
	name := filepath.Join(path, directory, staged.key.filename(stagingSuffix))
	if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged piece remained after recovery: %v", err)
	}
}

func TestManualCacheCompletionListener(t *testing.T) {
	path := t.TempDir()
	s := openTestStore(t, path, 4)
	first, second := metainfo.HashBytes([]byte("first")), metainfo.HashBytes([]byte("second"))
	var removed []pieceKey
	s.SetCompletionListener(func(hash metainfo.Hash, index int) {
		removed = append(removed, pieceKey{hash, index})
	})
	for _, hash := range []metainfo.Hash{first, second} {
		d, err := s.Begin(hash, map[int]int64{0: 4})
		if err != nil {
			t.Fatal(err)
		}
		if s.Has(hash, 0, 4) {
			t.Fatal("an incomplete piece was reported as verified")
		}
		publishTestPiece(t, d, 0, "abcd")
		if err := d.End(); err != nil {
			t.Fatal(err)
		}
		if !s.Has(hash, 0, 4) || s.Has(hash, 0, 3) || !s.Has(hash, 0, 4) {
			t.Fatal("Has must match the published length without removing the entry")
		}
	}
	if s.Has(first, 0, 4) || len(removed) != 1 || removed[0] != (pieceKey{first, 0}) {
		t.Fatalf("eviction notifications: %v", removed)
	}
	if err := s.Clear(second); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear(second); err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 || removed[1] != (pieceKey{second, 0}) {
		t.Fatalf("clear notifications: %v", removed)
	}

	for _, damage := range []struct {
		operation func(string) error
		useHas    bool
	}{
		{os.Remove, true},
		{func(path string) error { return os.Truncate(path, 3) }, false},
	} {
		d, err := s.Begin(second, map[int]int64{1: 4})
		if err != nil {
			t.Fatal(err)
		}
		publishTestPiece(t, d, 1, "abcd")
		if err := d.End(); err != nil {
			t.Fatal(err)
		}
		key := pieceKey{second, 1}
		name := filepath.Join(path, directory, key.filename(completeSuffix))
		if err := damage.operation(name); err != nil {
			t.Fatal(err)
		}
		previous := len(removed)
		if damage.useHas {
			if s.Has(second, 1, 4) {
				t.Fatal("Has reported a missing file as verified")
			}
		} else if n, err := s.ReadAt(second, 1, make([]byte, 2), 0); n != 0 || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("reading a truncated verified file returned %d bytes, %v", n, err)
		}
		if len(removed) != previous+1 || removed[previous] != key || s.CachedBytes(second) != 0 {
			t.Fatalf("lost-file notifications or accounting: removed=%v, cached=%d", removed, s.CachedBytes(second))
		}
	}
}

func TestManualCacheReportsFilesystemFailure(t *testing.T) {
	path := t.TempDir()
	s := openTestStore(t, path, 4)
	hash := metainfo.HashBytes([]byte("test"))
	d, err := s.Begin(hash, map[int]int64{1: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 1, "abcd")
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	d, err = s.Begin(hash, map[int]int64{0: 4})
	if err != nil {
		t.Fatal(err)
	}
	key := pieceKey{hash: hash, index: 0}
	if err := os.Mkdir(filepath.Join(path, directory, key.filename(stagingSuffix)), 0o700); err != nil {
		t.Fatal(err)
	}
	p := &piece{download: d, key: key, length: 4}
	_, err = p.WriteAt([]byte("test"), 0)
	if err == nil {
		t.Fatal("writing a staging file over a directory succeeded")
	}
	select {
	case reported := <-d.Errors():
		if !errors.Is(reported, err) {
			t.Fatalf("reported %v instead of %v", reported, err)
		}
	default:
		t.Fatal("the storage failure did not reach the caller")
	}
	if n := s.CachedBytes(hash); n != 4 || s.reserved != 0 {
		t.Fatalf("failed staging open changed the budget: completed=%d, reserved=%d", n, s.reserved)
	}
}

func TestManualCacheSnapshotKeepsOnlyVerifiedPiecesMatchingGeometry(t *testing.T) {
	s := openTestStore(t, t.TempDir(), 32)
	hash := metainfo.HashBytes([]byte("snapshot"))
	d, err := s.Begin(hash, map[int]int64{0: 4, 1: 3, 2: 2, 3: 4, 4: 4})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, d, 0, "abcd")
	publishTestPiece(t, d, 1, "efg")
	publishTestPiece(t, d, 2, "hi")
	publishTestPiece(t, d, 3, "jklm")
	staged := &piece{download: d, key: pieceKey{hash, 4}, length: 4}
	if _, err := staged.WriteAt([]byte("n"), 0); err != nil {
		t.Fatal(err)
	}
	if bytes, pieces := s.Snapshot(hash, 0, 0, 0); bytes != 13 || len(pieces) != 4 || pieces[4] {
		t.Fatalf("snapshot with no geometry includes wrong bytes or pieces: %d, %v", bytes, pieces)
	}
	bytes, pieces := s.Snapshot(hash, 3, 4, 2)
	if bytes != 6 || len(pieces) != 2 || !pieces[0] || !pieces[2] {
		t.Fatalf("snapshot should include only correctly sized in-range pieces: %d, %v", bytes, pieces)
	}
	delete(pieces, 0)
	if _, pieces := s.Snapshot(hash, 3, 4, 2); !pieces[0] {
		t.Fatal("mutating the returned snapshot changed the store")
	}
	if _, err := s.Invalidate(hash, 0); err != nil {
		t.Fatal(err)
	}
	if bytes, pieces := s.Snapshot(hash, 3, 4, 2); bytes != 2 || len(pieces) != 1 || !pieces[2] {
		t.Fatalf("snapshot retained an invalidated piece: %d, %v", bytes, pieces)
	}
}

func TestManualCacheStartupCleansOnlyRecognizedStagingFiles(t *testing.T) {
	path := t.TempDir()
	namespace := filepath.Join(path, directory)
	if err := os.Mkdir(namespace, 0o700); err != nil {
		t.Fatal(err)
	}
	key := pieceKey{hash: metainfo.HashBytes([]byte("test")), index: 0}
	stale := filepath.Join(namespace, key.filename(stagingSuffix))
	unrelated := []string{
		filepath.Join(namespace, "notes.part"),
		filepath.Join(path, key.filename(stagingSuffix)),
	}
	for _, name := range append(unrelated, stale) {
		if err := os.WriteFile(name, []byte("test"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	openTestStore(t, path, 8)
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("interrupted staging file was retained: %v", err)
	}
	for _, name := range unrelated {
		if _, err := os.Stat(name); err != nil {
			t.Fatalf("unrelated file was changed: %v", err)
		}
	}
}

func TestManualCacheStartupCleansStandaloneInvalidMarker(t *testing.T) {
	path := t.TempDir()
	namespace := filepath.Join(path, directory)
	if err := os.Mkdir(namespace, 0o700); err != nil {
		t.Fatal(err)
	}
	key := pieceKey{hash: metainfo.HashBytes([]byte(t.Name())), index: 0}
	marker := filepath.Join(namespace, key.filename(invalidSuffix))
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := openTestStore(t, path, 4)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unused invalid marker remained after reopen: %v", err)
	}
	if used, _, _ := s.Usage(); used != 0 {
		t.Fatalf("standalone invalid marker was counted toward capacity: %d", used)
	}
}

func openTestStore(t *testing.T, path string, capacity int64) *Store {
	t.Helper()
	s, err := Open(path, capacity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func publishTestPiece(t *testing.T, d *Download, index int, data string) {
	t.Helper()
	p := &piece{download: d, key: pieceKey{d.hash, index}, length: d.selected[index]}
	if _, err := p.WriteAt([]byte(data), 0); err != nil {
		t.Fatal(err)
	}
	if err := p.MarkComplete(); err != nil {
		t.Fatal(err)
	}
}
