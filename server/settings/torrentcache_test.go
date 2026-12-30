package settings

import (
	bolt "go.etcd.io/bbolt"
	"path/filepath"
	"testing"
)

func TestTorrentCachePolicyPersistsIndependentlyOfGlobalCache(t *testing.T) {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "cache.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	old, readOnly := tdb, ReadOnly
	tdb, ReadOnly = &TDB{db: db}, false
	t.Cleanup(func() { tdb, ReadOnly = old, readOnly; db.Close() })
	preload, ahead := 0, 95
	p := TorrentCachePolicy{CacheSize: 5 << 30, Preload: &preload, ReadAhead: &ahead, Keep: true, Download: true, DiskPath: "/usb/cache"}
	if err := SetTorrentCachePolicy("film", p); err != nil {
		t.Fatal(err)
	}
	got := GetTorrentCachePolicy("film")
	if got.CacheSize != 5<<30 || !got.Keep || got.Preload == nil || *got.Preload != 0 || got.DiskPath != p.DiskPath {
		t.Fatalf("round trip: %+v", got)
	}
	if keys := PendingTorrentDownloads(); len(keys) != 1 || keys[0] != "film" {
		t.Fatalf("resume queue: %v", keys)
	}
	if GetTorrentCachePolicy("another").Keep {
		t.Fatal("protection leaked to another torrent")
	}
	ReadOnly = true
	if SetTorrentCachePolicy("film", TorrentCachePolicy{}) == nil {
		t.Fatal("read-only write accepted")
	}
	ReadOnly = false
	RemoveTorrentCachePolicy("film")
	if GetTorrentCachePolicy("film").Keep {
		t.Fatal("policy was not removed")
	}
}

func TestTorrentCachePolicyValidation(t *testing.T) {
	for _, n := range []int{-1, 101} {
		if (TorrentCachePolicy{Preload: &n}).Validate() == nil {
			t.Fatalf("accepted preload %d", n)
		}
	}
	for _, n := range []int{0, 4, 101} {
		if (TorrentCachePolicy{ReadAhead: &n}).Validate() == nil {
			t.Fatalf("accepted read ahead %d", n)
		}
	}
	if (TorrentCachePolicy{CacheSize: -1}).Validate() == nil {
		t.Fatal("negative size accepted")
	}
	if (TorrentCachePolicy{}).Validate() != nil {
		t.Fatal("inherited defaults rejected")
	}
}

func TestTorrentCachePolicyDoesNotAcknowledgeFailedPersistence(t *testing.T) {
	old, readOnly := tdb, ReadOnly
	tdb, ReadOnly = NewDBReadCache(&stubDB{}), false
	t.Cleanup(func() { tdb, ReadOnly = old, readOnly })
	if err := SetTorrentCachePolicy("film", TorrentCachePolicy{Keep: true}); err == nil {
		t.Fatal("acknowledged a discarded write")
	}
	if GetTorrentCachePolicy("film").Keep {
		t.Fatal("failed write leaked into the memory cache")
	}
}
