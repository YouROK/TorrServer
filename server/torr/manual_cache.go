package torr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"server/log"
	"server/settings"
	"server/torr/state"
	"server/torr/storage/manualcache"
	cacheState "server/torr/storage/state"
	"server/torr/storage/torrstor"
)

var (
	ErrManualCacheTorrentNotFound = errors.New("torrent not found")
	ErrManualCacheBusy            = errors.New("this torrent's manual cache is being cleared or stopped")
	ErrManualCacheQueueFull       = errors.New("the manual cache queue is full")
	ErrManualCacheUnavailable     = errors.New("manual cache is unavailable")
	ErrManualCacheNotQueued       = errors.New("the file is not waiting in the manual cache queue")
	errManualPieceHandoff         = errors.New("could not preserve the torrent's partially written piece")
	errManualPieceStalled         = errors.New("manual cache download stalled waiting for torrent data")
)

type manualCacheService struct {
	operations  sync.Mutex
	mu          sync.Mutex
	directory   string
	capacity    int64
	idleTimeout time.Duration
	store       *manualcache.Store
	storage     *torrstor.Storage
	client      *torrent.Client
	stopNotify  context.CancelFunc
	flushNotify func()
	run         manualCacheRunner
	job         *manualCacheJob
	pending     []*manualCacheJob
	blocked     *metainfo.Hash
	results     map[metainfo.Hash]cacheState.ManualCacheStatus
	resultOrder []metainfo.Hash
	whole       map[metainfo.Hash]*manualCacheBatch
}

type manualCacheJob struct {
	hash   metainfo.Hash
	index  int
	owner  *Torrent
	cancel context.CancelFunc
	done   chan struct{}
	status cacheState.ManualCacheStatus
	batch  *manualCacheBatch
}

type manualCacheBatch struct {
	remaining int
	covered   map[int]bool
}

func (m *manualCacheService) configure(sets *settings.BTSets, storage *torrstor.Storage, client *torrent.Client, run manualCacheRunner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.storage, m.client, m.run = storage, client, run
	m.directory = sets.ManualCacheDirectory()
	m.capacity = sets.ManualCacheSize
	if m.capacity <= 0 {
		m.capacity = settings.DefaultManualCacheSize
	}
	m.idleTimeout = time.Minute + time.Duration(max(0, sets.TorrentDisconnectTimeout))*time.Second
	// Index existing pieces before the client opens any torrents, so their
	// initial completion state and bitfield already include the disk cache.
	if _, err := m.openStore(false); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.TLogln("open manual cache:", err)
	}
}

func (m *manualCacheService) close() {
	m.operations.Lock()
	defer m.operations.Unlock()
	m.mu.Lock()
	store, job, stopNotify := m.store, m.job, m.stopNotify
	if job != nil {
		job.cancel()
	}
	for _, pending := range m.pending {
		m.releaseJobLocked(pending)
	}
	m.pending, m.results, m.resultOrder, m.whole = nil, nil, nil, nil
	m.directory, m.store = "", nil
	m.capacity, m.idleTimeout = 0, 0
	m.storage, m.client, m.stopNotify = nil, nil, nil
	m.flushNotify, m.run = nil, nil
	m.mu.Unlock()
	if job != nil {
		<-job.done
	}
	if store != nil {
		store.SetCompletionListener(nil)
		if stopNotify != nil {
			stopNotify()
		}
		if err := store.Close(); err != nil {
			log.TLogln("close manual cache:", err)
		}
	}
}

// openStore must be called under m.mu. Reads can reopen an existing on-disk
// cache after a restart, while a fresh installation creates it on demand.
func (m *manualCacheService) openStore(create bool) (*manualcache.Store, error) {
	if m.store != nil || m.directory == "" {
		return m.store, nil
	}
	if !create {
		if _, err := os.Stat(m.directory); err != nil {
			return nil, err
		}
	}
	store, err := manualcache.Open(m.directory, m.capacity)
	if err != nil {
		return nil, err
	}
	m.store = store
	if m.storage != nil {
		m.storage.SetManualStore(store)
	}
	if m.client != nil {
		m.stopNotify, m.flushNotify = listenForManualEvictions(store, m.client)
	}
	return store, nil
}

func (m *manualCacheService) hasCached(hash metainfo.Hash) bool {
	m.mu.Lock()
	store := m.store
	m.mu.Unlock()
	return store != nil && store.CachedBytes(hash) > 0
}

func (m *manualCacheService) snapshot(hash metainfo.Hash, pieceCount int, pieceLength, lastLength int64) (*cacheState.ManualCacheStatus, map[int]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var status cacheState.ManualCacheStatus
	var pieces map[int]bool
	store, _ := m.openStore(false)
	if m.job != nil && m.job.hash == hash {
		status = m.job.status
	}
	for i, pending := range m.pending {
		if pending.hash == hash {
			if status.Queued == nil {
				status.Queued = make(map[int]int)
			}
			status.Queued[pending.index] = i + 1
		}
	}
	if !status.Running && len(status.Queued) == 0 {
		status = m.results[hash]
	}
	status.Capacity = m.capacity
	if store != nil {
		status.Cached, pieces, status.Used, status.Capacity, status.Evicted = store.SnapshotWithUsage(hash, pieceCount, pieceLength, lastLength)
	}
	if !status.Running && len(status.Queued) == 0 && status.Cached == 0 &&
		status.Loaded == 0 && status.Target == 0 && status.Error == "" && status.Capacity == 0 {
		return nil, nil
	}
	return &status, pieces
}

func ManualCacheStatus(hashHex string) *cacheState.ManualCacheStatus {
	status, _ := ManualCacheSnapshot(hashHex, 0, 0, 0)
	return status
}

func ManualCacheSnapshot(hashHex string, pieceCount int, pieceLength, lastLength int64) (*cacheState.ManualCacheStatus, map[int]bool) {
	hash, ok := hashFromHex(hashHex)
	bt := bts.Load()
	if !ok || bt == nil {
		return nil, nil
	}
	return bt.manual.snapshot(hash, pieceCount, pieceLength, lastLength)
}

// IncludeManualCache adds the manual disk cache snapshot to a cache response.
func (t *Torrent) IncludeManualCache(st *cacheState.CacheState) {
	bt := t.bt
	if bt == nil {
		bt = bts.Load()
	}
	if bt == nil {
		return
	}
	hash := t.Hash()

	info := t.knownMetainfo()
	pieceCount, pieceLength, lastLength := pieceGeometry(info)
	if pieceCount == 0 {
		pieceCount, pieceLength = st.PiecesCount, st.PiecesLength
		if st.Torrent != nil && pieceCount > 0 {
			lastLength = st.Torrent.TorrentSize - int64(pieceCount-1)*pieceLength
		}
	}
	st.ManualCache, st.ManualPieces = bt.manual.snapshot(hash, pieceCount, pieceLength, lastLength)
	if st.PiecesCount == 0 && len(st.ManualPieces) > 0 {
		st.PiecesCount, st.PiecesLength = pieceCount, pieceLength
	}
	st.ManualFileBytes = manualFileBytes(info, st.ManualPieces)
}

// ClearManualCache removes this torrent's verified manual pieces and stops a
// download for the same torrent before clearing its storage.
func ClearManualCache(hashHex string) error {
	hash, ok := hashFromHex(hashHex)
	if !ok {
		return ErrManualCacheTorrentNotFound
	}
	bt := bts.Load()
	if bt == nil {
		return ErrManualCacheUnavailable
	}
	bt.mu.RLock()
	connected := bt.client != nil
	bt.mu.RUnlock()
	if !connected {
		return ErrManualCacheUnavailable
	}
	return bt.manual.clear(hash)
}

func (m *manualCacheService) clear(hash metainfo.Hash) error {
	return m.cancelTorrent(hash, func() error {
		m.mu.Lock()
		if m.run == nil && m.store == nil {
			m.mu.Unlock()
			return ErrManualCacheUnavailable
		}
		store, err := m.openStore(false)
		flush := m.flushNotify
		m.mu.Unlock()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if store != nil {
			err = store.Clear(hash)
			if flush != nil {
				flush()
			}
			return err
		}
		return nil
	})
}

// StartManualCache queues a download through the same client that serves playback.
func StartManualCache(hashHex string, index int) error {
	hash, ok := hashFromHex(hashHex)
	if !ok {
		return ErrManualCacheTorrentNotFound
	}
	bt := bts.Load()
	if bt == nil {
		return ErrManualCacheUnavailable
	}
	if index < 0 {
		return os.ErrInvalid
	}
	bt.mu.RLock()
	defer bt.mu.RUnlock()
	if bt.client == nil {
		return ErrManualCacheUnavailable
	}
	owner := bt.torrents[hash]
	if owner != nil {
		fileCount := manualCacheFileCount(owner.knownMetainfo())
		owner.muTorrent.Lock()
		if owner.Stat != state.TorrentClosed {
			defer owner.muTorrent.Unlock()
			return bt.manual.enqueue(hash, index, fileCount, owner)
		}
		owner.muTorrent.Unlock()
	}
	saved := GetTorrentDB(hash)
	if saved == nil || saved.TorrentSpec == nil {
		return ErrManualCacheTorrentNotFound
	}
	return bt.manual.enqueue(hash, index, manualCacheFileCount(saved.knownMetainfo()), nil)
}

func manualCacheFileCount(info *metainfo.Info) int {
	if info == nil {
		return 0
	}
	return len(info.UpvertedFiles())
}

// MoveManualCache moves one waiting file by one position in the global queue.
func MoveManualCache(hashHex string, index int, direction string) error {
	hash, ok := hashFromHex(hashHex)
	if !ok {
		return ErrManualCacheTorrentNotFound
	}
	if index <= 0 || direction != "up" && direction != "down" {
		return os.ErrInvalid
	}
	bt := bts.Load()
	if bt == nil {
		return ErrManualCacheUnavailable
	}
	return bt.manual.move(hash, index, direction)
}

func (bt *BTServer) runManualCacheRequest(ctx context.Context, hash metainfo.Hash, index int, progress func(int64, int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	owner := bt.GetTorrent(hash)
	if owner == nil {
		var err error
		owner, err = bt.activateSavedTorrent(ctx, hash)
		if err != nil {
			return err
		}
	}
	owner.muTorrent.Lock()
	if err := ctx.Err(); err != nil {
		owner.muTorrent.Unlock()
		return err
	}
	native := owner.Torrent
	if native == nil || owner.Stat == state.TorrentClosed {
		owner.muTorrent.Unlock()
		return ErrManualCacheUnavailable
	}
	owner.manualActive.Store(true)
	owner.muTorrent.Unlock()
	defer owner.manualActive.Store(false)

	m := &bt.manual
	m.pinOwner(hash, owner)
	if index == 0 {
		m.mu.Lock()
		idleTimeout := m.idleTimeout
		m.mu.Unlock()
		if err := waitManualCacheInfo(ctx, native, idleTimeout); err != nil {
			return err
		}
		return m.expandActive(ctx, hash, manualCacheFileCount(native.Info()), owner)
	}
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	store, err := m.openStore(true)
	backing, capacity, idleTimeout := m.storage, m.capacity, m.idleTimeout
	m.mu.Unlock()
	if err != nil {
		return fmt.Errorf("open manual cache: %w", err)
	}
	if store == nil || backing == nil {
		return ErrManualCacheUnavailable
	}
	return runManualCacheJob(ctx, owner, native, backing, store, index, capacity, idleTimeout, progress)
}

func runManualCacheJob(ctx context.Context, owner *Torrent, tor *torrent.Torrent, backing *torrstor.Storage, store *manualcache.Store,
	index int, capacity int64, idleTimeout time.Duration, progress func(loaded, target int64)) error {
	if err := waitManualCacheInfo(ctx, tor, idleTimeout); err != nil {
		return err
	}
	cache := backing.GetCache(tor.InfoHash())
	if cache == nil || !owner.attachCache(tor, cache) {
		return errors.New("torrent closed during manual cache download")
	}
	settings.SaveTorrentMetadata(tor.InfoHash(), tor.Metainfo().InfoBytes)
	owner.muTorrent.Lock()
	if owner.Stat == state.TorrentAdded || owner.Stat == state.TorrentGettingInfo {
		owner.Stat = state.TorrentWorking
	}
	owner.muTorrent.Unlock()
	defer owner.AddExpiredTime(idleTimeout - time.Minute)
	err := downloadToManualCache(ctx, tor, cache, store, index, capacity, idleTimeout, progress)
	if errors.Is(err, errManualPieceHandoff) {
		// Discard native dirty-block records before a later queued job reuses
		// the torrent. Shutdown waits for this job without the server lock.
		owner.Close()
	}
	return err
}

func waitManualCacheInfo(ctx context.Context, tor *torrent.Torrent, idleTimeout time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	metadataTimeout := time.NewTimer(idleTimeout)
	defer metadataTimeout.Stop()
	select {
	case <-tor.GotInfo():
		return ctx.Err()
	case <-tor.Closed():
		return errors.New("torrent closed during manual cache download")
	case <-metadataTimeout.C:
		return errors.New("timed out waiting for torrent metadata")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func downloadToManualCache(ctx context.Context, tor *torrent.Torrent, cache *torrstor.Cache, store *manualcache.Store,
	index int, capacity int64, idleTimeout time.Duration, progress func(loaded, target int64)) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	plan, err := planManualCache(tor.Info(), index, capacity)
	if err != nil {
		return err
	}
	if plan.size == 0 {
		progress(0, 0)
		return nil
	}
	download, err := store.Begin(tor.InfoHash(), plan.lengths)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, download.End()) }()

	var loaded int64
	progress(0, plan.size)
	for _, index := range plan.order {
		if err := ctx.Err(); err != nil {
			return err
		}
		length := plan.lengths[index]
		if store.Has(tor.InfoHash(), index, length) {
			if !tor.PieceState(index).Complete {
				tor.Piece(index).UpdateCompletion()
			}
		} else {
			if err := cacheManualPiece(ctx, tor, cache, store, download, index, length, idleTimeout); err != nil {
				return err
			}
		}
		loaded += length
		progress(loaded, plan.size)
	}
	return nil
}

func cacheManualPiece(ctx context.Context, tor *torrent.Torrent, cache *torrstor.Cache, store *manualcache.Store,
	download *manualcache.Download, index int, length int64, idleTimeout time.Duration) (err error) {
	if err := cache.BeginManualPiece(index, download); err != nil {
		return err
	}
	defer func() {
		cache.SetManualPriority(-1)
		if restoreErr := cache.EndManualPiece(index); restoreErr != nil {
			err = errors.Join(err, errManualPieceHandoff, restoreErr)
		}
	}()
	if store.Has(tor.InfoHash(), index, length) {
		return nil
	}
	changes := tor.SubscribePieceStateChanges()
	defer changes.Close()
	lastWrite := time.Now()
	cache.SetManualPriority(index)
	timer := time.NewTimer(idleTimeout)
	defer timer.Stop()
	closed := tor.Closed()
	for !store.Has(tor.InfoHash(), index, length) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-closed:
			return errors.New("torrent closed during manual cache download")
		case err := <-download.Errors():
			return err
		case _, ok := <-changes.Values:
			if !ok {
				return errors.New("torrent closed during manual cache download")
			}
		case <-timer.C:
			if written := cache.ManualPieceLastWrite(index); written.After(lastWrite) {
				lastWrite = written
			}
			remaining := time.Until(lastWrite.Add(idleTimeout))
			if remaining <= 0 {
				// Verification can finish as the timer fires.
				if store.Has(tor.InfoHash(), index, length) {
					return nil
				}
				return errManualPieceStalled
			}
			timer.Reset(remaining)
		}
	}
	return nil
}
