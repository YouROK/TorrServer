package torr

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"server/settings"
	"server/torr/storage/manualcache"
	"server/torr/storage/torrstor"
)

// The native reader checks availability before calling storage.ReadAt. Pause
// exactly between those operations to exercise eviction of an advertised piece.
type manualEvictionReadGate struct {
	armed       atomic.Bool
	entered     chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
}

func (g *manualEvictionReadGate) open() {
	g.releaseOnce.Do(func() { close(g.release) })
}

type manualEvictionGatedStorage struct {
	*torrstor.Storage
	gate *manualEvictionReadGate
}

func (s manualEvictionGatedStorage) OpenTorrent(info *metainfo.Info, hash metainfo.Hash) (storage.TorrentImpl, error) {
	impl, err := s.Storage.OpenTorrent(info, hash)
	if err != nil {
		return nil, err
	}
	return manualEvictionGatedTorrent{impl, s.gate}, nil
}

type manualEvictionGatedTorrent struct {
	storage.TorrentImpl
	gate *manualEvictionReadGate
}

func (t manualEvictionGatedTorrent) Piece(p metainfo.Piece) storage.PieceImpl {
	return manualEvictionGatedPiece{t.TorrentImpl.Piece(p), t.gate}
}

type manualEvictionGatedPiece struct {
	storage.PieceImpl
	gate *manualEvictionReadGate
}

func (p manualEvictionGatedPiece) ReadAt(b []byte, off int64) (int, error) {
	if p.gate.armed.CompareAndSwap(true, false) {
		close(p.gate.entered)
		<-p.gate.release
	}
	return p.PieceImpl.ReadAt(b, off)
}

func TestPlaybackHandlesManualEvictionDuringRead(t *testing.T) {
	for _, tc := range []struct {
		name     string
		withPeer bool
	}{
		{"redownload through the shared client", true},
		{"cancel while no peer is available", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initTestGlobals(t)
			oldPath := settings.BTsets.TorrentsSavePath
			settings.BTsets.TorrentsSavePath = t.TempDir()
			t.Cleanup(func() { settings.BTsets.TorrentsSavePath = oldPath })
			const pieceLength = 16 << 10
			data := bytes.Repeat([]byte{0x71}, pieceLength)
			info := metainfo.Info{Name: "eviction.bin", Length: pieceLength, PieceLength: pieceLength}
			var err error
			info.Pieces, err = metainfo.GeneratePieces(bytes.NewReader(data), pieceLength, nil)
			if err != nil {
				t.Fatal(err)
			}
			meta := metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
			hash := meta.HashInfoBytes()
			config := manualCachePeerConfig()
			var seed *torrent.Client
			var seeded *torrent.Torrent
			if tc.withPeer {
				seed, seeded, _ = startManualCacheTestSeed(t, config, &meta, data)
			}
			store, err := manualcache.Open(t.TempDir(), pieceLength)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			publish := func(hash metainfo.Hash) {
				t.Helper()
				d, err := store.Begin(hash, map[int]int64{0: pieceLength})
				if err != nil {
					t.Fatal(err)
				}
				p := d.Piece(info.Piece(0))
				if _, err := p.WriteAt(data, 0); err != nil {
					t.Fatal(err)
				}
				if err := p.MarkComplete(); err != nil {
					t.Fatal(err)
				}
				if err := d.End(); err != nil {
					t.Fatal(err)
				}
			}
			publish(hash)
			backing := torrstor.NewStorage(pieceLength)
			backing.SetManualStore(store)
			gate := &manualEvictionReadGate{entered: make(chan struct{}), release: make(chan struct{})}
			config.DefaultStorage = manualEvictionGatedStorage{backing, gate}
			client, err := torrent.NewClient(config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.Close)
			stop, flush := listenForManualEvictions(store, client)
			t.Cleanup(stop)
			tor, err := client.AddTorrent(&meta)
			if err != nil {
				t.Fatal(err)
			}
			<-tor.GotInfo()
			cache := backing.GetCache(hash)
			cache.SetTorrent(tor)
			if !tor.PieceState(0).Complete {
				t.Fatal("manual piece was not visible to the native client")
			}
			reader := cache.NewReader(tor.Files()[0])
			t.Cleanup(func() { cache.CloseReader(reader) })
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			t.Cleanup(cancel)
			reader.SetContext(ctx)
			type result struct {
				data []byte
				err  error
			}
			results := make(chan result, 1)
			finished := make(chan struct{})
			// Run before reader/client cleanup, including when an assertion fails
			// while storage is paused, so cleanup never waits on the closed gate.
			t.Cleanup(func() {
				gate.open()
				cancel()
				select {
				case <-finished:
				case <-time.After(3 * time.Second):
					t.Error("playback did not stop during cleanup")
				}
			})
			gate.armed.Store(true)
			go func() {
				defer close(finished)
				b, err := io.ReadAll(reader)
				results <- result{b, err}
			}()
			select {
			case <-gate.entered:
			case <-ctx.Done():
				t.Fatal("reader did not reach the storage gate")
			}
			publish(metainfo.HashBytes([]byte("other torrent")))
			if store.Has(hash, 0, pieceLength) {
				t.Fatal("the first torrent's piece was not evicted")
			}
			flush()
			if !tc.withPeer {
				cancel()
			}
			gate.open()
			if tc.withPeer {
				tor.AddClientPeer(seed)
			}
			select {
			case result := <-results:
				if tc.withPeer {
					if result.err != nil || !bytes.Equal(result.data, data) {
						t.Fatalf("read recovery returned %d bytes: %v", len(result.data), result.err)
					}
				} else if !errors.Is(result.err, context.Canceled) || len(result.data) != 0 {
					stats := tor.Stats()
					t.Fatalf("canceled read returned %d bytes (matches cached content: %t, ordinary cache: %d bytes, downloaded: %d bytes): %v",
						len(result.data), bytes.Equal(result.data, data), cache.GetState().Filled, stats.BytesReadUsefulData.Int64(), result.err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("native reader stalled after eviction")
			}
			if seeded != nil {
				stats := seeded.Stats()
				if sent := stats.BytesWrittenData.Int64(); sent != pieceLength {
					t.Fatalf("peer sent %d bytes after eviction, want %d", sent, pieceLength)
				}
			}
			if tor.PieceState(0).Complete != tc.withPeer || store.Has(hash, 0, pieceLength) {
				t.Fatal("native completion or ordinary fallback storage is incorrect")
			}
		})
	}
}
