package torrstor

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/anacrolix/torrent"

	"server/log"
	"server/settings"
)

type Reader struct {
	torrent.Reader
	file  *torrent.File
	cache *Cache

	// The native reader has one position. Keep Reads and Seeks in order,
	// including when they are called concurrently with Close.
	operations sync.Mutex
	mu         sync.Mutex
	offset     int64
	readahead  int64
	lastAccess int64
	isUse      bool
	isClosed   bool
	inFlight   int
	ctx        context.Context
	cancel     context.CancelFunc
}

func newReader(file *torrent.File, cache *Cache) *Reader {
	ctx, cancel := context.WithCancel(context.Background())
	r := &Reader{
		Reader: file.NewReader(), file: file, cache: cache,
		ctx: ctx, cancel: cancel, isUse: true, lastAccess: time.Now().Unix(),
	}

	r.SetReadahead(0)

	cache.muReaders.Lock()
	if cache.isClosed.Load() {
		cache.muReaders.Unlock()
		r.Close()
		return nil
	}
	cache.readers[r] = struct{}{}
	cache.muReaders.Unlock()
	return r
}

func (r *Reader) Seek(offset int64, whence int) (n int64, err error) {
	r.operations.Lock()
	defer r.operations.Unlock()
	if !r.beginIO() {
		return 0, io.EOF
	}
	defer r.endIO()
	n, err = r.Reader.Seek(offset, whence)
	r.mu.Lock()
	r.offset = n
	r.mu.Unlock()
	return
}

func (r *Reader) Read(p []byte) (n int, err error) {
	if len(p) == 0 {
		return 0, nil
	}
	r.operations.Lock()
	defer r.operations.Unlock()
	if !r.beginIO() {
		return 0, io.EOF
	}
	defer r.endIO()
	r.mu.Lock()
	offset, ctx := r.offset, r.ctx
	r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// The native reader can return the remainder of a shared torrent piece
	// beyond the end of this file. Keep playback inside the selected file.
	remaining := r.file.Length() - offset
	if remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	if r.file.Torrent() != nil && r.file.Torrent().Info() != nil {
		n, err = r.Reader.ReadContext(ctx, p)
		r.mu.Lock()
		r.offset += int64(n)
		r.mu.Unlock()
		return n, err
	}
	log.TLogln("Torrent closed and readed")
	return 0, io.EOF
}

// SetContext ties reads to ctx. anacrolix Read waits with context.Background(): a read
// blocked on a piece no peer has yet only returns when the data arrives or the torrent
// closes, and closing the reader does not wake it. Until then the reader stays registered
// and keeps its piece priorities at the old position, e.g. after the player seeks and
// drops the connection. With a context the read returns ctx.Err() as soon as it is done.
func (r *Reader) SetContext(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.isClosed {
		r.cancel()
		r.ctx, r.cancel = context.WithCancel(ctx)
	}
}

func (r *Reader) SetReadahead(length int64) {
	if r.cache != nil {
		length = min(length, r.cache.GetCapacity())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isUse && !r.isClosed {
		r.Reader.SetReadahead(length)
	}
	r.readahead = length
}

func (r *Reader) Offset() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.offset
}

func (r *Reader) Readahead() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.readahead
}

func (r *Reader) Close() {
	r.mu.Lock()
	if r.isClosed {
		r.mu.Unlock()
		return
	}
	r.isClosed = true
	r.isUse = false
	r.cancel()
	r.mu.Unlock()
	r.operations.Lock()
	r.Reader.Close()
	r.operations.Unlock()
}

func (r *Reader) getPiecesRange() Range {
	startOff, endOff := r.getOffsetRange()
	return Range{r.getPieceNum(startOff), r.getPieceNum(endOff), r.file}
}

func (r *Reader) getReaderPiece() int {
	return r.getPieceNum(r.Offset())
}

func (r *Reader) getReaderRAHPiece() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.getPieceNum(r.offset + r.readahead)
}

func (r *Reader) getPieceNum(offset int64) int {
	return int((offset + r.file.Offset()) / r.cache.pieceLength)
}

func (r *Reader) getOffsetRange() (int64, int64) {
	prc := int64(settings.BTsets.ReaderReadAHead)
	readers := int64(max(r.cache.GetUseReaders(), 1))
	offset := r.Offset()
	capacity := r.cache.GetCapacity()

	beginOffset := offset - (capacity/readers)*(100-prc)/100
	endOffset := offset + (capacity/readers)*prc/100

	if beginOffset < 0 {
		beginOffset = 0
	}

	if endOffset > r.file.Length() {
		endOffset = r.file.Length()
	}
	return beginOffset, endOffset
}

func (r *Reader) checkReader() {
	canPark := r.cache.Readers() > 1
	r.mu.Lock()
	defer r.mu.Unlock()
	if canPark && time.Now().Unix() > r.lastAccess+60 {
		r.park()
	} else {
		r.resume()
	}
}

// beginIO claims the reader for one read or seek and resumes it if the sweep parked it.
// Registering under mu is what keeps readerOff from parking it until endIO.
func (r *Reader) beginIO() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isClosed {
		return false
	}
	r.inFlight++
	r.resume()
	return true
}

func (r *Reader) endIO() {
	r.mu.Lock()
	r.inFlight--
	r.lastAccess = time.Now().Unix()
	r.mu.Unlock()
}

func (r *Reader) inUse() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.isUse
}

// resume must be called with mu held.
func (r *Reader) resume() {
	if !r.isUse && !r.isClosed {
		if r.offset > 0 {
			r.Reader.Seek(r.offset, io.SeekStart)
		}
		r.Reader.SetReadahead(r.readahead)
		r.isUse = true
	}
}

// park must be called with mu held.
func (r *Reader) park() {
	// lastAccess is stamped only when a read returns, so a read blocked on the swarm makes a
	// busy reader look idle; seeking the anacrolix reader under it moves that read.
	if r.inFlight > 0 {
		return
	}
	if r.isUse {
		r.Reader.SetReadahead(0)
		r.isUse = false
		if r.offset > 0 {
			r.Reader.Seek(0, io.SeekStart)
		}
	}
}
