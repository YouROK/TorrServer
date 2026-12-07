package torr

import (
	"context"
	"encoding/base32"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"server/log"
	sets "server/settings"
	"server/torr/utils"
)

var bts atomic.Pointer[BTServer]

func InitApiHelper(bt *BTServer) {
	bts.Store(bt)
}

func LoadTorrent(tor *Torrent) *Torrent {
	tor.muTorrent.Lock()
	if tor.TorrentSpec == nil {
		tor.muTorrent.Unlock()
		return nil
	}
	spec := *tor.TorrentSpec
	title, poster, data := tor.Title, tor.Poster, tor.Data
	tor.muTorrent.Unlock()
	tr, err := NewTorrent(&spec, bts.Load())
	if err != nil {
		return nil
	}
	if !tr.WaitInfo() {
		return nil
	}
	tr.muTorrent.Lock()
	tr.Title, tr.Poster, tr.Data = title, poster, data
	tr.muTorrent.Unlock()
	return tr
}

func AddTorrent(spec *torrent.TorrentSpec, title, poster string, data string, category string) (*Torrent, error) {
	torr, err := NewTorrent(spec, bts.Load())
	if err != nil {
		log.TLogln("error add torrent:", err)
		return nil, err
	}

	torDB := GetTorrentDB(spec.InfoHash)
	torr.muTorrent.Lock()
	defer torr.muTorrent.Unlock()

	if torr.Title == "" {
		torr.Title = title
		if title == "" && torDB != nil {
			torr.Title = torDB.Title
		}
		if torr.Title == "" && torr.Torrent != nil && torr.Torrent.Info() != nil {
			torr.Title = torr.Info().Name
		}
	}

	if torr.Category == "" {
		torr.Category = category
		if torr.Category == "" && torDB != nil {
			torr.Category = torDB.Category
		}
	}

	if torr.Poster == "" {
		torr.Poster = poster
		if torr.Poster == "" && torDB != nil {
			torr.Poster = torDB.Poster
		}
	}

	if torr.Data == "" {
		torr.Data = data
		if torr.Data == "" && torDB != nil {
			torr.Data = torDB.Data
		}
	}

	return torr, nil
}

func SaveTorrentToDB(torr *Torrent) {
	log.TLogln("save to db:", torr.Hash())
	AddTorrentDB(torr)
}

// hashFromHex parses an info hash that came from an API request. Malformed
// input is reported instead of panicking like metainfo.NewHashFromHex.
// A 32-char base32 btih is a legal info hash too: ParseLink accepts it from
// magnet links, so API lookups accept it here as well.
func hashFromHex(hashHex string) (hash metainfo.Hash, ok bool) {
	if len(hashHex) == 32 {
		n, err := base32.StdEncoding.Decode(hash[:], []byte(hashHex))
		return hash, err == nil && n == 20
	}
	return hash, hash.FromHexString(hashHex) == nil
}

func GetTorrent(hashHex string) *Torrent {
	hash, ok := hashFromHex(hashHex)
	bt := bts.Load()
	if !ok || bt == nil {
		return nil
	}
	tor := bt.GetTorrent(hash)
	if tor != nil {
		tor.AddExpiredTime(min(tor.disconnectTimeout, time.Minute))
		return tor
	}

	tr := GetTorrentDB(hash)
	if tr != nil {
		tor = tr
		go func() {
			log.TLogln("New torrent", tor.Hash())
			if active, err := bt.activateSavedTorrent(context.Background(), hash); err == nil {
				active.GotInfo()
			}
		}()
	}
	return tor
}

func (bt *BTServer) activateSavedTorrent(ctx context.Context, hash metainfo.Hash) (*Torrent, error) {
	bt.savedActivationMu.Lock()
	defer bt.savedActivationMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Reapplying metadata to an active native torrent resets its pieces and
	// download priorities. A status poll can race with manual cache startup.
	if active := bt.GetTorrent(hash); active != nil {
		return active, nil
	}
	saved := GetTorrentDB(hash)
	if saved == nil || saved.TorrentSpec == nil {
		return nil, ErrManualCacheTorrentNotFound
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return bt.newTorrent(saved.TorrentSpec, saved)
}

func SetTorrent(hashHex, title, poster, category string, data string) *Torrent {
	hash, ok := hashFromHex(hashHex)
	if !ok {
		return nil
	}
	torr := bts.Load().GetTorrent(hash)
	torrDb := GetTorrentDB(hash)

	if title == "" && torr == nil && torrDb != nil {
		torr = GetTorrent(hashHex)
		torr.GotInfo()
	}

	if torr != nil {
		torr.muTorrent.Lock()
		if title == "" && torr.Torrent != nil && torr.Torrent.Info() != nil {
			title = torr.Info().Name
		}
		torr.Title = title
		torr.Poster = poster
		torr.Category = category
		if data != "" {
			torr.Data = data
		}
		torr.muTorrent.Unlock()
	}
	// update torrent data in DB
	if torrDb != nil {
		torrDb.Title = title
		torrDb.Poster = poster
		torrDb.Category = category
		if data != "" {
			torrDb.Data = data
		}
		AddTorrentDB(torrDb)
	}
	if torr != nil {
		return torr
	} else {
		return torrDb
	}
}

func RemTorrent(hashHex string) {
	if sets.ReadOnly {
		log.TLogln("API RemTorrent: Read-only DB mode!", hashHex)
		return
	}
	hash, ok := hashFromHex(hashHex)
	if !ok {
		return
	}
	bt := bts.Load()
	_ = bt.manual.cancelTorrent(hash, func() error {
		bt.removeTorrentFromDB(hash)
		return nil
	})
}

func (bt *BTServer) removeTorrentFromDB(hash metainfo.Hash) {
	bt.savedActivationMu.Lock()
	defer bt.savedActivationMu.Unlock()
	bt.mu.Lock()
	defer bt.mu.Unlock()

	torr := bt.torrents[hash]
	if (torr == nil || torr.closeLocked(false)) && sets.BTsets.UseDisk {
		os.RemoveAll(filepath.Join(sets.BTsets.TorrentsSavePath, hash.HexString()))
	}
	RemTorrentDB(hash)
}

func ListTorrent() []*Torrent {
	btlist := bts.Load().ListTorrents()
	dblist := ListTorrentsDB()

	for hash, t := range dblist {
		if _, ok := btlist[hash]; !ok {
			btlist[hash] = t
		}
	}
	var ret []*Torrent

	for _, t := range btlist {
		ret = append(ret, t)
	}

	sort.Slice(ret, func(i, j int) bool {
		if ret[i].Timestamp != ret[j].Timestamp {
			return ret[i].Timestamp > ret[j].Timestamp
		} else {
			return ret[i].Title > ret[j].Title
		}
	})

	return ret
}

func DropTorrent(hashHex string) {
	hash, ok := hashFromHex(hashHex)
	if !ok {
		return
	}
	bts.Load().RemoveTorrent(hash)
}

func SetSettings(set *sets.BTSets) {
	if sets.ReadOnly {
		log.TLogln("API SetSettings: Read-only DB mode!")
		return
	}
	bts.Load().applySettings(func() { sets.SetBTSets(set) })
}

func SetDefSettings() {
	if sets.ReadOnly {
		log.TLogln("API SetDefSettings: Read-only DB mode!")
		return
	}
	bts.Load().applySettings(sets.SetDefaultConfig)
}

func (bt *BTServer) applySettings(update func()) {
	bt.lifecycleMu.Lock()
	defer bt.lifecycleMu.Unlock()
	bt.disconnectLocked()
	bt.mu.Lock()
	update()
	bt.mu.Unlock()
	utils.InvalidateTrackersCache()

	// The old client's sockets can take time to release the peer port.
	var err error
	for i := 0; i < 30; i++ {
		if err = bt.connectLocked(); err == nil {
			if i > 0 {
				log.TLogln("connect ok, attempt", i+1)
			}
			return
		}
		if i == 0 {
			log.TLogln("connect error, retrying:", err)
		}
		time.Sleep(time.Second)
	}
	log.TLogln("connect failed:", err)
}

func Shutdown() {
	if sets.Embedded {
		log.TLogln("Received shutdown (embedded)")
		if sets.EmbeddedStop != nil {
			sets.EmbeddedStop()
		}
		return
	}
	bts.Load().Disconnect()
	sets.CloseDB()
	log.TLogln("Received shutdown. Quit")
	os.Exit(0)
}

// Disconnect sets bts.client to nil while a reconnect is in progress. Reading it
// without holding bt.mu races with that write and panics inside the torrent
// library, so readers enter bt.mu for the whole call: that also keeps Disconnect
// from closing the client underneath a reader, and a nil client is reported
// instead of dereferenced.
func WriteStatus(w io.Writer) {
	bt := bts.Load()
	if bt == nil {
		_, _ = fmt.Fprintf(w, "Torrent client is not connected\n")
		return
	}
	bt.mu.RLock()
	defer bt.mu.RUnlock()

	if bt.client == nil {
		_, _ = fmt.Fprintf(w, "Torrent client is not connected\n")
		return
	}
	bt.client.WriteStatus(w)
}

func Preload(torr *Torrent, index int) {
	cache := float32(sets.BTsets.CacheSize)
	preload := float32(sets.BTsets.PreloadCache)
	size := int64((cache / 100.0) * preload)
	if size <= 0 {
		return
	}
	if size > sets.BTsets.CacheSize {
		size = sets.BTsets.CacheSize
	}
	torr.Preload(index, size)
}
