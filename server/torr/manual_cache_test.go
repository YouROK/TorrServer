package torr

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"server/torr/storage/manualcache"
	cacheState "server/torr/storage/state"
)

func TestManualCachePlanUsesFileIDsAndFitsWholePieces(t *testing.T) {
	info := &metainfo.Info{
		Name: "Show", PieceLength: 4, Pieces: make([]byte, 7*metainfo.HashSize),
		Files: []metainfo.FileInfo{
			{Path: []string{"Episode 1.mkv"}, Length: 4},
			{Path: []string{"Episode 10.mkv"}, Length: 12},
			{Path: []string{"Episode 2.mkv"}, Length: 11},
		},
	}
	for _, tc := range []struct {
		name     string
		index    int
		capacity int64
		order    []int
		size     int64
	}{
		{"whole torrent including short last piece", 0, 27, []int{0, 4, 5, 6, 1, 2, 3}, 27},
		{"whole torrent exceeds the cache", 0, 10, []int{0, 4, 5, 6, 1, 2, 3}, 27},
		{"only the selected file", 2, 11, []int{4, 5, 6}, 11},
		{"complete plan of an oversized selected file", 2, 5, []int{4, 5, 6}, 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := planManualCache(info, tc.index, tc.capacity)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(plan.order, tc.order) || plan.size != tc.size {
				t.Fatalf("plan = %v, %d bytes; want %v, %d bytes", plan.order, plan.size, tc.order, tc.size)
			}
		})
	}
	if _, err := planManualCache(info, 4, 27); err == nil {
		t.Fatal("out-of-range file ID was accepted")
	}
	if _, err := planManualCache(info, 0, 3); err == nil {
		t.Fatal("cache smaller than the first piece was accepted")
	}
}

func TestManualCachePlanCountsSharedPieceOnce(t *testing.T) {
	info := &metainfo.Info{
		Name: "Torrent", PieceLength: 4, Pieces: make([]byte, 3*metainfo.HashSize),
		Files: []metainfo.FileInfo{
			{Path: []string{"a"}, Length: 6},
			{Path: []string{"b"}, Length: 3},
		},
	}
	plan, err := planManualCache(info, 0, 9)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.order, []int{0, 1, 2}) || plan.size != 9 {
		t.Fatalf("plan = %v, %d bytes; shared piece must be counted once", plan.order, plan.size)
	}
}

func TestManualCacheSnapshotUsesSavedTorrentGeometry(t *testing.T) {
	info := &metainfo.Info{Name: "media", PieceLength: 4, Length: 10, Pieces: make([]byte, 3*metainfo.HashSize)}
	infoBytes := bencode.MustMarshal(info)
	hash := metainfo.HashBytes(infoBytes)
	tor := &Torrent{TorrentSpec: &torrent.TorrentSpec{InfoHash: hash, InfoBytes: infoBytes}}
	if state := tor.CacheState(); state != nil {
		t.Fatal("a saved torrent should have no active cache")
	}
	count, length, last := tor.PieceGeometry()
	if count != 3 || length != 4 || last != 2 {
		t.Fatalf("saved piece geometry was %d, %d, %d", count, length, last)
	}

	store, err := manualcache.Open(t.TempDir(), 8)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	d, err := store.Begin(hash, map[int]int64{2: 2})
	if err != nil {
		t.Fatal(err)
	}
	piece := d.Piece(info.Piece(2))
	if _, err := piece.WriteAt([]byte("ab"), 0); err != nil {
		t.Fatal(err)
	}
	if err := piece.MarkComplete(); err != nil {
		t.Fatal(err)
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	service := &manualCacheService{store: store}
	status, pieces := service.snapshot(hash, count, length, last)
	if status == nil || status.Cached != 2 || len(pieces) != 1 || !pieces[2] {
		t.Fatalf("saved torrent manual cache snapshot: status=%+v, pieces=%v", status, pieces)
	}
}

func TestManualCacheReportsVerifiedFileBytesInDisplayOrder(t *testing.T) {
	info := &metainfo.Info{
		Name: "Show", PieceLength: 4, Pieces: make([]byte, 4*metainfo.HashSize),
		Files: []metainfo.FileInfo{
			{Path: []string{"Episode 10.mkv"}, Length: 3},
			{Path: []string{"Episode 2.mkv"}, Length: 2},
			{Path: []string{"Episode 4.mkv"}, Length: 3},
			{Path: []string{"Episode 3.mkv"}, Length: 1},
			{Path: []string{"Episode 9.mkv"}, Length: 4},
		},
	}
	infoBytes := bencode.MustMarshal(info)
	hash := metainfo.HashBytes(infoBytes)
	store, err := manualcache.Open(t.TempDir(), 16)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	d, err := store.Begin(hash, map[int]int64{0: 4, 1: 4, 2: 4, 3: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, index := range []int{0, 2, 3} {
		piece := d.Piece(info.Piece(index))
		if _, err := piece.WriteAt(make([]byte, info.Piece(index).Length()), 0); err != nil {
			t.Fatal(err)
		}
		if err := piece.MarkComplete(); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	tor := &Torrent{
		TorrentSpec: &torrent.TorrentSpec{InfoHash: hash, InfoBytes: infoBytes},
		bt:          &BTServer{manual: manualCacheService{store: store}},
	}
	st := &cacheState.CacheState{}
	tor.IncludeManualCache(st)
	// Natural file IDs are Episode 2, 3, 4, 9, and 10. Episode 4 lives wholly
	// in the missing piece, and the one-byte final piece belongs to Episode 9.
	want := map[int]int64{1: 1, 2: 1, 4: 4, 5: 3}
	if !reflect.DeepEqual(st.ManualFileBytes, want) {
		t.Fatalf("manual file bytes = %v, want %v", st.ManualFileBytes, want)
	}
	if st.ManualCache == nil || st.ManualCache.Cached != 9 || st.PiecesCount != 4 || st.PiecesLength != 4 {
		t.Fatalf("manual cache state for saved torrent: %+v", st)
	}
}

func TestManualCacheClearCancelsDownloadBeforeDeletingPieces(t *testing.T) {
	store, err := manualcache.Open(t.TempDir(), 8)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	hash := metainfo.HashBytes([]byte(t.Name()))
	download, err := store.Begin(hash, map[int]int64{0: 4, 1: 4})
	if err != nil {
		t.Fatal(err)
	}
	info := &metainfo.Info{Name: "media", PieceLength: 4, Length: 8, Pieces: make([]byte, 2*metainfo.HashSize)}
	piece := download.Piece(info.Piece(0))
	if _, err := piece.WriteAt([]byte("data"), 0); err != nil {
		t.Fatal(err)
	}
	if err := piece.MarkComplete(); err != nil {
		t.Fatal(err)
	}

	service := &manualCacheService{store: store}
	workerResult := make(chan error, 1)
	service.run = func(ctx context.Context, _ metainfo.Hash, _ int, _ func(int64, int64)) error {
		<-ctx.Done()
		workerResult <- download.End()
		return ctx.Err()
	}
	if err := service.enqueue(hash, 0, 0, nil); err != nil {
		t.Fatal(err)
	}
	clearResult := make(chan error, 1)
	go func() { clearResult <- service.clear(hash) }()
	select {
	case err := <-clearResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("clearing the manual cache did not stop the active download")
	}
	if err := <-workerResult; err != nil {
		t.Fatal(err)
	}
	if got := store.CachedBytes(hash); got != 0 {
		t.Fatalf("still have %d bytes after clearing the manual cache", got)
	}
	if status, pieces := service.snapshot(hash, 0, 0, 0); pieces != nil || status == nil || status.Running ||
		len(status.Queued) != 0 || status.Cached != 0 || status.Loaded != 0 || status.Target != 0 || status.Error != "" {
		t.Fatalf("cleared torrent still has manual cache status: %+v", status)
	}
}
