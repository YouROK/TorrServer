package settings

import (
	"encoding/json"
	"sort"
	"sync"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

type TorrentDB struct {
	*torrent.TorrentSpec

	Title    string `json:"title,omitempty"`
	Category string `json:"category,omitempty"`
	Poster   string `json:"poster,omitempty"`
	Data     string `json:"data,omitempty"`

	Timestamp int64 `json:"timestamp,omitempty"`
	Size      int64 `json:"size,omitempty"`
}

type File struct {
	Name string `json:"name,omitempty"`
	Id   int    `json:"id,omitempty"`
	Size int64  `json:"size,omitempty"`
}

var mu sync.Mutex

func AddTorrent(torr *TorrentDB) {
	dbMigrationLock.RLock()
	defer dbMigrationLock.RUnlock()
	mu.Lock()
	defer mu.Unlock()
	if len(torr.InfoBytes) == 0 {
		if stored := readTorrent(torr.InfoHash.HexString()); stored != nil && len(stored.InfoBytes) != 0 {
			copyTorrent, copySpec := *torr, *torr.TorrentSpec
			copySpec.InfoBytes = stored.InfoBytes
			copyTorrent.TorrentSpec = &copySpec
			torr = &copyTorrent
		}
	}
	writeTorrent(torr)
}

// SaveTorrentMetadata fills in the metainfo of a saved magnet once it is known.
// A torrent removed from the library while a download finishes stays removed.
func SaveTorrentMetadata(hash metainfo.Hash, infoBytes []byte) {
	if len(infoBytes) == 0 {
		return
	}
	dbMigrationLock.RLock()
	defer dbMigrationLock.RUnlock()
	mu.Lock()
	defer mu.Unlock()
	if torr := readTorrent(hash.HexString()); torr != nil && len(torr.InfoBytes) == 0 {
		torr.InfoBytes = infoBytes
		writeTorrent(torr)
	}
}

func readTorrent(key string) *TorrentDB {
	if tdb == nil {
		return nil
	}
	var torr *TorrentDB
	if buf := tdb.Get("Torrents", key); len(buf) != 0 {
		if err := json.Unmarshal(buf, &torr); err == nil && torr != nil && torr.TorrentSpec != nil {
			return torr
		}
	}
	return nil
}

func writeTorrent(torr *TorrentDB) {
	if buf, err := json.Marshal(torr); err == nil {
		tdb.Set("Torrents", torr.InfoHash.HexString(), buf)
	}
}

func ListTorrent() []*TorrentDB {
	// Use read lock to prevent migration during read
	dbMigrationLock.RLock()
	defer dbMigrationLock.RUnlock()

	mu.Lock()
	defer mu.Unlock()

	var list []*TorrentDB
	if tdb == nil {
		return nil
	}
	for _, key := range tdb.List("Torrents") {
		if torr := readTorrent(key); torr != nil {
			list = append(list, torr)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].Timestamp > list[j].Timestamp
	})
	return list
}

func RemTorrent(hash metainfo.Hash) {
	dbMigrationLock.RLock()
	defer dbMigrationLock.RUnlock()
	mu.Lock()
	defer mu.Unlock()
	tdb.Rem("Torrents", hash.HexString())
}
