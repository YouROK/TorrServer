package torrstor

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"server/settings"
)

func TestKeptDiskPiecesSurviveSmallerCacheAndDisconnect(t *testing.T) {
	initTestSettings(t)
	old := *settings.BTsets
	t.Cleanup(func() { *settings.BTsets = old })
	root := t.TempDir()
	settings.BTsets.UseDisk, settings.BTsets.TorrentsSavePath = true, root
	settings.BTsets.RemoveCacheOnDrop = true
	hash := metainfo.Hash{1, 2, 3}
	stor := NewStorage(5 << 20)
	c := NewCache(5<<20, stor)
	c.Init(testInfo(), hash)
	p := settings.TorrentCachePolicy{Keep: true, DiskPath: root}
	c.UpdatePolicy(p)
	data := bytes.Repeat([]byte("movie"), 200)
	name := filepath.Join(root, hash.HexString(), "0")
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	c.pieces[0].Size = int64(len(data))
	// Simulate a new, much smaller effective cache limit: kept blocks must not
	// enter eviction, even without active readers.
	p.CacheSize = 1
	c.UpdatePolicy(p)
	c.cleanPieces()
	if got, err := os.ReadFile(name); err != nil || !bytes.Equal(got, data) {
		t.Fatal("eviction removed saved data", err)
	}
	c.Close()
	if _, err := os.Stat(name); err != nil {
		t.Fatal("RemoveCacheOnDrop deleted kept data", err)
	}
	// A fresh cache picks up the existing pieces; ordinary capacity is smaller.
	reopened := NewCache(2<<20, stor)
	reopened.Init(testInfo(), hash)
	reopened.UpdatePolicy(p)
	defer reopened.Close()
	if reopened.pieces[0].Size != int64(len(data)) {
		t.Fatal("existing bytes not recognized on reopen")
	}
}

func TestTorrentLimitsAreIndependent(t *testing.T) {
	initTestSettings(t)
	a, b := NewCache(64<<20, nil), NewCache(64<<20, nil)
	preload, ahead := 10, 75
	a.UpdatePolicy(settings.TorrentCachePolicy{CacheSize: 2 << 30, Preload: &preload, ReadAhead: &ahead})
	if a.GetCapacity() != 2<<30 || b.GetCapacity() != 64<<20 || a.ReadAhead() != 75 {
		t.Fatal("individual settings leaked or were ignored")
	}
	a.UpdatePolicy(settings.TorrentCachePolicy{})
	if a.GetCapacity() != 64<<20 {
		t.Fatal("could not restore inherited limit")
	}
}
