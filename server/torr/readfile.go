package torr

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/anacrolix/torrent"

	"server/torr/state"
)

// ReadFile reads a small torrent file in full (e.g. subtitles).
// Unlike Stream() it does not mark the file as viewed and does not write HTTP headers.
// Files larger than maxSize are rejected. Reading is aborted when ctx is done.
func (t *Torrent) ReadFile(ctx context.Context, fileID int, maxSize int64) ([]byte, error) {
	if !t.GotInfo() {
		return nil, errors.New("torrent doesn't have info yet")
	}

	// Find the file as Stream() does: first by Id in the status, then by Path among the files.
	var stFile *state.TorrentFileStat
	for _, fileStat := range t.Status().FileStats {
		if fileStat.Id == fileID {
			stFile = fileStat
			break
		}
	}
	if stFile == nil {
		return nil, fmt.Errorf("file with id %v not found", fileID)
	}

	var file *torrent.File
	for _, tfile := range t.Files() {
		if tfile.Path() == stFile.Path {
			file = tfile
			break
		}
	}
	if file == nil {
		return nil, fmt.Errorf("file with id %v not found", fileID)
	}

	if file.Length() > maxSize {
		return nil, fmt.Errorf("file too large: %d bytes (max %d)", file.Length(), maxSize)
	}

	reader := t.NewReader(file)
	if reader == nil {
		return nil, errors.New("cannot create torrent reader")
	}
	defer t.CloseReader(reader)
	reader.SetContext(ctx)

	// Not SetResponsive() on purpose. A responsive reader returns chunks as soon as the client has
	// received them, without waiting for the whole piece to be complete and verified. If the cache
	// evicts an incomplete piece in the meantime (it does while a stream is playing and the cache
	// is full), the received chunks are gone from memory but the client still counts them as
	// received, so such a reader gets zeros. ReadFile needs the whole file to be valid, so it waits
	// for verified pieces instead.

	buf := make([]byte, file.Length())
	_, err := io.ReadFull(reader, buf)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return buf, err
}
