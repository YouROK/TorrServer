package torrstor

import (
	"errors"
	"io"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/storage"

	"server/settings"
	"server/torr/storage/manualcache"
)

type Piece struct {
	storage.PieceImpl `json:"-"`

	Id   int   `json:"-"`
	Size int64 `json:"size"`

	Complete bool  `json:"complete"`
	Accessed int64 `json:"accessed"`

	mPiece *MemPiece  `json:"-"`
	dPiece *DiskPiece `json:"-"`

	cache *Cache `json:"-"`

	// Hold mu while using or switching the storage backing a native write.
	// Native torrent methods must be called after releasing this lock.
	mu              sync.Mutex
	manual          *manualPiece
	lastManualWrite time.Time
}

func NewPiece(id int, cache *Cache) *Piece {
	p := &Piece{
		Id:    id,
		cache: cache,
	}

	if !settings.BTsets.UseDisk {
		p.mPiece = NewMemPiece(p)
	} else {
		p.dPiece = NewDiskPiece(p)
	}
	return p
}

type regularPiece interface {
	io.ReaderAt
	io.WriterAt
	Release()
}

// Select the regular backend the piece was created with. Checking the
// live UseDisk setting instead crashed the server when the setting was saved while a torrent
// was active: SetSettings switches BTsets first and drops torrents after, and in between the
// engine keeps writing and reading the old pieces, whose other backend is nil.
func (p *Piece) regular() regularPiece {
	if p.mPiece != nil {
		return p.mPiece
	}
	return p.dPiece
}

func (p *Piece) WriteAt(b []byte, off int64) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	manual := p.manual != nil
	if manual && p.manual.toDisk {
		n, err := p.manual.target.WriteAt(b, off)
		if err == nil && n == len(b) {
			p.manual.written[off] = int64(n)
			if n > 0 {
				p.lastManualWrite = time.Now()
			}
			return n, nil
		}
		if err == nil {
			err = io.ErrShortWrite
		}
		// The client records received blocks before calling storage. On a disk
		// error, move earlier blocks back and retain this block in the regular
		// backing so that its received-block map stays valid.
		if restoreErr := p.endManualLocked(); restoreErr != nil {
			return n, errors.Join(err, restoreErr)
		}
	}
	n, err := p.regular().WriteAt(b, off)
	if manual && n > 0 {
		p.lastManualWrite = time.Now()
	}
	return n, err
}

func (p *Piece) manualStore() *manualcache.Store {
	if p.cache.storage == nil || p.cache.info == nil {
		return nil
	}
	return p.cache.storage.manual.Load()
}

func (p *Piece) ReadAt(b []byte, off int64) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if store := p.manualStore(); store != nil {
		length := p.cache.info.Piece(p.Id).Length()
		if n, err := store.ReadPieceAt(p.cache.hash, p.Id, length, b, off); n != 0 || err == nil {
			return n, err
		}
	}
	if p.manual != nil && p.manual.toDisk {
		return p.manual.target.ReadAt(b, off)
	}
	return p.regular().ReadAt(b, off)
}

// memCost is what this piece costs the cache budget. In RAM mode that is the allocated buffer
// (a whole piece from the first written byte), not the bytes received; Size stays the logical
// downloaded size used for progress reporting. Disk pieces cost their file size.
// The caller must hold p.mu, before taking the regular backing's lock.
func (p *Piece) memCost() int64 {
	if p.mPiece != nil {
		return p.mPiece.allocated()
	}
	return p.Size
}

type pieceSnapshot struct {
	size, cost int64
	complete   bool
	accessed   int64
	manual     bool
}

// snapshot copies ordinary cache metadata without holding the piece lock
// across calls into the native client, which takes that lock during hashing.
func (p *Piece) snapshot() pieceSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	snapshot := pieceSnapshot{
		size: p.Size, complete: p.Complete, accessed: p.Accessed, manual: p.manual != nil,
	}
	if p.Size > 0 {
		snapshot.cost = p.memCost()
	}
	return snapshot
}

func (p *Piece) MarkComplete() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.manual != nil {
		if p.manual.toDisk {
			if err := p.manual.target.MarkComplete(); err != nil {
				if restoreErr := p.endManualLocked(); restoreErr != nil {
					return errors.Join(err, restoreErr)
				}
				p.Complete = true // the native client has already verified the restored bytes
				return err
			}
			p.manual = nil
			return nil
		}
		// A piece with earlier regular writes stays on that backing through
		// verification. Publish a verified disk copy without dropping it.
		p.Complete = true
		err := p.copyRegularToManual(p.manual.target)
		p.manual = nil
		return err
	}
	// Verification runs outside the native client lock. The data it hashed
	// may have been evicted before the client comes back to mark it complete.
	p.Complete = p.Size >= p.cache.info.Piece(p.Id).Length()
	return nil
}

func (p *Piece) MarkNotComplete() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.manual != nil && p.manual.toDisk {
		if err := p.manual.target.MarkNotComplete(); err != nil {
			return err
		}
		clear(p.manual.written)
		return nil
	}
	if store := p.manualStore(); store != nil {
		// Reads prefer the manual copy. A failed manual hash does not
		// invalidate data already verified on the regular backing.
		if invalidated, err := store.Invalidate(p.cache.hash, p.Id); invalidated {
			return err
		}
	}
	p.Complete = false
	return nil
}

func (p *Piece) Completion() storage.Completion {
	p.mu.Lock()
	defer p.mu.Unlock()
	complete := p.Complete
	if !complete {
		if store := p.manualStore(); store != nil {
			complete = store.Has(p.cache.hash, p.Id, p.cache.info.Piece(p.Id).Length())
		}
	}
	return storage.Completion{
		Complete: complete,
		Ok:       complete || p.dPiece == nil || !p.dPiece.verifyOnRead,
	}
}

func (p *Piece) Release() {
	p.mu.Lock()
	if p.manual != nil {
		p.mu.Unlock()
		return
	}
	p.regular().Release()
	p.mu.Unlock()
	torr := p.cache.torrent.Load()
	if torr == nil || p.cache.isClosed.Load() {
		return
	}
	p.cache.muPrio.Lock()
	if p.cache.manualIndex != p.Id {
		torr.Piece(p.Id).SetPriority(torrent.PiecePriorityNone)
	}
	p.cache.muPrio.Unlock()
	torr.Piece(p.Id).UpdateCompletion()
}
