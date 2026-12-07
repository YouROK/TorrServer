package manualcache

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// Download is the storage for the single torrent managed by a manual cache job.
type Download struct {
	store    *Store
	hash     metainfo.Hash
	selected map[int]int64
	staged   map[int]int64
	rolling  bool // the complete selection does not fit and may evict its older pieces
	errors   chan error
	ending   bool
}

func (d *Download) OpenTorrent(info *metainfo.Info, hash metainfo.Hash) (storage.TorrentImpl, error) {
	s := d.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != d || d.ending {
		return nil, os.ErrClosed
	}
	if info == nil || hash != d.hash {
		return nil, os.ErrInvalid
	}
	for index, length := range d.selected {
		if index >= info.NumPieces() || info.Piece(index).Length() != length {
			return nil, os.ErrInvalid
		}
	}
	return d, nil
}

func (d *Download) Piece(m metainfo.Piece) storage.PieceImpl {
	index := m.Index()
	length := d.selected[index]
	if length != 0 && (m.Info == nil || index >= m.Info.NumPieces() || m.Length() != length) {
		length = 0
	}
	return &piece{download: d, key: pieceKey{d.hash, index}, length: length}
}

func (d *Download) Close() error {
	return d.End()
}

// Errors reports filesystem failures that could prevent the torrent client from completing a piece.
func (d *Download) Errors() <-chan error {
	return d.errors
}

func (d *Download) report(err error) error {
	if err != nil {
		select {
		case d.errors <- err:
		default:
		}
	}
	return err
}

// End releases the job's reservation and discards any pieces which failed verification or never finished downloading.
func (d *Download) End() error {
	s := d.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != d || s.closed {
		return nil
	}
	return d.endLocked()
}

func (d *Download) endLocked() error {
	d.ending = true
	var err error
	for index := range d.staged {
		err = errors.Join(err, d.discardStage(pieceKey{d.hash, index}))
	}
	if err == nil {
		d.store.active = nil
	}
	return err
}

func (d *Download) discardStage(key pieceKey) error {
	if _, ok := d.staged[key.index]; !ok {
		return nil
	}
	if err := d.store.removeFile(key.filename(stagingSuffix)); err != nil {
		return err
	}
	d.releaseStage(key.index)
	return nil
}

func (d *Download) releaseStage(index int) {
	d.store.reserved -= d.staged[index]
	delete(d.staged, index)
}

type piece struct {
	download *Download
	key      pieceKey
	length   int64
}

func (p *piece) ReadAt(b []byte, off int64) (int, error) {
	d := p.download
	s := d.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != d || d.ending {
		return 0, os.ErrClosed
	}
	if p.length == 0 {
		return 0, fs.ErrNotExist
	}
	if s.entries[p.key].matches(p.length) {
		return s.readComplete(p.key, p.length, b, off)
	}
	if _, ok := d.staged[p.key.index]; !ok {
		return 0, fs.ErrNotExist
	}
	file, err := s.root.Open(p.key.filename(stagingSuffix))
	if err != nil {
		return 0, err
	}
	defer file.Close()
	return file.ReadAt(b, off)
}

func (p *piece) WriteAt(b []byte, off int64) (int, error) {
	d := p.download
	s := d.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != d || d.ending {
		return 0, os.ErrClosed
	}
	if p.length == 0 || off < 0 || off > p.length || int64(len(b)) > p.length-off {
		return 0, os.ErrInvalid
	}
	if len(b) == 0 {
		return 0, nil
	}
	if s.entries[p.key].matches(p.length) {
		return 0, os.ErrPermission
	}
	file, err := p.openStage()
	if err != nil {
		return 0, d.report(err)
	}
	n, err := file.WriteAt(b, off)
	return n, d.report(errors.Join(err, file.Close()))
}

func (p *piece) openStage() (*os.File, error) {
	d := p.download
	s := d.store
	name := p.key.filename(stagingSuffix)
	flags := os.O_WRONLY
	reserved, exists := d.staged[p.key.index]
	if !exists {
		flags |= os.O_CREATE | os.O_EXCL
	}
	file, err := s.root.OpenFile(name, flags, 0o600)
	if err != nil {
		return nil, err
	}
	if reserved == 0 {
		// The empty file can be opened before eviction. Reserve the whole piece before writing its first byte.
		d.staged[p.key.index] = 0
		// This key can still have an invalid or wrong-sized completed file.
		// Reclaim that space before evicting unrelated pieces.
		if _, exists := s.entries[p.key]; exists {
			if err := s.remove(p.key); err != nil {
				return nil, errors.Join(err, file.Close(), d.discardStage(p.key))
			}
		}
		kept := d.selected
		if d.rolling {
			kept = nil
		}
		if err := s.makeSpace(p.length, kept, d.hash); err != nil {
			return nil, errors.Join(err, file.Close(), d.discardStage(p.key))
		}
		d.staged[p.key.index] = p.length
		s.reserved += p.length
	}
	return file, nil
}

// MarkComplete is called by the downloader after the torrent library has checked the piece hash.
func (p *piece) MarkComplete() error {
	d := p.download
	s := d.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != d || d.ending {
		return os.ErrClosed
	}
	if p.length == 0 {
		return os.ErrInvalid
	}
	if s.entries[p.key].matches(p.length) {
		return nil
	}
	if d.staged[p.key.index] != p.length {
		return d.report(fs.ErrNotExist)
	}
	name := p.key.filename(stagingSuffix)
	file, err := s.root.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return d.report(err)
	}
	info, err := file.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Size() != p.length) {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return d.report(err)
	}
	if err := s.root.Rename(name, p.key.filename(completeSuffix)); err != nil {
		return d.report(err)
	}
	d.releaseStage(p.key.index)
	if _, ok := s.entries[p.key]; ok {
		s.forget(p.key)
	}
	s.add(p.key, entry{length: p.length, accessed: time.Now()})
	return nil
}

func (p *piece) MarkNotComplete() error {
	d := p.download
	s := d.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != d || d.ending {
		return os.ErrClosed
	}
	if p.length == 0 {
		return nil
	}
	if err := d.discardStage(p.key); err != nil {
		return err
	}
	_, err := s.invalidate(p.key)
	return err
}

func (p *piece) Completion() storage.Completion {
	s := p.download.store
	s.mu.Lock()
	defer s.mu.Unlock()
	return storage.Completion{Ok: true, Complete: !s.closed && s.has(p.key, p.length)}
}
