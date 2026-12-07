package torr

import (
	"errors"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"server/torrshash"

	utils2 "server/utils"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"server/log"
	"server/settings"
	"server/torr/state"
	cacheSt "server/torr/storage/state"
	"server/torr/storage/torrstor"
	"server/torr/utils"
)

type Torrent struct {
	Title    string
	Category string
	Poster   string
	Data     string
	*torrent.TorrentSpec

	Stat      state.TorrentStat
	Timestamp int64
	Size      int64

	*torrent.Torrent
	muTorrent sync.Mutex

	bt                *BTServer
	cache             *torrstor.Cache
	manualActive      atomic.Bool
	manualRequests    atomic.Int32
	uploadEnabled     bool
	disconnectTimeout time.Duration
	responsiveMode    bool
	debug             bool

	lastTimeSpeed       time.Time
	DownloadSpeed       float64
	UploadSpeed         float64
	BytesReadUsefulData int64
	BytesWrittenData    int64

	PreloadSize    int64
	PreloadedBytes int64

	DurationSeconds float64
	BitRate         string

	expiredTime time.Time

	closed <-chan struct{}
}

func NewTorrent(spec *torrent.TorrentSpec, bt *BTServer) (*Torrent, error) {
	return bt.newTorrent(spec, nil)
}

func (bt *BTServer) newTorrent(spec *torrent.TorrentSpec, saved *Torrent) (*Torrent, error) {
	if bt == nil {
		return nil, errors.New("BT client not connected")
	}
	// Keep native and server registration atomic with Drop and Disconnect.
	bt.mu.Lock()
	defer bt.mu.Unlock()
	if bt.client == nil {
		return nil, errors.New("BT client not connected")
	}
	prepared := *spec
	prepared.Trackers = slices.Clone(spec.Trackers)
	spec = &prepared
	switch settings.BTsets.RetrackersMode {
	case 1:
		spec.Trackers = append(spec.Trackers, [][]string{utils.GetDefTrackers()}...)
	case 2:
		spec.Trackers = nil
	case 3:
		spec.Trackers = [][]string{utils.GetDefTrackers()}
	}

	trackers := utils.GetTrackerFromFile()
	if len(trackers) > 0 {
		spec.Trackers = append(spec.Trackers, [][]string{trackers}...)
	}

	active := bt.torrents[spec.InfoHash]
	if active != nil && active.Torrent.Info() != nil {
		// Reapplying metadata resets native piece state. Updates can still
		// contribute trackers to a torrent with metadata.
		spec.InfoBytes = nil
	} else if len(spec.InfoBytes) == 0 {
		if db := GetTorrentDB(spec.InfoHash); db != nil && db.TorrentSpec != nil {
			spec.InfoBytes = db.TorrentSpec.InfoBytes
		}
	}

	goTorrent, added, err := bt.client.AddTorrentSpec(spec)
	if err != nil {
		if added {
			goTorrent.Drop()
		}
		return nil, err
	}
	if active != nil {
		return active, nil
	}

	torr := new(Torrent)
	torr.Torrent = goTorrent
	torr.Stat = state.TorrentAdded
	torr.lastTimeSpeed = time.Now()
	torr.bt = bt
	torr.uploadEnabled = bt.config != nil && !bt.config.NoUpload
	torr.closed = goTorrent.Closed()
	torr.TorrentSpec = spec
	torr.disconnectTimeout = time.Second * time.Duration(settings.BTsets.TorrentDisconnectTimeout)
	torr.responsiveMode = settings.BTsets.ResponsiveMode
	torr.debug = settings.BTsets.EnableDebug
	torr.AddExpiredTime(min(torr.disconnectTimeout, time.Minute))
	torr.Timestamp = time.Now().Unix()
	if saved != nil {
		torr.Title, torr.Poster, torr.Data = saved.Title, saved.Poster, saved.Data
		torr.Size, torr.Timestamp, torr.Category = saved.Size, saved.Timestamp, saved.Category
	}

	go torr.watch()

	bt.torrents[spec.InfoHash] = torr
	return torr, nil
}

func (t *Torrent) WaitInfo() bool {
	if t == nil {
		return false
	}
	// Close and Disconnect can clear the pointer while a stream waits for metadata.
	// The native handle stays valid and signals its closure through t.closed.
	t.muTorrent.Lock()
	torrent := t.Torrent
	t.muTorrent.Unlock()
	if torrent == nil {
		return false
	}

	// Close torrent if no info in 1 minute + TorrentDisconnectTimeout config option
	tm := time.NewTimer(time.Minute + t.disconnectTimeout)
	defer tm.Stop()

	select {
	case <-torrent.GotInfo():
		var cache *torrstor.Cache
		if t.bt != nil {
			// Connect replaces the storage under bt.mu. attachCache checks that
			// the native handle is still active after the lookup.
			t.bt.mu.RLock()
			storage := t.bt.storage
			t.bt.mu.RUnlock()
			if storage != nil {
				cache = storage.GetCache(torrent.InfoHash())
				if cache == nil {
					// torrent was dropped while waiting for info: CloseHash already removed the cache
					return false
				}
			}
		}
		return t.attachCache(torrent, cache)
	case <-t.closed:
		return false
	case <-tm.C:
		return false
	}
}

func (t *Torrent) attachCache(tor *torrent.Torrent, cache *torrstor.Cache) bool {
	t.muTorrent.Lock()
	defer t.muTorrent.Unlock()
	if t.Torrent != tor || t.Stat == state.TorrentClosed {
		return false
	}
	if t.TorrentSpec != nil && len(t.TorrentSpec.InfoBytes) == 0 {
		t.TorrentSpec.InfoBytes = tor.Metainfo().InfoBytes
	}
	if cache != nil && t.cache != cache {
		cache.SetTorrent(tor)
		t.cache = cache
	}
	return true
}

func (t *Torrent) GotInfo() bool {
	// log.TLogln("GotInfo state:", t.Stat)
	if t == nil {
		return false
	}
	// Every stream request calls this, often several at once for one file. Once the info
	// is in, only report it: flipping Stat through TorrentGettingInfo on each call raced
	// with Status, Preload and Close, and could turn a closed torrent back into a working one.
	t.muTorrent.Lock()
	switch {
	case t.Stat == state.TorrentClosed:
		t.muTorrent.Unlock()
		return false
	case t.Stat == state.TorrentPreload:
		// assume we have info in preload state
		// and dont override with TorrentWorking
		t.muTorrent.Unlock()
		return true
	case t.Stat == state.TorrentWorking && t.Torrent != nil && t.Torrent.Info() != nil:
		t.muTorrent.Unlock()
		t.AddExpiredTime(t.disconnectTimeout)
		return true
	}
	t.Stat = state.TorrentGettingInfo
	t.muTorrent.Unlock()

	if t.WaitInfo() {
		t.muTorrent.Lock()
		if t.Stat == state.TorrentGettingInfo {
			t.Stat = state.TorrentWorking
		}
		closed := t.Stat == state.TorrentClosed
		t.muTorrent.Unlock()
		if closed {
			return false
		}
		t.AddExpiredTime(t.disconnectTimeout)
		return true
	} else {
		t.Close()
		return false
	}
}

func (t *Torrent) AddExpiredTime(duration time.Duration) {
	newExpiredTime := time.Now().Add(duration)
	t.muTorrent.Lock()
	if t.expiredTime.Before(newExpiredTime) {
		t.expiredTime = newExpiredTime
	}
	t.muTorrent.Unlock()
}

func (t *Torrent) watch() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			t.progressEvent()
		case <-t.closed:
			return
		}
	}
}

func (t *Torrent) progressEvent() {
	if t.expired() {
		if t.close(true) {
			log.TLogln("Torrent close by timeout", t.Hash().HexString())
			return
		}
	}

	t.muTorrent.Lock()
	cache := t.cache
	if t.Torrent != nil && t.Torrent.Info() != nil {
		st := t.Torrent.Stats()
		deltaDlBytes := st.BytesRead.Int64() - t.BytesReadUsefulData
		deltaUpBytes := st.BytesWritten.Int64() - t.BytesWrittenData
		deltaTime := time.Since(t.lastTimeSpeed).Seconds()

		t.DownloadSpeed = float64(deltaDlBytes) / deltaTime
		t.UploadSpeed = float64(deltaUpBytes) / deltaTime

		t.BytesReadUsefulData = st.BytesRead.Int64()
		t.BytesWrittenData = st.BytesWritten.Int64()

		if cache != nil {
			t.PreloadedBytes = cache.GetState().Filled
		}
	} else {
		t.DownloadSpeed = 0
		t.UploadSpeed = 0
	}
	t.lastTimeSpeed = time.Now()
	t.muTorrent.Unlock()
	cache.AdjustRA(16 << 20)
}

func (t *Torrent) expired() bool {
	t.muTorrent.Lock()
	defer t.muTorrent.Unlock()
	return t.expiredLocked()
}

func (t *Torrent) expiredLocked() bool {
	if t.manualActive.Load() || t.manualRequests.Load() > 0 {
		return false
	}
	stat, expiredTime, cache := t.Stat, t.expiredTime, t.cache
	if cache == nil || cache.Readers() != 0 || !expiredTime.Before(time.Now()) {
		return false
	}
	if stat == state.TorrentWorking && t.uploadEnabled && t.bt != nil && t.TorrentSpec != nil && t.bt.manual.hasCached(t.TorrentSpec.InfoHash) {
		return false
	}
	return stat == state.TorrentWorking || stat == state.TorrentClosed
}

func (t *Torrent) Files() []*torrent.File {
	t.muTorrent.Lock()
	native := t.Torrent
	t.muTorrent.Unlock()
	if native != nil && native.Info() != nil {
		return native.Files()
	}
	return nil
}

func (t *Torrent) Hash() metainfo.Hash {
	t.muTorrent.Lock()
	defer t.muTorrent.Unlock()
	return t.hashLocked()
}

func (t *Torrent) hashLocked() metainfo.Hash {
	if t.Torrent != nil {
		return t.Torrent.InfoHash()
	}
	if t.TorrentSpec != nil {
		return t.TorrentSpec.InfoHash
	}
	return [20]byte{}
}

func (t *Torrent) Length() int64 {
	t.muTorrent.Lock()
	native := t.Torrent
	t.muTorrent.Unlock()
	if native == nil || native.Info() == nil {
		return 0
	}
	return native.Length()
}

func (t *Torrent) NewReader(file *torrent.File) *torrstor.Reader {
	t.muTorrent.Lock()
	defer t.muTorrent.Unlock()
	if t.Stat == state.TorrentClosed || t.Torrent != file.Torrent() || t.cache == nil {
		return nil
	}
	return t.cache.NewReader(file)
}

func (t *Torrent) CloseReader(reader *torrstor.Reader) {
	t.GetCache().CloseReader(reader)
	t.AddExpiredTime(t.disconnectTimeout)
}

func (t *Torrent) GetCache() *torrstor.Cache {
	t.muTorrent.Lock()
	defer t.muTorrent.Unlock()
	return t.cache
}

func (t *Torrent) Close() bool {
	return t.close(false)
}

// readOnlyReaders must be checked with muTorrent held.
func (t *Torrent) readOnlyReaders() bool {
	return settings.ReadOnly && t.cache != nil && t.cache.GetUseReaders() > 0
}

func (t *Torrent) close(expiring bool) bool {
	if t == nil {
		return false
	}
	if t.bt != nil {
		t.bt.mu.Lock()
		defer t.bt.mu.Unlock()
	}
	return t.closeLocked(expiring)
}

// closeLocked holds the server lock, when present, across native removal so a
// concurrent add cannot register a wrapper around the torrent being dropped.
func (t *Torrent) closeLocked(expiring bool) bool {
	t.muTorrent.Lock()
	defer t.muTorrent.Unlock()
	if expiring && !t.expiredLocked() {
		return false
	}
	if t.Stat == state.TorrentClosed {
		return true
	}
	if t.readOnlyReaders() {
		return false
	}
	t.Stat = state.TorrentClosed
	hash := t.hashLocked()
	if t.Torrent != nil {
		t.Torrent.Drop()
		t.Torrent = nil
	}
	if t.bt != nil && t.bt.torrents[hash] == t {
		delete(t.bt.torrents, hash)
	}
	return true
}

// InDB reports whether this value represents a library entry without an active torrent.
func (t *Torrent) InDB() bool {
	t.muTorrent.Lock()
	defer t.muTorrent.Unlock()
	return t.Stat == state.TorrentInDB
}

// SetTitleIfEmpty fills in a title without replacing a concurrent library edit.
func (t *Torrent) SetTitleIfEmpty(title string) {
	t.muTorrent.Lock()
	defer t.muTorrent.Unlock()
	if t.Title == "" {
		if title == "" && t.Torrent != nil {
			title = t.Torrent.Name()
		}
		t.Title = title
	}
}

func (t *Torrent) Status() *state.TorrentStatus {
	t.muTorrent.Lock()
	defer t.muTorrent.Unlock()

	st := new(state.TorrentStatus)

	st.Stat = t.Stat
	st.StatString = t.Stat.String()
	st.Title = t.Title
	st.Category = t.Category
	st.Poster = t.Poster
	st.Data = t.Data
	st.Timestamp = t.Timestamp
	st.TorrentSize = t.Size
	st.BitRate = t.BitRate
	st.DurationSeconds = t.DurationSeconds

	if t.TorrentSpec != nil {
		st.Hash = t.TorrentSpec.InfoHash.HexString()
	}
	if t.Torrent != nil {
		st.Name = t.Torrent.Name()
		st.Hash = t.Torrent.InfoHash().HexString()
		st.LoadedSize = t.Torrent.BytesCompleted()

		st.PreloadedBytes = t.PreloadedBytes
		st.PreloadSize = t.PreloadSize
		st.DownloadSpeed = t.DownloadSpeed
		st.UploadSpeed = t.UploadSpeed

		tst := t.Torrent.Stats()
		st.BytesWritten = tst.BytesWritten.Int64()
		st.BytesWrittenData = tst.BytesWrittenData.Int64()
		st.BytesRead = tst.BytesRead.Int64()
		st.BytesReadData = tst.BytesReadData.Int64()
		st.BytesReadUsefulData = tst.BytesReadUsefulData.Int64()
		st.ChunksWritten = tst.ChunksWritten.Int64()
		st.ChunksRead = tst.ChunksRead.Int64()
		st.ChunksReadUseful = tst.ChunksReadUseful.Int64()
		st.ChunksReadWasted = tst.ChunksReadWasted.Int64()
		st.PiecesDirtiedGood = tst.PiecesDirtiedGood.Int64()
		st.PiecesDirtiedBad = tst.PiecesDirtiedBad.Int64()
		st.TotalPeers = tst.TotalPeers
		st.PendingPeers = tst.PendingPeers
		st.ActivePeers = tst.ActivePeers
		st.ConnectedSeeders = tst.ConnectedSeeders
		st.HalfOpenPeers = tst.HalfOpenPeers

		if t.Torrent.Info() != nil {
			st.TorrentSize = t.Torrent.Length()

			// Files returns the torrent's own slice, which also backs each piece's file list,
			// so sort a copy: sorting in place reorders it under concurrent readers.
			files := append([]*torrent.File(nil), t.Torrent.Files()...)
			sort.Slice(files, func(i, j int) bool {
				return utils2.CompareStrings(files[i].Path(), files[j].Path())
			})
			for i, f := range files {
				st.FileStats = append(st.FileStats, &state.TorrentFileStat{
					Id:     i + 1, // in web id 0 is undefined
					Path:   f.Path(),
					Length: f.Length(),
				})
			}

			th := torrshash.New(st.Hash)
			th.AddField(torrshash.TagTitle, st.Title)
			th.AddField(torrshash.TagPoster, st.Poster)
			th.AddField(torrshash.TagCategory, st.Category)
			th.AddField(torrshash.TagSize, strconv.FormatInt(st.TorrentSize, 10))

			if t.TorrentSpec != nil {
				if len(t.TorrentSpec.Trackers) > 0 && len(t.TorrentSpec.Trackers[0]) > 0 {
					for _, tr := range t.TorrentSpec.Trackers[0] {
						th.AddField(torrshash.TagTracker, tr)
					}
				}
			}
			token, err := torrshash.Pack(th)
			if err == nil {
				st.TorrsHash = token
			}
		}
	}

	return st
}

func (t *Torrent) CacheState() *cacheSt.CacheState {
	t.muTorrent.Lock()
	hasTorrent, cache := t.Torrent != nil, t.cache
	t.muTorrent.Unlock()
	if hasTorrent && cache != nil {
		st := cache.GetState()
		st.Torrent = t.Status()
		return st
	}
	return nil
}

// PieceGeometry reports the count, nominal length, and final length even for
// a saved torrent which has no active cache, if its metadata is known.
func (t *Torrent) PieceGeometry() (int, int64, int64) {
	return pieceGeometry(t.knownMetainfo())
}

func (t *Torrent) knownMetainfo() *metainfo.Info {
	t.muTorrent.Lock()
	native := t.Torrent
	var infoBytes []byte
	if t.TorrentSpec != nil {
		infoBytes = t.TorrentSpec.InfoBytes
	}
	t.muTorrent.Unlock()
	if native != nil {
		if info := native.Info(); info != nil {
			return info
		}
	}
	if len(infoBytes) != 0 {
		if info, err := (metainfo.MetaInfo{InfoBytes: infoBytes}).UnmarshalInfo(); err == nil {
			return &info
		}
	}
	return nil
}

func pieceGeometry(info *metainfo.Info) (int, int64, int64) {
	if info == nil {
		return 0, 0, 0
	}
	count := info.NumPieces()
	if count == 0 || info.PieceLength <= 0 {
		return 0, 0, 0
	}
	return count, info.PieceLength, info.Piece(count - 1).Length()
}
