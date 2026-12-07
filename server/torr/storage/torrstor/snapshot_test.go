package torrstor

import (
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

func TestCacheSnapshotsWhilePieceMetadataChanges(t *testing.T) {
	initTestSettings(t)
	const pieceLength = 64
	storage := NewStorage(pieceLength * 4)
	impl, err := storage.OpenTorrent(&metainfo.Info{
		Name: "snapshot", Length: pieceLength, PieceLength: pieceLength, Pieces: make([]byte, metainfo.HashSize),
	}, metainfo.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	cache := impl.(*Cache)
	t.Cleanup(func() { _ = cache.Close() })
	piece := cache.getPieces()[0]
	done := make(chan error, 1)
	go func() {
		data := make([]byte, pieceLength)
		for range 1000 {
			if _, err := piece.WriteAt(data, 0); err != nil {
				done <- err
				return
			}
			if err := piece.MarkComplete(); err != nil {
				done <- err
				return
			}
			if _, err := piece.ReadAt(data[:1], 0); err != nil {
				done <- err
				return
			}
			if err := piece.MarkNotComplete(); err != nil {
				done <- err
				return
			}
		}
		done <- piece.MarkComplete()
	}()
	for range 1000 {
		state := cache.GetState()
		if state.Filled < 0 || state.Filled > pieceLength {
			t.Errorf("inconsistent cache size during writes: %d", state.Filled)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	state := cache.GetState()
	if state.Filled != pieceLength || !state.Pieces[0].Completed {
		t.Fatalf("final snapshot lost verified metadata: %+v", state)
	}
}
