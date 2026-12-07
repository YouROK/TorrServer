package torr

import (
	"context"
	"sync"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"server/torr/storage/manualcache"
)

type manualPieceChange struct {
	hash  metainfo.Hash
	index int
}

// Native verification holds the client lock when it writes the final piece.
// Only queue events from storage callbacks, then update native completion after
// the callback has returned and any storage locks have been released.
func listenForManualEvictions(store *manualcache.Store, client *torrent.Client) (stop context.CancelFunc, flush func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var pendingMu, applyMu sync.Mutex
	pending := make(map[manualPieceChange]struct{})
	wake := make(chan struct{}, 1)
	store.SetCompletionListener(func(hash metainfo.Hash, index int) {
		pendingMu.Lock()
		pending[manualPieceChange{hash, index}] = struct{}{}
		pendingMu.Unlock()
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	flush = func() {
		applyMu.Lock()
		defer applyMu.Unlock()
		pendingMu.Lock()
		changes := pending
		pending = make(map[manualPieceChange]struct{})
		pendingMu.Unlock()
		for change := range changes {
			if ctx.Err() != nil {
				return
			}
			if tor, ok := client.Torrent(change.hash); ok {
				select {
				case <-tor.GotInfo():
					if change.index >= 0 && change.index < tor.NumPieces() {
						piece := tor.Piece(change.index)
						piece.UpdateCompletion()
						// A manual copy can hide an unchecked regular disk
						// file when the torrent first opens.
						if !tor.PieceState(change.index).Ok {
							piece.VerifyData()
						}
					}
				default:
				}
			}
		}
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				flush()
			}
		}
	}()
	return cancel, flush
}
