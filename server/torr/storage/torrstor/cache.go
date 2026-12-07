package torrstor

import (
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent"

	"server/log"
	"server/settings"
	"server/torr/storage/state"
	"server/torr/utils"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

type Cache struct {
	storage.TorrentImpl
	storage *Storage

	capacity atomic.Int64
	hash     metainfo.Hash

	pieceLength int64
	pieceCount  int
	info        *metainfo.Info

	// pieces content is immutable after Init; muPieces guards the map
	// reference itself (nilled in Close), so holders of a snapshot may
	// safely iterate it without the lock
	pieces   map[int]*Piece
	muPieces sync.RWMutex

	readers   map[*Reader]struct{}
	muReaders sync.RWMutex

	isRemove atomic.Bool
	isClosed atomic.Bool
	muRemove sync.Mutex
	// muPrio serializes clearPriority and setLoadPriority so that the priority
	// reset of a reader that has just closed cannot wipe the priorities a
	// freshly created reader has already set.
	muPrio      sync.Mutex
	manualIndex int // guarded by muPrio; -1 when no manual piece is being requested
	torrent     atomic.Pointer[torrent.Torrent]
}

func NewCache(capacity int64, storage *Storage) *Cache {
	ret := &Cache{
		pieces:      make(map[int]*Piece),
		storage:     storage,
		readers:     make(map[*Reader]struct{}),
		manualIndex: -1,
	}
	ret.capacity.Store(capacity)

	return ret
}

func (c *Cache) Init(info *metainfo.Info, hash metainfo.Hash) {
	log.TLogln("Create cache for:", info.Name, hash.HexString())
	if c.GetCapacity() == 0 {
		c.capacity.Store(info.PieceLength * 4)
	}

	c.pieceLength = info.PieceLength
	c.pieceCount = info.NumPieces()
	c.hash = hash
	c.info = info

	if settings.BTsets.UseDisk {
		name := filepath.Join(settings.BTsets.TorrentsSavePath, hash.HexString())
		err := os.MkdirAll(name, 0o777)
		if err != nil {
			log.TLogln("Error create dir:", err)
		}
	}

	for i := 0; i < c.pieceCount; i++ {
		c.pieces[i] = NewPiece(i, c)
	}

	go c.priorityWatchdog()
}

// priorityWatchdog re-arms piece priorities while readers are active.
//
// setLoadPriority is only reached through the cache cleanup path, which is
// driven by piece reads and writes (see mempiece.go and diskpiece.go). Should
// priorities ever end up cleared while a reader still needs data, nothing is
// downloaded, so no piece I/O happens, so cleanup never runs and the
// priorities are never restored - the torrent stalls indefinitely with peers
// connected. Re-arming them periodically breaks that cycle regardless of how
// the priorities were lost.
func (c *Cache) priorityWatchdog() {
	for {
		time.Sleep(5 * time.Second)
		if c.isClosed.Load() {
			return
		}
		if c.torrent.Load() == nil {
			continue
		}
		if c.GetUseReaders() > 0 {
			c.getRemPieces()
		}
	}
}

func (c *Cache) SetTorrent(torr *torrent.Torrent) {
	if c == nil || torr == nil || c.isClosed.Load() {
		return
	}
	c.torrent.CompareAndSwap(nil, torr)
}

func (c *Cache) getPieces() map[int]*Piece {
	c.muPieces.RLock()
	defer c.muPieces.RUnlock()
	return c.pieces
}

func (c *Cache) readersSnapshot() []*Reader {
	c.muReaders.RLock()
	defer c.muReaders.RUnlock()
	list := make([]*Reader, 0, len(c.readers))
	for r := range c.readers {
		list = append(list, r)
	}
	return list
}

func (c *Cache) Piece(m metainfo.Piece) storage.PieceImpl {
	if val, ok := c.getPieces()[m.Index()]; ok {
		return val
	}
	return &PieceFake{}
}

func (c *Cache) Close() error {
	if !c.isClosed.CompareAndSwap(false, true) {
		return nil
	}
	if torr := c.torrent.Load(); torr != nil {
		log.TLogln("Close cache for:", torr.Name(), c.hash)
	} else {
		log.TLogln("Close cache for:", c.hash)
	}

	c.storage.removeCache(c)

	if settings.BTsets.RemoveCacheOnDrop {
		name := filepath.Join(settings.BTsets.TorrentsSavePath, c.hash.HexString())
		if name != "" && name != "/" {
			for _, v := range c.getPieces() {
				if v.dPiece != nil {
					os.Remove(v.dPiece.name)
				}
			}
			os.Remove(name)
		}
	}

	c.muReaders.Lock()
	c.readers = nil
	c.muReaders.Unlock()

	c.muPieces.Lock()
	c.pieces = nil
	c.muPieces.Unlock()

	utils.FreeOSMemGC()
	return nil
}

func (c *Cache) removePiece(piece *Piece) {
	if !c.isClosed.Load() {
		piece.Release()
	}
}

func (c *Cache) AdjustRA(readahead int64) {
	if c == nil {
		return
	}
	if settings.BTsets.CacheSize == 0 {
		c.capacity.Store(readahead * 3)
	}
	for _, r := range c.readersSnapshot() {
		r.SetReadahead(readahead)
	}
}

func (c *Cache) GetState() *state.CacheState {
	cState := new(state.CacheState)
	torr := c.torrent.Load()

	piecesState := make(map[int]state.ItemState, 0)
	var fill int64 = 0

	for _, p := range c.getPieces() {
		snapshot := p.snapshot()
		if snapshot.size > 0 {
			fill += snapshot.size
			var priority int
			if torr != nil {
				priority = int(torr.PieceState(p.Id).Priority)
			}
			piecesState[p.Id] = state.ItemState{
				Id:        p.Id,
				Size:      snapshot.size,
				Length:    c.pieceLength,
				Completed: snapshot.complete,
				Priority:  priority,
			}
		}
	}

	readersState := make([]*state.ReaderState, 0)

	for _, r := range c.readersSnapshot() {
		rng := r.getPiecesRange()
		pc := r.getReaderPiece()
		readersState = append(readersState, &state.ReaderState{
			Start:  rng.Start,
			End:    rng.End,
			Reader: pc,
		})
	}

	cState.Capacity = c.GetCapacity()
	cState.PiecesLength = c.pieceLength
	cState.PiecesCount = c.pieceCount
	cState.Hash = c.hash.HexString()
	cState.Filled = fill
	cState.Pieces = piecesState
	cState.Readers = readersState
	return cState
}

func (c *Cache) cleanPieces() {
	if c.isRemove.Load() || c.isClosed.Load() {
		return
	}

	// Protection against concurrent deletion
	if !c.muRemove.TryLock() {
		return // Cleanup is already in progress in another goroutine
	}
	defer c.muRemove.Unlock()

	c.isRemove.Store(true)
	defer func() { c.isRemove.Store(false) }()

	remPieces, filled := c.getRemPieces()
	if capacity := c.GetCapacity(); filled > capacity {
		rems := (filled-capacity)/c.pieceLength + 1
		for _, p := range remPieces {
			c.removePiece(p)
			rems--
			if rems <= 0 {
				utils.FreeOSMemGC()
				return
			}
		}
	}
}

// getRemPieces reports eviction candidates and their cache's allocated bytes.
// In RAM mode that includes whole piece buffers from the first written block.
func (c *Cache) getRemPieces() ([]*Piece, int64) {
	readers := c.readersSnapshot()

	// Collect read ranges from active readers
	ranges := make([]Range, 0)
	for _, r := range readers {
		r.checkReader()
		if r.inUse() {
			ranges = append(ranges, r.getPiecesRange())
		}
	}
	ranges = mergeRange(ranges)

	type candidate struct {
		piece *Piece
		state pieceSnapshot
	}
	candidates := make([]candidate, 0)
	fill := int64(0)

	// Determine which chunks can be deleted
	for id, p := range c.getPieces() {
		snapshot := p.snapshot()
		if snapshot.size > 0 {
			fill += snapshot.cost
		}
		if snapshot.size > 0 && !snapshot.manual && !inRanges(ranges, id) && !c.isIdInFileBE(ranges, id) {
			candidates = append(candidates, candidate{p, snapshot})
		}
	}

	c.clearPriority()
	c.setLoadPriority(ranges)

	// Complete pieces first, oldest first; a piece still downloading goes last. The torrent
	// client never re-requests chunks it has received, so evicting their bytes makes a
	// responsive reader that comes back to them read zeros.
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].state.complete != candidates[j].state.complete {
			return candidates[i].state.complete
		}
		return candidates[i].state.accessed < candidates[j].state.accessed
	})
	piecesRemove := make([]*Piece, len(candidates))
	for i, candidate := range candidates {
		piecesRemove[i] = candidate.piece
	}

	return piecesRemove, fill
}

func (c *Cache) setLoadPriority(ranges []Range) {
	torr := c.torrent.Load()
	readers := c.readersSnapshot()
	pieces := c.getPieces()
	if torr == nil || len(readers) == 0 || pieces == nil {
		return
	}
	c.muPrio.Lock()
	defer c.muPrio.Unlock()
	for _, r := range readers {
		if !r.inUse() {
			continue
		}
		if c.isIdInFileBE(ranges, r.getReaderPiece()) {
			continue
		}
		readerPos := r.getReaderPiece()
		readerRAHPos := r.getReaderRAHPiece()
		end := r.getPiecesRange().End
		count := settings.BTsets.ConnectionsLimit / len(readers) // max concurrent loading blocks
		limit := 0
		for i := max(readerPos, 0); i < min(end, c.pieceCount) && limit < count; i++ {
			// Completion releases p.mu before any native priority operations.
			// It includes verified manual pieces as well as ordinary cache data.
			complete := pieces[i].Completion().Complete
			if !complete {
				if i == readerPos {
					torr.Piece(i).SetPriority(torrent.PiecePriorityNow)
				} else if i == readerPos+1 {
					torr.Piece(i).SetPriority(torrent.PiecePriorityNext)
				} else if i > readerPos && i <= readerRAHPos {
					torr.Piece(i).SetPriority(torrent.PiecePriorityReadahead)
				} else if i > readerRAHPos && i <= readerRAHPos+5 && torr.PieceState(i).Priority != torrent.PiecePriorityHigh {
					torr.Piece(i).SetPriority(torrent.PiecePriorityHigh)
				} else if i > readerRAHPos+5 && torr.PieceState(i).Priority != torrent.PiecePriorityNormal {
					torr.Piece(i).SetPriority(torrent.PiecePriorityNormal)
				}
				limit++
			}
		}
	}
}

func (c *Cache) isIdInFileBE(ranges []Range, id int) bool {
	// keep 8/16 MB
	FileRangeNotDelete := int64(c.pieceLength)
	if FileRangeNotDelete < 8<<20 {
		FileRangeNotDelete = 8 << 20
	}

	for _, rng := range ranges {
		ss := int(rng.File.Offset() / c.pieceLength)
		se := int((rng.File.Offset() + FileRangeNotDelete) / c.pieceLength)

		es := int((rng.File.Offset() + rng.File.Length() - FileRangeNotDelete) / c.pieceLength)
		ee := int((rng.File.Offset() + rng.File.Length()) / c.pieceLength)

		if id >= ss && id < se || id > es && id <= ee {
			return true
		}
	}
	return false
}

//////////////////
// Reader section
////////

func (c *Cache) NewReader(file *torrent.File) *Reader {
	return newReader(file, c)
}

func (c *Cache) GetUseReaders() int {
	if c == nil {
		return 0
	}
	readers := 0
	for _, reader := range c.readersSnapshot() {
		if reader.inUse() {
			readers++
		}
	}
	return readers
}

func (c *Cache) Readers() int {
	if c == nil {
		return 0
	}
	c.muReaders.RLock()
	defer c.muReaders.RUnlock()
	return len(c.readers)
}

func (c *Cache) CloseReader(r *Reader) {
	r.cache.muReaders.Lock()
	delete(r.cache.readers, r)
	r.cache.muReaders.Unlock()
	// Reader.Close touches anacrolix internals, keep it outside muReaders
	r.Close()
	go c.getRemPieces()
}

func (c *Cache) clearPriority() {
	torr := c.torrent.Load()
	if torr == nil {
		return
	}
	// This used to sleep for a second before clearing priorities. A reader
	// created during that window could have its PiecePriorityNow/Next/Readahead
	// reset to None right after setLoadPriority had assigned them, starving the
	// player. A mutex provides the same ordering without the race window.
	c.muPrio.Lock()
	defer c.muPrio.Unlock()
	ranges := make([]Range, 0)
	for _, r := range c.readersSnapshot() {
		r.checkReader()
		if r.inUse() {
			ranges = append(ranges, r.getPiecesRange())
		}
	}
	ranges = mergeRange(ranges)

	for id := range c.getPieces() {
		if id != c.manualIndex && !inRanges(ranges, id) && torr.PieceState(id).Priority != torrent.PiecePriorityNone {
			torr.Piece(id).SetPriority(torrent.PiecePriorityNone)
		}
	}
}

// SetManualPriority requests one piece at the lowest download priority. The
// torrent client's playback readers can independently raise that priority.
func (c *Cache) SetManualPriority(index int) {
	c.muPrio.Lock()
	defer c.muPrio.Unlock()
	torr := c.torrent.Load()
	if torr == nil || c.isClosed.Load() || index < -1 || index >= c.pieceCount || c.manualIndex == index {
		return
	}
	if c.manualIndex >= 0 {
		waiting := false
		for _, reader := range c.readersSnapshot() {
			if reader.inUse() && inRanges([]Range{reader.getPiecesRange()}, c.manualIndex) {
				waiting = true
				break
			}
		}
		if !waiting {
			torr.Piece(c.manualIndex).SetPriority(torrent.PiecePriorityNone)
		}
	}
	c.manualIndex = index
	if index >= 0 {
		torr.DownloadPieces(index, index+1)
	}
}

func (c *Cache) GetCapacity() int64 {
	if c == nil {
		return 0
	}
	return c.capacity.Load()
}
