package torrstor

import (
	"bytes"
	"crypto/sha1"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"server/log"
	"server/settings"
)

type DiskPiece struct {
	piece          *Piece
	name           string
	verifyOnRead   bool
	discardOnWrite bool

	mu sync.RWMutex
}

func NewDiskPiece(p *Piece) *DiskPiece {
	name := filepath.Join(settings.BTsets.TorrentsSavePath, p.cache.hash.HexString(), strconv.Itoa(p.Id))
	disk := &DiskPiece{piece: p, name: name}
	ff, err := os.Stat(name)
	if err == nil {
		// A resumed write can leave a sparse file whose size matches a piece.
		// Let the native client verify existing data asynchronously.
		if ff.Mode().IsRegular() && ff.Size() == p.cache.info.Piece(p.Id).Length() {
			disk.verifyOnRead = true
			p.Size = ff.Size()
			p.Accessed = ff.ModTime().Unix()
		} else {
			disk.discardOnWrite = true
		}
	}
	return disk
}

func (p *DiskPiece) WriteAt(b []byte, off int64) (n int, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	flags := os.O_RDWR | os.O_CREATE
	if p.verifyOnRead || p.discardOnWrite {
		flags |= os.O_TRUNC
	}
	ff, err := os.OpenFile(p.name, flags, 0o666)
	if err != nil {
		log.TLogln("Error open file:", err)
		return 0, err
	}
	defer ff.Close()
	if flags&os.O_TRUNC != 0 {
		p.verifyOnRead = false
		p.discardOnWrite = false
		p.piece.Size = 0
	}
	n, err = ff.WriteAt(b, off)

	p.piece.Size += int64(n)
	if p.piece.Size > p.piece.cache.pieceLength {
		p.piece.Size = p.piece.cache.pieceLength
	}
	p.piece.Accessed = time.Now().Unix()
	return
}

func (p *DiskPiece) ReadAt(b []byte, off int64) (n int, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.discardOnWrite {
		return 0, os.ErrNotExist
	}
	ff, err := os.OpenFile(p.name, os.O_RDONLY, 0o666)
	if os.IsNotExist(err) {
		p.verifyOnRead = false
		p.piece.Size = 0
		return 0, io.EOF
	}
	if err != nil {
		p.verifyOnRead = false
		log.TLogln("Error open file:", err)
		return 0, err
	}
	defer ff.Close()
	if p.verifyOnRead {
		// A reader that saw manual completion can reach this backing just
		// after manual eviction, before the client's own verification starts.
		meta := p.piece.cache.info.Piece(p.piece.Id)
		checksum := sha1.New()
		_, hashErr := io.CopyN(checksum, ff, meta.Length())
		want := meta.Hash()
		p.verifyOnRead = false
		if hashErr != nil || !bytes.Equal(checksum.Sum(nil), want[:]) {
			p.piece.Size = 0
			p.discardOnWrite = true
			return 0, os.ErrNotExist
		}
		p.piece.Complete = true
	}

	n, err = ff.ReadAt(b, off)

	p.piece.Accessed = time.Now().Unix()
	if int64(len(b))+off >= p.piece.Size {
		go p.piece.cache.cleanPieces()
	}
	return n, err
}

func (p *DiskPiece) Release() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.piece.Size = 0
	p.piece.Complete = false
	p.verifyOnRead = false
	p.discardOnWrite = false

	os.Remove(p.name)
}
