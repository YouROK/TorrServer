package torr

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/time/rate"

	"server/torr/storage/manualcache"
	"server/torr/storage/torrstor"
)

func TestManualCacheTimesOutWhileAnotherFilePlays(t *testing.T) {
	initTestGlobals(t)
	const pieceLength = 16 << 10
	const idleTimeout = 2 * time.Second
	data := append(bytes.Repeat([]byte{7}, pieceLength), bytes.Repeat([]byte{8}, pieceLength)...)
	info := metainfo.Info{Name: "show", PieceLength: pieceLength, Files: []metainfo.FileInfo{
		{Path: []string{"1.bin"}, Length: pieceLength},
		{Path: []string{"2.bin"}, Length: pieceLength},
	}}
	var err error
	info.Pieces, err = metainfo.GeneratePieces(bytes.NewReader(data), pieceLength, nil)
	if err != nil {
		t.Fatal(err)
	}
	metadata := &metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
	seedConfig := manualCachePeerConfig()
	seedConfig.DefaultStorage = manualCachePlaybackSeed{manualCacheSeed(data)}
	seedConfig.Seed = true
	seed, err := torrent.NewClient(seedConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(seed.Close)
	if _, err := seed.AddTorrent(metadata); err != nil {
		t.Fatal(err)
	}
	store, err := manualcache.Open(t.TempDir(), pieceLength)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	backing := torrstor.NewStorage(pieceLength)
	backing.SetManualStore(store)
	config := manualCachePeerConfig()
	config.DefaultStorage = backing
	client, err := torrent.NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	tor, err := client.AddTorrent(metadata)
	if err != nil {
		t.Fatal(err)
	}
	<-tor.GotInfo()
	cache := backing.GetCache(tor.InfoHash())
	cache.SetTorrent(tor)
	ctx, cancel := context.WithTimeout(context.Background(), 7*idleTimeout/4)
	done := make(chan error, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		<-finished
	})
	go func() {
		defer close(finished)
		done <- downloadToManualCache(ctx, tor, cache, store, 1, pieceLength, idleTimeout, func(int64, int64) {})
	}()
	check := time.NewTicker(5 * time.Millisecond)
	defer check.Stop()
	for tor.PieceState(0).Priority == torrent.PiecePriorityNone {
		select {
		case err := <-done:
			t.Fatalf("manual job ended before selecting its piece: %v", err)
		case <-ctx.Done():
			t.Fatal("manual job never selected its piece")
		case <-check.C:
		}
	}
	tor.AddClientPeer(seed)
	readSharedCacheFile(t, cache, tor.Files()[1], data[pieceLength:])
	if err := <-done; !errors.Is(err, errManualPieceStalled) {
		t.Fatalf("manual job returned %v, want stall timeout independent of playback", err)
	}
}

// The local peer can serve the second file, while the manual job waits for the first.
type manualCachePlaybackSeed struct{ manualCacheSeed }

func (s manualCachePlaybackSeed) OpenTorrent(*metainfo.Info, metainfo.Hash) (storage.TorrentImpl, error) {
	return s, nil
}

func (s manualCachePlaybackSeed) Piece(p metainfo.Piece) storage.PieceImpl {
	backing := s.manualCacheSeed.Piece(p)
	if p.Index() == 0 {
		return manualCacheIncompleteSeedPiece{backing}
	}
	return backing
}

type manualCacheIncompleteSeedPiece struct{ storage.PieceImpl }

func (manualCacheIncompleteSeedPiece) Completion() storage.Completion {
	return storage.Completion{Ok: true}
}

func TestSharedClientKeepsPartialPieceAfterManualCancellation(t *testing.T) {
	initTestGlobals(t)
	const pieceLength = 64 << 10
	const chunkLength = 16 << 10
	data := make([]byte, pieceLength)
	for i := range data {
		data[i] = byte(i % 251)
	}
	info := metainfo.Info{Name: "partial.bin", PieceLength: pieceLength, Length: pieceLength}
	var err error
	info.Pieces, err = metainfo.GeneratePieces(bytes.NewReader(data), pieceLength, nil)
	if err != nil {
		t.Fatal(err)
	}
	metadata := metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
	hash := metadata.HashInfoBytes()
	config := manualCachePeerConfig()
	newSeed := func(limiter *rate.Limiter) (*torrent.Client, func()) {
		seedConfig := *config
		seedConfig.DefaultStorage = manualCacheSeed(data)
		seedConfig.Seed = true
		if limiter != nil {
			seedConfig.UploadRateLimiter = limiter
		}
		seed, err := torrent.NewClient(&seedConfig)
		if err != nil {
			t.Fatal(err)
		}
		stop := sync.OnceFunc(seed.Close)
		t.Cleanup(stop)
		if _, err := seed.AddTorrent(&metadata); err != nil {
			t.Fatal(err)
		}
		return seed, stop
	}
	// This peer can send one chunk immediately, then has to wait 30 seconds.
	seed, stopSeed := newSeed(rate.NewLimiter(rate.Limit(chunkLength)/30, chunkLength))
	directory := t.TempDir()
	store, err := manualcache.Open(directory, pieceLength)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sharedStorage := torrstor.NewStorage(pieceLength)
	sharedStorage.SetManualStore(store)
	config.DefaultStorage = sharedStorage
	shared, err := torrent.NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	tor, err := shared.AddTorrent(&metadata)
	if err != nil {
		t.Fatal(err)
	}
	<-tor.GotInfo()
	cache := sharedStorage.GetCache(hash)
	if cache == nil {
		t.Fatal("no streaming cache for shared client")
	}
	cache.SetTorrent(tor)
	tor.AddClientPeer(seed)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- downloadToManualCache(ctx, tor, cache, store, 0, pieceLength, 6*time.Second, func(int64, int64) {})
	}()
	stage := filepath.Join(directory, "pieces-v1", hash.HexString()+"-0.part")
	check := time.NewTicker(5 * time.Millisecond)
	defer check.Stop()
	for {
		if fi, err := os.Stat(stage); err == nil && fi.Size() > 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("manual cache ended before staging a block: %v", err)
		case <-ctx.Done():
			t.Fatal("manual cache did not stage its first block")
		case <-check.C:
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("manual job returned %v, want cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("manual job did not stop after cancellation")
	}
	select {
	case <-tor.Closed():
		t.Fatal("canceling the manual job closed the shared torrent")
	default:
	}
	if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("manual staging file remains after cancellation: %v", err)
	}
	if filled := cache.GetState().Filled; filled != chunkLength {
		t.Errorf("ordinary cache kept %d bytes, want the %d-byte partial block", filled, chunkLength)
	}
	stopSeed()
	fastSeed, _ := newSeed(nil)
	tor.AddClientPeer(fastSeed)
	readSharedCacheFile(t, cache, tor.Files()[0], data)
	if !tor.PieceState(0).Complete || store.CachedBytes(hash) != 0 {
		t.Fatalf("ordinary stream did not finish the canceled manual piece: state=%+v manual bytes=%d", tor.PieceState(0), store.CachedBytes(hash))
	}
}
