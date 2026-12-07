package torr

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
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

func TestSavedTorrentReactivationKeepsManualPriority(t *testing.T) {
	initTestGlobals(t)
	const pieceLength = 16 << 10
	bt := NewBTS()
	bt.storage = torrstor.NewStorage(pieceLength)
	config := manualCachePeerConfig()
	config.DefaultStorage = bt.storage
	client, err := torrent.NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	bt.client = client
	t.Cleanup(func() { client.Close() })

	info := metainfo.Info{Name: "manual-cache", Length: pieceLength, PieceLength: pieceLength, Pieces: make([]byte, metainfo.HashSize)}
	metadata := &metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
	spec := torrent.TorrentSpecFromMetaInfo(metadata)
	active, err := NewTorrent(spec, bt)
	if err != nil {
		t.Fatal(err)
	}
	if !active.WaitInfo() {
		t.Fatal("saved torrent metadata did not load")
	}
	active.cache.SetManualPriority(0)

	reopened, err := bt.activateSavedTorrent(context.Background(), spec.InfoHash)
	if err != nil {
		t.Fatal(err)
	}
	if reopened != active {
		t.Fatal("saved torrent did not reuse the active torrent")
	}
	addedAgain, err := NewTorrent(spec, bt)
	if err != nil {
		t.Fatal(err)
	}
	if addedAgain != active {
		t.Fatal("duplicate add did not reuse the active torrent")
	}
	if priority := active.PieceState(0).Priority; priority != torrent.PiecePriorityNormal {
		t.Fatalf("adding the active torrent again left priority %v, want normal", priority)
	}
}

func TestSharedClientManualCacheDownloadsStreamsAndSeeds(t *testing.T) {
	for _, useDisk := range []bool{false, true} {
		name := "RAM cache"
		if useDisk {
			name = "disk cache"
		}
		t.Run(name, func(t *testing.T) { testSharedClientManualCache(t, useDisk) })
	}
}

func testSharedClientManualCache(t *testing.T, useDisk bool) {
	initTestGlobals(t)
	oldUseDisk, oldPath := settings.BTsets.UseDisk, settings.BTsets.TorrentsSavePath
	t.Cleanup(func() { settings.BTsets.UseDisk, settings.BTsets.TorrentsSavePath = oldUseDisk, oldPath })
	settings.BTsets.UseDisk = useDisk
	settings.BTsets.TorrentsSavePath = t.TempDir()
	const pieceLength = 16 << 10
	const capacity = 4 * pieceLength
	data := make([]byte, 5*pieceLength)
	for i := range data {
		data[i] = byte(i/pieceLength + 1)
	}
	// The files are stored in lexical order, but the web list shows Episode 2 first.
	info := metainfo.Info{
		Name: "Show", PieceLength: pieceLength,
		Files: []metainfo.FileInfo{
			{Path: []string{"Episode 10.bin"}, Length: 2 * pieceLength},
			{Path: []string{"Episode 2.bin"}, Length: 3 * pieceLength},
		},
	}
	var err error
	info.Pieces, err = metainfo.GeneratePieces(bytes.NewReader(data), pieceLength, nil)
	if err != nil {
		t.Fatal(err)
	}
	metadata := metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}

	config := manualCachePeerConfig()
	seed, seeded, stopSeed := startManualCacheTestSeed(t, config, &metadata, data)
	store, err := manualcache.Open(t.TempDir(), capacity)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sharedStorage := torrstor.NewStorage(capacity)
	sharedStorage.SetManualStore(store)
	sharedConfig := *config
	sharedConfig.DefaultStorage = sharedStorage
	sharedConfig.NoUpload = false
	sharedConfig.Seed = true
	sharedConfig.DisableAcceptRateLimiting = true
	shared, err := torrent.NewClient(&sharedConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	stopNotifications, flushCompletions := listenForManualEvictions(store, shared)
	defer stopNotifications()
	sharedTorrent, err := shared.AddTorrent(&metadata)
	if err != nil {
		t.Fatal(err)
	}
	<-sharedTorrent.GotInfo()
	hash := sharedTorrent.InfoHash()
	cache := sharedStorage.GetCache(hash)
	if cache == nil {
		t.Fatal("no streaming cache for shared client")
	}
	cache.SetTorrent(sharedTorrent)
	sharedTorrent.AddClientPeer(seed)

	for _, job := range []struct {
		name         string
		fileIndex    int
		cachedPieces []int
		sentPieces   int64
		targetPieces int64
	}{
		{"one file", 2, []int{0, 1}, 2, 2},
		{"another file with eviction", 1, []int{1, 2, 3, 4}, 3, 3},
	} {
		if !t.Run(job.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			before := seeded.Stats()
			var loaded, target int64
			err := downloadToManualCache(ctx, sharedTorrent, cache, store, job.fileIndex, capacity, 8*time.Second,
				func(downloaded, planned int64) { loaded, target = downloaded, planned })
			if err != nil {
				t.Fatal(err)
			}
			flushCompletions()
			after := seeded.Stats()
			if sent, want := after.BytesWrittenData.Int64()-before.BytesWrittenData.Int64(), job.sentPieces*pieceLength; sent != want {
				t.Fatalf("seed uploaded %d bytes, want %d", sent, want)
			}
			want := int64(len(job.cachedPieces) * pieceLength)
			planned := job.targetPieces * pieceLength
			if cached := store.CachedBytes(hash); cached != want || loaded != planned || target != planned {
				t.Fatalf("cached=%d loaded=%d target=%d, want cached=%d and progress=%d", cached, loaded, target, want, planned)
			}
			got := make([]byte, pieceLength)
			for i := range info.NumPieces() {
				n, err := store.ReadAt(hash, i, got, 0)
				wantComplete := slices.Contains(job.cachedPieces, i)
				if complete := sharedTorrent.PieceState(i).Complete; complete != wantComplete {
					t.Errorf("shared client reports piece %d complete=%v, want %v", i, complete, wantComplete)
				}
				if !wantComplete {
					if !errors.Is(err, os.ErrNotExist) {
						t.Errorf("piece %d should be absent, read %d bytes with error %v", i, n, err)
					}
					continue
				}
				if err != nil || n != pieceLength || !bytes.Equal(got, data[i*pieceLength:(i+1)*pieceLength]) {
					t.Errorf("piece %d does not match the seed, read %d bytes with error %v", i, n, err)
				}
			}
			if filled := cache.GetState().Filled; filled != 0 {
				t.Errorf("manual download put %d bytes in the ordinary cache", filled)
			}
		}) {
			return
		}
	}

	t.Run("ordinary reader reuses disk pieces", func(t *testing.T) {
		before := seeded.Stats()
		readSharedCacheFile(t, cache, sharedTorrent.Files()[1], data[2*pieceLength:])
		after := seeded.Stats()
		if sent := after.BytesWrittenData.Int64() - before.BytesWrittenData.Int64(); sent != 0 {
			t.Errorf("streaming requested %d additional bytes from the original seed", sent)
		}
		if filled := cache.GetState().Filled; filled != 0 {
			t.Errorf("streaming copied %d bytes to the ordinary cache", filled)
		}
	})

	t.Run("native leecher receives disk pieces", func(t *testing.T) {
		leecherStorage := torrstor.NewStorage(5 * pieceLength)
		leecherConfig := *config
		leecherConfig.DefaultStorage = leecherStorage
		leecherConfig.NoUpload = true
		leecher, err := torrent.NewClient(&leecherConfig)
		if err != nil {
			t.Fatal(err)
		}
		defer leecher.Close()
		leecherTorrent, err := leecher.AddTorrent(&metadata)
		if err != nil {
			t.Fatal(err)
		}
		<-leecherTorrent.GotInfo()
		leecherCache := leecherStorage.GetCache(hash)
		if leecherCache == nil {
			t.Fatal("no cache for downloading peer")
		}
		leecherCache.SetTorrent(leecherTorrent)
		before := sharedTorrent.Stats()
		leecherTorrent.AddClientPeer(shared)
		readSharedCacheFile(t, leecherCache, leecherTorrent.Files()[1], data[2*pieceLength:])
		after := sharedTorrent.Stats()
		if sent := after.BytesWrittenData.Int64() - before.BytesWrittenData.Int64(); sent != 3*pieceLength {
			t.Errorf("shared client uploaded %d bytes, want %d", sent, 3*pieceLength)
		}
		if filled := cache.GetState().Filled; filled != 0 {
			t.Errorf("seeding copied %d bytes to the ordinary cache", filled)
		}
	})

	stopSeed()
	t.Run("HTTP range fits a disk-only suffix with no seed", func(t *testing.T) {
		// Episode 10 is only partially cached. Disconnecting the only seed
		// prevents the streaming reader's normal readahead from filling its prefix.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		file := sharedTorrent.Files()[0]
		reader := cache.NewReader(file)
		if reader == nil {
			t.Fatal("failed to create a normal streaming reader")
		}
		defer cache.CloseReader(reader)
		reader.SetContext(ctx)
		reader.SetReadahead(0)
		request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/stream", nil)
		request.Header.Set("Range", "bytes=16397-20479")
		response := httptest.NewRecorder()
		http.ServeContent(response, request, file.DisplayPath(), time.Time{}, newBufferedStreamReader(reader, 1<<20))
		if response.Code != http.StatusPartialContent || response.Header().Get("Content-Range") != "bytes 16397-20479/32768" ||
			!bytes.Equal(response.Body.Bytes(), data[16397:20480]) {
			t.Errorf("cached suffix response: status=%d range=%q bytes=%d", response.Code, response.Header().Get("Content-Range"), response.Body.Len())
		}
		if filled := cache.GetState().Filled; filled != 0 {
			t.Errorf("range read copied %d bytes to the ordinary cache", filled)
		}
	})

	if err := store.Clear(hash); err != nil {
		t.Fatal(err)
	}
	flushCompletions()
	for i := range info.NumPieces() {
		if sharedTorrent.PieceState(i).Complete {
			t.Errorf("shared client still reports disk piece %d after clearing", i)
		}
	}

	seed, seeded, _ = startManualCacheTestSeed(t, config, &metadata, data)
	sharedTorrent.AddClientPeer(seed)
	if !t.Run("manual fill reuses verified ordinary pieces", func(t *testing.T) {
		readSharedCacheFile(t, cache, sharedTorrent.Files()[0], data[:2*pieceLength])
		if filled := cache.GetState().Filled; filled != 2*pieceLength {
			t.Fatalf("ordinary cache contains %d bytes, want %d", filled, 2*pieceLength)
		}
		before := seeded.Stats()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := downloadToManualCache(ctx, sharedTorrent, cache, store, 2, capacity, 4*time.Second, func(int64, int64) {}); err != nil {
			t.Fatal(err)
		}
		if cached := store.CachedBytes(hash); cached != 2*pieceLength {
			t.Errorf("manual cache contains %d bytes copied from the ordinary cache, want %d", cached, 2*pieceLength)
		}
		after := seeded.Stats()
		if sent := after.BytesWrittenData.Int64() - before.BytesWrittenData.Int64(); sent != 0 {
			t.Errorf("manual cache requested %d already downloaded bytes from seed", sent)
		}
	}) {
		return
	}

	t.Run("clear preserves verified ordinary copies", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := downloadToManualCache(ctx, sharedTorrent, cache, store, 0, capacity, 4*time.Second, func(int64, int64) {}); err != nil {
			t.Fatal(err)
		}
		if err := store.Clear(hash); err != nil {
			t.Fatal(err)
		}
		flushCompletions()
		for i := range info.NumPieces() {
			if complete := sharedTorrent.PieceState(i).Complete; complete != (i < 2) {
				t.Errorf("piece %d complete=%v after clear, want %v", i, complete, i < 2)
			}
		}
	})
}

func manualCachePeerConfig() *torrent.ClientConfig {
	config := torrent.NewDefaultClientConfig().SetListenAddr("127.0.0.1:0")
	config.NoDHT = true
	config.DisableTrackers = true
	config.DisablePEX = true
	config.DisableUTP = true
	config.DisableIPv6 = true
	config.NoDefaultPortForwarding = true
	return config
}

func startManualCacheTestSeed(t *testing.T, config *torrent.ClientConfig, metadata *metainfo.MetaInfo, data []byte) (*torrent.Client, *torrent.Torrent, func()) {
	t.Helper()
	seedConfig := *config
	seedConfig.DefaultStorage = manualCacheSeed(data)
	seedConfig.Seed = true
	seedConfig.DisableAcceptRateLimiting = true
	seed, err := torrent.NewClient(&seedConfig)
	if err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(seed.Close)
	t.Cleanup(stop)
	seeded, err := seed.AddTorrent(metadata)
	if err != nil {
		t.Fatal(err)
	}
	return seed, seeded, stop
}

func readSharedCacheFile(t *testing.T, cache *torrstor.Cache, file *torrent.File, want []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reader := cache.NewReader(file)
	if reader == nil {
		t.Fatal("failed to create a normal streaming reader")
	}
	defer cache.CloseReader(reader)
	reader.SetContext(ctx)
	reader.SetReadahead(0)
	got, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("read %d bytes with error %v, want %d matching bytes", len(got), err, len(want))
	}
}

type manualCacheSeed []byte

func (s manualCacheSeed) OpenTorrent(*metainfo.Info, metainfo.Hash) (storage.TorrentImpl, error) {
	return s, nil
}

func (s manualCacheSeed) Piece(p metainfo.Piece) storage.PieceImpl {
	start := p.Offset()
	return manualCacheSeedPiece{bytes.NewReader(s[start : start+p.Length()])}
}

func (manualCacheSeed) Close() error { return nil }

type manualCacheSeedPiece struct{ *bytes.Reader }

func (manualCacheSeedPiece) WriteAt([]byte, int64) (int, error) { return 0, os.ErrPermission }
func (manualCacheSeedPiece) MarkComplete() error                { return nil }
func (manualCacheSeedPiece) MarkNotComplete() error             { return nil }
func (manualCacheSeedPiece) Completion() storage.Completion {
	return storage.Completion{Complete: true, Ok: true}
}
