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
	"golang.org/x/time/rate"

	"server/torr/storage/manualcache"
	"server/torr/storage/torrstor"
)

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
