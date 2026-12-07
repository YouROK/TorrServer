package settings

import (
	"path/filepath"
	"testing"
)

func TestManualCacheSettings(t *testing.T) {
	oldDB, oldSets, oldPath, oldReadOnly := tdb, BTsets, Path, ReadOnly
	t.Cleanup(func() {
		tdb, BTsets, Path, ReadOnly = oldDB, oldSets, oldPath, oldReadOnly
	})
	db, filename := testJsonDB(t)
	tdb, Path, ReadOnly = db, filepath.Dir(filename), false
	dir := filepath.Join(Path, "custom cache")
	SetBTSets(&BTSets{ManualCacheSize: 64 << 20, ManualCachePath: " " + dir + " "})
	loadBTSets()
	if BTsets.ManualCacheSize != 64<<20 || BTsets.ManualCachePath != dir || BTsets.ManualCacheDirectory() != dir {
		t.Errorf("custom cache settings did not round-trip: size=%d path=%q", BTsets.ManualCacheSize, BTsets.ManualCachePath)
	}

	tdb.Set("Settings", "BitTorr", []byte(`{"CacheSize":33554432}`))
	loadBTSets()
	if BTsets.CacheSize != 32<<20 || BTsets.ManualCacheSize != DefaultManualCacheSize || BTsets.ManualCacheDirectory() != filepath.Join(Path, "manual-cache") {
		t.Errorf("legacy cache settings: size=%d manual size=%d manual path=%q", BTsets.CacheSize, BTsets.ManualCacheSize, BTsets.ManualCacheDirectory())
	}

	SetBTSets(&BTSets{ManualCacheSize: -1, ManualCachePath: " \t "})
	if BTsets.ManualCacheSize != DefaultManualCacheSize || BTsets.ManualCachePath != "" {
		t.Errorf("invalid cache settings were not normalized: size=%d path=%q", BTsets.ManualCacheSize, BTsets.ManualCachePath)
	}
}
