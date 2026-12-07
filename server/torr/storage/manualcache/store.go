// Package manualcache stores verified pieces downloaded by an explicit cache request.
package manualcache

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

const directory = "pieces-v1"
const completeSuffix = ".piece"
const stagingSuffix = ".part"
const invalidSuffix = ".invalid"

var (
	ErrBusy     = errors.New("a manual cache download is already running")
	ErrCapacity = errors.New("a torrent piece exceeds the manual cache limit; increase the manual cache size")
)

type pieceKey struct {
	hash  metainfo.Hash
	index int
}

func (k pieceKey) filename(suffix string) string {
	return k.hash.HexString() + "-" + strconv.Itoa(k.index) + suffix
}

func parsePieceFilename(name, suffix string) (key pieceKey, ok bool) {
	base, found := strings.CutSuffix(name, suffix)
	if !found || len(base) <= 2*metainfo.HashSize+1 || base[2*metainfo.HashSize] != '-' {
		return key, false
	}
	hash, index, _ := strings.Cut(base, "-")
	if key.hash.FromHexString(hash) != nil {
		return key, false
	}
	var err error
	key.index, err = strconv.Atoi(index)
	return key, err == nil && key.index >= 0 && key.filename(suffix) == name
}

type entry struct {
	length        int64
	accessed      time.Time
	order         uint64 // breaks timestamp ties on clocks with coarse resolution
	accessedDirty bool
	invalid       bool // data or an invalidation marker awaiting removal
}

func (e entry) matches(length int64) bool {
	return !e.invalid && e.length == length
}

type torrentEntries struct {
	bytes  int64
	pieces map[int]int64
}

type Store struct {
	mu       sync.Mutex
	root     *os.Root
	capacity int64
	entries  map[pieceKey]entry
	byHash   map[metainfo.Hash]*torrentEntries
	used     int64
	reserved int64
	evicted  int64
	accesses uint64
	active   *Download
	closed   bool

	completionListener func(metainfo.Hash, int)
}

// Open indexes completed pieces and cleans up interrupted and invalidated downloads.
func Open(path string, capacity int64) (*Store, error) {
	if path == "" || capacity <= 0 {
		return nil, os.ErrInvalid
	}
	name := filepath.Join(path, directory)
	if err := os.MkdirAll(name, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	s := &Store{
		root:     root,
		capacity: capacity,
		entries:  make(map[pieceKey]entry),
		byHash:   make(map[metainfo.Hash]*torrentEntries),
	}
	if err := s.load(); err != nil {
		root.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	files, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return err
	}
	// Load markers before indexing data, even when a failed removal left the
	// completed file looking intact.
	for _, file := range files {
		key, ok := parsePieceFilename(file.Name(), invalidSuffix)
		if !ok || !file.Type().IsRegular() {
			continue
		}
		info, err := file.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() && info.Size() == 0 {
			s.entries[key] = entry{invalid: true}
		}
	}
	for _, file := range files {
		if !file.Type().IsRegular() {
			continue
		}
		name := file.Name()
		if _, ok := parsePieceFilename(name, stagingSuffix); ok {
			if err := s.root.Remove(name); err != nil {
				return err
			}
			continue
		}
		key, ok := parsePieceFilename(name, completeSuffix)
		if !ok {
			continue
		}
		info, err := file.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 {
			continue
		}
		s.add(key, entry{length: info.Size(), accessed: info.ModTime(), invalid: s.entries[key].invalid})
	}
	for key, cached := range s.entries {
		if cached.invalid {
			// A locked file can survive a restart. Keep accounting for it
			// while serving only the remaining, verified entries.
			_ = s.remove(key)
		}
	}
	return s.makeSpace(0, nil, metainfo.Hash{})
}

// Begin records the pieces selected by a job. Incoming data claims disk space
// as it arrives. A selection larger than the cache uses rolling LRU eviction;
// only an individual piece must fit in the configured capacity.
func (s *Store) Begin(hash metainfo.Hash, pieces map[int]int64) (*Download, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, os.ErrClosed
	}
	if s.active != nil {
		if !s.active.ending {
			return nil, ErrBusy
		}
		if err := s.active.endLocked(); err != nil {
			return nil, err
		}
	}
	if len(pieces) == 0 {
		return nil, os.ErrInvalid
	}
	selected := make(map[int]int64, len(pieces))
	var total int64
	rolling := false
	for index, length := range pieces {
		if index < 0 || length <= 0 {
			return nil, os.ErrInvalid
		}
		if length > s.capacity {
			return nil, ErrCapacity
		}
		selected[index] = length
		if length > s.capacity-total {
			rolling = true
		} else {
			total += length
		}
	}
	d := &Download{
		store:    s,
		hash:     hash,
		selected: selected,
		rolling:  rolling,
		staged:   make(map[int]int64),
		errors:   make(chan error, 1),
	}
	s.active = d
	return d, nil
}

func (s *Store) makeSpace(needed int64, kept map[int]int64, hash metainfo.Hash) error {
	if needed <= s.capacity-s.used-s.reserved {
		return nil
	}
	candidates := make([]pieceKey, 0, len(s.entries))
	for key, cached := range s.entries {
		if key.hash != hash || !cached.matches(kept[key.index]) {
			candidates = append(candidates, key)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := s.entries[candidates[i]], s.entries[candidates[j]]
		if a.accessed.Equal(b.accessed) {
			return a.order < b.order
		}
		return a.accessed.Before(b.accessed)
	})
	var removeErr error
	for _, key := range candidates {
		length := s.entries[key].length
		if err := s.remove(key); err != nil {
			removeErr = errors.Join(removeErr, err)
		}
		s.evicted += length - s.entries[key].length
		if needed <= s.capacity-s.used-s.reserved {
			return nil
		}
	}
	if removeErr != nil {
		return removeErr
	}
	return ErrCapacity
}

func (s *Store) remove(key pieceKey) error {
	if err := s.removeFile(key.filename(completeSuffix)); err != nil {
		return err
	}
	invalid := s.entries[key].invalid
	s.forget(key)
	if invalid {
		if err := s.removeFile(key.filename(invalidSuffix)); err != nil {
			// The data is gone. Keep this key blocked until its marker is
			// cleaned up, so a new verified file survives the next reopen.
			s.entries[key] = entry{invalid: true}
			return err
		}
	}
	return nil
}

func (s *Store) removeFile(name string) error {
	info, err := s.root.Lstat(name)
	if err == nil && info.Mode().IsRegular() {
		err = s.root.Remove(name)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Store) add(key pieceKey, cached entry) {
	s.accesses++
	cached.order = s.accesses
	s.entries[key] = cached
	s.used += cached.length
	if cached.invalid {
		return
	}
	index := s.byHash[key.hash]
	if index == nil {
		index = &torrentEntries{pieces: make(map[int]int64)}
		s.byHash[key.hash] = index
	}
	index.bytes += cached.length
	index.pieces[key.index] = cached.length
}

func (s *Store) forget(key pieceKey) {
	cached, ok := s.entries[key]
	if !ok {
		return
	}
	s.used -= cached.length
	delete(s.entries, key)
	if !cached.invalid {
		s.reportUnavailable(key, cached.length)
	}
}

func (s *Store) reportUnavailable(key pieceKey, length int64) {
	index := s.byHash[key.hash]
	index.bytes -= length
	delete(index.pieces, key.index)
	if len(index.pieces) == 0 {
		delete(s.byHash, key.hash)
	}
	if s.completionListener != nil {
		s.completionListener(key.hash, key.index)
	}
}

// Invalidate discards a completed piece that failed verification. If removal
// fails, record that the file is invalid and keep counting it against capacity.
func (s *Store) Invalidate(hash metainfo.Hash, index int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, os.ErrClosed
	}
	return s.invalidate(pieceKey{hash, index})
}

func (s *Store) invalidate(key pieceKey) (bool, error) {
	cached, ok := s.entries[key]
	if !ok || cached.invalid {
		return false, nil
	}
	err := s.remove(key)
	if err != nil {
		cached.invalid = true
		s.entries[key] = cached
		s.reportUnavailable(key, cached.length)
		err = errors.Join(err, s.markInvalid(key))
	}
	return true, err
}

func (s *Store) markInvalid(key pieceKey) error {
	name := key.filename(invalidSuffix)
	file, err := s.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		info, statErr := s.root.Lstat(name)
		if statErr == nil && info.Mode().IsRegular() && info.Size() == 0 {
			return nil
		}
		return errors.Join(err, statErr)
	}
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

// SetCompletionListener reports when a verified piece ceases to be available.
// The listener runs under the store lock. It must return promptly and must not
// call the store or torrent client. A nil listener clears the subscription.
func (s *Store) SetCompletionListener(listener func(metainfo.Hash, int)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.completionListener = listener
}

// Has reports whether the expected verified piece is available for reading.
func (s *Store) Has(hash metainfo.Hash, index int, length int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.has(pieceKey{hash, index}, length)
}

func (s *Store) has(key pieceKey, length int64) bool {
	cached, ok := s.entries[key]
	return ok && cached.matches(length) && s.checkFile(key, cached) == nil
}

func (s *Store) checkFile(key pieceKey, cached entry) error {
	info, err := s.root.Lstat(key.filename(completeSuffix))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.forget(key)
		}
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != cached.length {
		_, err := s.invalidate(key)
		return errors.Join(fs.ErrNotExist, err)
	}
	return nil
}

// ReadAt exposes only completed pieces to readers of the streaming cache.
func (s *Store) ReadAt(hash metainfo.Hash, index int, p []byte, off int64) (int, error) {
	return s.readAt(pieceKey{hash, index}, 0, p, off)
}

// ReadPieceAt checks the torrent's expected piece length and reads the data
// under the same lock, so eviction cannot intervene between those operations.
func (s *Store) ReadPieceAt(hash metainfo.Hash, index int, length int64, p []byte, off int64) (int, error) {
	if length <= 0 {
		return 0, os.ErrInvalid
	}
	return s.readAt(pieceKey{hash, index}, length, p, off)
}

func (s *Store) readAt(key pieceKey, length int64, p []byte, off int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, os.ErrClosed
	}
	return s.readComplete(key, length, p, off)
}

func (s *Store) readComplete(key pieceKey, length int64, p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, os.ErrInvalid
	}
	cached, ok := s.entries[key]
	if !ok || cached.invalid || length != 0 && cached.length != length {
		return 0, fs.ErrNotExist
	}
	if err := s.checkFile(key, cached); err != nil {
		return 0, err
	}
	file, err := s.root.Open(key.filename(completeSuffix))
	if err != nil {
		_, invalidateErr := s.invalidate(key)
		return 0, errors.Join(err, invalidateErr)
	}
	n, err := file.ReadAt(p, off)
	file.Close()
	if errors.Is(err, io.EOF) && off+int64(n) < cached.length {
		err = fs.ErrNotExist // Truncated after the metadata check.
	}
	if err != nil && !errors.Is(err, io.EOF) {
		// The native reader retries using the store's completion state.
		// Revoke completion so it can recover when the file cannot be read.
		_, invalidateErr := s.invalidate(key)
		return 0, errors.Join(err, invalidateErr)
	}
	if n > 0 {
		cached.accessed = time.Now()
		cached.accessedDirty = true
		s.accesses++
		cached.order = s.accesses
		s.entries[key] = cached
	}
	return n, err
}

func (s *Store) CachedBytes(hash metainfo.Hash) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index := s.byHash[hash]; index != nil {
		return index.bytes
	}
	return 0
}

// Usage reports completed bytes, the independent server-wide limit, and bytes
// removed by capacity eviction since this store was opened. Staging data is
// reserved against the limit but is never reported as verified cache content.
func (s *Store) Usage() (used, capacity, evicted int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used, s.capacity, s.evicted
}

// Snapshot returns the verified bytes and piece indices for one torrent. It
// consults the in-memory index so API polling does not touch the filesystem.
// A zero piece count or piece length means geometry is unavailable.
func (s *Store) Snapshot(hash metainfo.Hash, pieceCount int, pieceLength, lastLength int64) (int64, map[int]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot(hash, pieceCount, pieceLength, lastLength)
}

// SnapshotWithUsage reports the torrent's pieces and global usage from one
// store state, even when another goroutine is evicting pieces.
func (s *Store) SnapshotWithUsage(hash metainfo.Hash, pieceCount int, pieceLength, lastLength int64) (int64, map[int]bool, int64, int64, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cached, pieces := s.snapshot(hash, pieceCount, pieceLength, lastLength)
	return cached, pieces, s.used, s.capacity, s.evicted
}

func (s *Store) snapshot(hash metainfo.Hash, pieceCount int, pieceLength, lastLength int64) (int64, map[int]bool) {
	index := s.byHash[hash]
	if s.closed || index == nil {
		return 0, nil
	}
	var bytes int64
	pieces := make(map[int]bool, len(index.pieces))
	for piece, length := range index.pieces {
		if pieceCount > 0 && pieceLength > 0 {
			if piece >= pieceCount || (piece < pieceCount-1 && length != pieceLength) {
				continue
			}
			if piece == pieceCount-1 && (length > pieceLength || (lastLength > 0 && length != lastLength)) {
				continue
			}
		}
		pieces[piece] = true
		bytes += length
	}
	if len(pieces) == 0 {
		return 0, nil
	}
	return bytes, pieces
}

// Clear removes the completed pieces of a torrent from the manual cache.
func (s *Store) Clear(hash metainfo.Hash) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return os.ErrClosed
	}
	if s.active != nil && s.active.hash == hash {
		if !s.active.ending {
			return ErrBusy
		}
		if err := s.active.endLocked(); err != nil {
			return err
		}
	}
	var err error
	for key := range s.entries {
		if key.hash == hash {
			err = errors.Join(err, s.remove(key))
		}
	}
	return err
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	var err error
	if s.active != nil {
		err = s.active.endLocked()
	}
	for key, cached := range s.entries {
		if cached.invalid {
			// A temporary sharing violation may have prevented removal earlier.
			removeErr := s.remove(key)
			if removeErr != nil && s.entries[key].length > 0 {
				removeErr = errors.Join(removeErr, s.markInvalid(key))
			}
			err = errors.Join(err, removeErr)
			continue
		}
		if !cached.accessedDirty {
			continue
		}
		// The store uses file modification times to reconstruct LRU on open.
		// Persist playback touches once per piece at shutdown.
		name := key.filename(completeSuffix)
		info, touchErr := s.root.Lstat(name)
		if touchErr == nil && info.Mode().IsRegular() && info.Size() == cached.length {
			touchErr = s.root.Chtimes(name, time.Time{}, cached.accessed)
		}
		if !errors.Is(touchErr, fs.ErrNotExist) {
			err = errors.Join(err, touchErr)
		}
	}
	s.closed = true
	return errors.Join(err, s.root.Close())
}
