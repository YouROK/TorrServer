package settings

import (
	"encoding/json"
	"errors"
	"reflect"
	"sync"
)

// Zero cache size and nil percentages inherit the server defaults. Keep and
// Download are controlled by explicit API actions, never by the settings form.
type TorrentCachePolicy struct {
	CacheSize int64  `json:"cache_size"`
	Preload   *int   `json:"preload"`
	ReadAhead *int   `json:"read_ahead"`
	Keep      bool   `json:"keep"`
	Download  bool   `json:"download"`
	DiskPath  string `json:"disk_path,omitempty"`
}

var torrentCacheMu sync.Mutex

func (p TorrentCachePolicy) Validate() error {
	if p.CacheSize < 0 || p.CacheSize > 1<<50 {
		return errors.New("invalid cache size")
	}
	if p.Preload != nil && (*p.Preload < 0 || *p.Preload > 100) {
		return errors.New("preload must be 0–100")
	}
	if p.ReadAhead != nil && (*p.ReadAhead < 5 || *p.ReadAhead > 100) {
		return errors.New("read ahead must be 5–100")
	}
	return nil
}

func GetTorrentCachePolicy(hash string) TorrentCachePolicy {
	torrentCacheMu.Lock()
	defer torrentCacheMu.Unlock()
	var p TorrentCachePolicy
	if tdb != nil {
		_ = json.Unmarshal(tdb.Get("TorrentCachePolicies", hash), &p)
	}
	return p
}

func SetTorrentCachePolicy(hash string, p TorrentCachePolicy) error {
	if ReadOnly {
		return errors.New("database is read-only")
	}
	if err := p.Validate(); err != nil {
		return err
	}
	torrentCacheMu.Lock()
	defer torrentCacheMu.Unlock()
	if tdb == nil {
		return errors.New("database is unavailable")
	}
	buf, err := json.Marshal(p)
	if err != nil {
		return err
	}
	// DBReadCache.Set publishes its memory entry before the backend writes, and
	// the legacy DB interface has no error return. Verify the underlying write
	// before acknowledging durable protection to a client.
	dbMigrationLock.RLock()
	defer dbMigrationLock.RUnlock()
	db := tdb
	cache, cached := tdb.(*DBReadCache)
	if cached {
		db = cache.db
	}
	if db == nil {
		return errors.New("database is closed")
	}
	db.Set("TorrentCachePolicies", hash, buf)
	var saved TorrentCachePolicy
	if json.Unmarshal(db.Get("TorrentCachePolicies", hash), &saved) != nil || !reflect.DeepEqual(saved, p) {
		return errors.New("could not persist torrent cache policy")
	}
	if cached {
		cache.dataCacheMutex.Lock()
		delete(cache.dataCache, cache.makeDataCacheKey("TorrentCachePolicies", hash))
		cache.dataCacheMutex.Unlock()
		cache.listCacheMutex.Lock()
		delete(cache.listCache, "TorrentCachePolicies")
		cache.listCacheMutex.Unlock()
	}
	return nil
}

func RemoveTorrentCachePolicy(hash string) {
	torrentCacheMu.Lock()
	defer torrentCacheMu.Unlock()
	if tdb != nil && !ReadOnly {
		tdb.Rem("TorrentCachePolicies", hash)
	}
}

func PendingTorrentDownloads() []string {
	torrentCacheMu.Lock()
	defer torrentCacheMu.Unlock()
	var keys []string
	if tdb == nil {
		return keys
	}
	for _, key := range tdb.List("TorrentCachePolicies") {
		var p TorrentCachePolicy
		if json.Unmarshal(tdb.Get("TorrentCachePolicies", key), &p) == nil && p.Download {
			keys = append(keys, key)
		}
	}
	return keys
}
