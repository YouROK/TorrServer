package torr

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"server/settings"
	"server/torr/storage/manualcache"
	"server/torr/storage/torrstor"
)

func TestManualCacheRestartReadsSharedBoundaryWithoutPeers(t *testing.T) {
	initTestGlobals(t)
	oldPath, oldSettings := settings.Path, settings.BTsets
	settings.Path = t.TempDir()
	if err := settings.InitSets(false, false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		settings.CloseDB()
		settings.Path, settings.BTsets = oldPath, oldSettings
	})
	const pieceLength = 16 << 10
	data := bytes.Repeat([]byte("persisted boundary "), 3*pieceLength)
	data = data[:3*pieceLength]
	info := metainfo.Info{Name: "persisted", PieceLength: pieceLength, Files: []metainfo.FileInfo{
		{Path: []string{"a.bin"}, Length: pieceLength + 13},
		{Path: []string{"b.bin"}, Length: 2*pieceLength - 13},
	}}
	var err error
	info.Pieces, err = metainfo.GeneratePieces(bytes.NewReader(data), pieceLength, nil)
	if err != nil {
		t.Fatal(err)
	}
	metadata := metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
	hash := metadata.HashInfoBytes()
	settings.AddTorrent(&settings.TorrentDB{TorrentSpec: &torrent.TorrentSpec{InfoHash: hash}, Title: "Saved magnet"})
	directory := t.TempDir()
	config := manualCachePeerConfig()
	seed, _, stopSeed := startManualCacheTestSeed(t, config, &metadata, data)

	// Each pass constructs a new storage and native client. The second has no
	// source peer and learns completion entirely from the persisted disk pieces.
	for pass := range 2 {
		func() {
			store, err := manualcache.Open(directory, 2*pieceLength)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			backing := torrstor.NewStorage(pieceLength)
			backing.SetManualStore(store)
			clientConfig := *config
			clientConfig.DefaultStorage = backing
			client, err := torrent.NewClient(&clientConfig)
			if err != nil {
				t.Fatal(err)
			}
			bt := NewBTS()
			bt.client, bt.storage = client, backing
			defer bt.Disconnect()
			owner, err := NewTorrent(&torrent.TorrentSpec{InfoHash: hash}, bt)
			if err != nil {
				t.Fatal(err)
			}
			tor := owner.Torrent
			if pass == 0 {
				if tor.Info() != nil {
					t.Fatal("the saved magnet already has metadata")
				}
				tor.AddClientPeer(seed)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := runManualCacheJob(ctx, owner, tor, backing, store, 1, 2*pieceLength, 8*time.Second, func(int64, int64) {}); err != nil {
					t.Fatal(err)
				}
				if saved := GetTorrentDB(hash); saved == nil || saved.Title != "Saved magnet" || !bytes.Equal(saved.InfoBytes, metadata.InfoBytes) {
					t.Fatal("download did not preserve the learned metadata in the library")
				}
				stopSeed()
			} else {
				if tor.Info() == nil {
					t.Fatal("reopened magnet could not load its saved metadata without a peer")
				}
				for index := range info.NumPieces() {
					if got, want := tor.PieceState(index).Complete, index < 2; got != want {
						t.Fatalf("reopened native piece %d complete=%v, want %v", index, got, want)
					}
				}
				_, pieces := store.Snapshot(tor.InfoHash(), 3, pieceLength, pieceLength)
				fileBytes := manualFileBytes(&info, pieces)
				if fileBytes[1] != pieceLength+13 || fileBytes[2] != pieceLength-13 {
					t.Fatalf("shared boundary counted incorrectly: %v", fileBytes)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/stream", nil)
				req.Header.Set("Range", "bytes=16391-16396")
				resp := httptest.NewRecorder()
				if err := owner.Stream(1, req, resp); err != nil || resp.Code != http.StatusPartialContent ||
					!bytes.Equal(resp.Body.Bytes(), data[16391:16397]) {
					t.Fatalf("offline range returned status=%d bytes=%q error=%v", resp.Code, resp.Body.Bytes(), err)
				}
				stats := tor.Stats()
				if received := stats.BytesReadUsefulData.Int64(); received != 0 {
					t.Fatalf("offline disk playback received %d bytes from peers", received)
				}
				if filled := backing.GetCache(hash).GetState().Filled; filled != 0 {
					t.Fatalf("offline disk playback filled ordinary cache with %d bytes", filled)
				}
			}
		}()
		if pass == 0 {
			settings.CloseDB()
			if err := settings.InitSets(false, false); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestManualCacheOversizedFileDownloadsEveryPieceAndEvicts(t *testing.T) {
	initTestGlobals(t)
	const pieceLength = 16 << 10
	data := make([]byte, 5*pieceLength)
	for i := range data {
		data[i] = byte(i/pieceLength + 1)
	}
	info := metainfo.Info{Name: "large.bin", PieceLength: pieceLength, Length: int64(len(data))}
	var err error
	info.Pieces, err = metainfo.GeneratePieces(bytes.NewReader(data), pieceLength, nil)
	if err != nil {
		t.Fatal(err)
	}
	metadata := metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
	config := manualCachePeerConfig()
	seed, _, _ := startManualCacheTestSeed(t, config, &metadata, data)
	store, err := manualcache.Open(t.TempDir(), 2*pieceLength)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	backing := torrstor.NewStorage(pieceLength)
	backing.SetManualStore(store)
	config.DefaultStorage = backing
	client, err := torrent.NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	stopNotifications, flush := listenForManualEvictions(store, client)
	defer stopNotifications()
	tor, err := client.AddTorrent(&metadata)
	if err != nil {
		t.Fatal(err)
	}
	<-tor.GotInfo()
	cache := backing.GetCache(tor.InfoHash())
	cache.SetTorrent(tor)
	tor.AddClientPeer(seed)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	var loaded, target int64
	if err := downloadToManualCache(ctx, tor, cache, store, 1, 2*pieceLength, 8*time.Second,
		func(done, total int64) { loaded, target = done, total }); err != nil {
		t.Fatal(err)
	}
	flush()
	if loaded != int64(len(data)) || target != loaded {
		t.Fatalf("oversized job silently truncated: loaded=%d target=%d", loaded, target)
	}
	if got := store.CachedBytes(tor.InfoHash()); got != 2*pieceLength {
		t.Fatalf("cached=%d, want the two most recent pieces", got)
	}
	for index := range info.NumPieces() {
		if got, want := tor.PieceState(index).Complete, index >= 3; got != want {
			t.Errorf("piece %d complete=%v after eviction, want %v", index, got, want)
		}
	}
	_, pieces := store.Snapshot(tor.InfoHash(), 5, pieceLength, pieceLength)
	if got := manualFileBytes(&info, pieces)[1]; got != 2*pieceLength {
		t.Fatalf("oversized file progress=%d bytes, want 40%% retained", got)
	}
}
