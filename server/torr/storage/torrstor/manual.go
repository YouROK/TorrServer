package torrstor

import (
	"bytes"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/anacrolix/torrent/storage"

	"server/torr/storage/manualcache"
)

type manualPiece struct {
	target storage.PieceImpl
	toDisk bool
	// Offsets written by the native client, kept for an interrupted download.
	written map[int64]int64
}

// BeginManualPiece reserves the write route before the native client requests
// data. A piece with a regular write already in progress finishes there, then
// the verified data is copied to disk.
func (c *Cache) BeginManualPiece(index int, d *manualcache.Download) error {
	p := c.getPieces()[index]
	if p == nil || c.isClosed.Load() || c.info == nil || d == nil {
		return os.ErrInvalid
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.manual != nil {
		return manualcache.ErrBusy
	}
	p.lastManualWrite = time.Time{}
	target := d.Piece(c.info.Piece(index))
	if target.Completion().Complete {
		return nil
	}
	if p.Complete {
		return p.copyRegularToManual(target)
	}
	route := &manualPiece{target: target, toDisk: p.Size == 0}
	if route.toDisk {
		route.written = make(map[int64]int64)
	}
	p.manual = route
	return nil
}

// ManualPieceLastWrite reports progress made by the current write route.
func (c *Cache) ManualPieceLastWrite(index int) time.Time {
	p := c.getPieces()[index]
	if p == nil {
		return time.Time{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastManualWrite
}

// EndManualPiece detaches the manual job's write route before the job releases
// its staging files. The cache and the native client's received-block map must
// still agree, including for a partially downloaded piece.
func (c *Cache) EndManualPiece(index int) error {
	p := c.getPieces()[index]
	if p == nil {
		return nil // the native client closed this torrent and discarded its state
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.endManualLocked()
}

func (p *Piece) endManualLocked() error {
	if p.manual == nil {
		return nil
	}
	for off, length := range p.manual.written {
		n, err := io.CopyN(io.NewOffsetWriter(p.regular(), off), io.NewSectionReader(p.manual.target, off, length), length)
		delete(p.manual.written, off)
		if err != nil {
			p.manual.written[off+n] = length - n
			return fmt.Errorf("preserve incomplete piece %d: %w", p.Id, err)
		}
	}
	p.manual = nil
	return nil
}

func (p *Piece) copyRegularToManual(target storage.PieceImpl) error {
	meta := p.cache.info.Piece(p.Id)
	checksum := sha1.New()
	reader := io.NewSectionReader(p.regular(), 0, meta.Length())
	writer := io.MultiWriter(io.NewOffsetWriter(target, 0), checksum)
	if _, err := io.CopyN(writer, reader, meta.Length()); err != nil {
		return errors.Join(err, target.MarkNotComplete())
	}
	want := meta.Hash()
	if !bytes.Equal(checksum.Sum(nil), want[:]) {
		return errors.Join(fmt.Errorf("regular cache piece %d failed verification", p.Id), target.MarkNotComplete())
	}
	return target.MarkComplete()
}
