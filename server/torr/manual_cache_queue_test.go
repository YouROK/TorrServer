package torr

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"server/torr/state"
	"server/torr/storage/manualcache"
	"server/torr/storage/torrstor"
)

type testedCacheRequest struct {
	hash  metainfo.Hash
	index int
}

func controlledManualCacheQueue(t *testing.T) (*manualCacheService, <-chan testedCacheRequest, chan<- struct{}) {
	t.Helper()
	starts, finish := make(chan testedCacheRequest, 16), make(chan struct{})
	service := &manualCacheService{run: func(ctx context.Context, hash metainfo.Hash, index int, _ func(int64, int64)) error {
		starts <- testedCacheRequest{hash, index}
		select {
		case <-finish:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	t.Cleanup(service.close)
	return service, starts, finish
}

func TestManualCacheWholeRequestFansOutAndDeduplicatesFiles(t *testing.T) {
	service, starts, finish := controlledManualCacheQueue(t)
	hash, other := metainfo.HashBytes([]byte("show")), metainfo.HashBytes([]byte("other"))
	owner := &Torrent{}
	for _, request := range []struct {
		hash         metainfo.Hash
		index, count int
		owner        *Torrent
	}{
		{hash, 2, 3, owner}, {other, 1, 1, nil}, {hash, 0, 3, owner},
		{hash, 0, 3, owner}, {hash, 1, 3, owner}, {hash, 2, 3, owner},
	} {
		if err := service.enqueue(request.hash, request.index, request.count, request.owner); err != nil {
			t.Fatal(err)
		}
	}
	waitForCacheRequest(t, starts, hash, 2)
	status, _ := service.snapshot(hash, 0, 0, 0)
	if !reflect.DeepEqual(status.Queued, map[int]int{1: 2, 3: 3}) || owner.manualRequests.Load() != 3 {
		t.Fatalf("whole request did not append missing files once: %+v, pins %d", status, owner.manualRequests.Load())
	}
	finish <- struct{}{}
	waitForCacheRequest(t, starts, other, 1)
	finish <- struct{}{}
	waitForCacheRequest(t, starts, hash, 1)
	finish <- struct{}{}
	waitForCacheRequest(t, starts, hash, 3)
	// Retrying the whole selection while its final child is running must not
	// enqueue files that already finished within the same request.
	if err := service.enqueue(hash, 0, 3, owner); err != nil {
		t.Fatal(err)
	}
	status, _ = service.snapshot(hash, 0, 0, 0)
	if len(status.Queued) != 0 || owner.manualRequests.Load() != 1 {
		t.Fatalf("whole retry recreated completed jobs: %+v, pins %d", status, owner.manualRequests.Load())
	}
}

func TestManualCacheMoveUsesGlobalWaitingPositions(t *testing.T) {
	service, starts, finish := controlledManualCacheQueue(t)
	hash, other := metainfo.HashBytes([]byte("show")), metainfo.HashBytes([]byte("other"))
	for _, request := range []testedCacheRequest{{hash, 1}, {hash, 2}, {other, 1}, {hash, 3}} {
		if err := service.enqueue(request.hash, request.index, 3, nil); err != nil {
			t.Fatal(err)
		}
	}
	waitForCacheRequest(t, starts, hash, 1)
	for _, move := range []struct {
		hash      metainfo.Hash
		index     int
		direction string
	}{
		{hash, 3, "up"}, {hash, 2, "down"}, {hash, 3, "up"}, {other, 1, "down"},
	} {
		if err := service.move(move.hash, move.index, move.direction); err != nil {
			t.Fatal(err)
		}
	}
	if err := service.move(hash, 1, "up"); !errors.Is(err, ErrManualCacheNotQueued) {
		t.Fatalf("moving the active file returned %v", err)
	}
	status, _ := service.snapshot(hash, 0, 0, 0)
	if !status.Running || *status.RunningIndex != 1 || !reflect.DeepEqual(status.Queued, map[int]int{3: 1, 2: 2}) {
		t.Fatalf("move did not preserve the active file: %+v", status)
	}
	for _, request := range []testedCacheRequest{{hash, 3}, {hash, 2}, {other, 1}} {
		finish <- struct{}{}
		waitForCacheRequest(t, starts, request.hash, request.index)
	}
}

func TestManualCacheMagnetFanoutKeepsPositionAndCompletedDeduplication(t *testing.T) {
	hash, other, last := metainfo.HashBytes([]byte("magnet")), metainfo.HashBytes([]byte("other")), metainfo.HashBytes([]byte("last"))
	starts, finish, metadata := make(chan testedCacheRequest, 16), make(chan struct{}), make(chan struct{})
	owner := &Torrent{}
	service := &manualCacheService{}
	service.run = func(ctx context.Context, hash metainfo.Hash, index int, _ func(int64, int64)) error {
		starts <- testedCacheRequest{hash, index}
		if index == 0 {
			select {
			case <-metadata:
				return service.expandActive(ctx, hash, 3, owner)
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		select {
		case <-finish:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	t.Cleanup(service.close)
	for _, request := range []testedCacheRequest{{hash, 2}, {other, 1}, {hash, 0}, {hash, 3}, {hash, 0}} {
		if err := service.enqueue(request.hash, request.index, 0, owner); err != nil {
			t.Fatal(err)
		}
	}
	waitForCacheRequest(t, starts, hash, 2)
	finish <- struct{}{}
	waitForCacheRequest(t, starts, other, 1)
	finish <- struct{}{}
	waitForCacheRequest(t, starts, hash, 0)
	if err := service.enqueue(last, 1, 1, nil); err != nil {
		t.Fatal(err)
	}
	close(metadata)
	waitForCacheRequest(t, starts, hash, 1)
	status, _ := service.snapshot(hash, 0, 0, 0)
	if !reflect.DeepEqual(status.Queued, map[int]int{3: 1}) || owner.manualRequests.Load() != 2 {
		t.Fatalf("magnet fanout duplicated an earlier completed file or lost pins: %+v, %d", status, owner.manualRequests.Load())
	}
	finish <- struct{}{}
	waitForCacheRequest(t, starts, hash, 3)
	finish <- struct{}{}
	waitForCacheRequest(t, starts, last, 1)
	if owner.manualRequests.Load() != 0 {
		t.Fatal("finished fanout retained its owner")
	}
}

func TestManualCacheConcurrentWholeAndFileRequestsAreAtomic(t *testing.T) {
	service, starts, _ := controlledManualCacheQueue(t)
	hash := metainfo.HashBytes([]byte("concurrent"))
	owner := &Torrent{}
	var requests sync.WaitGroup
	for i := 0; i < 80; i++ {
		requests.Add(1)
		go func(index int) {
			defer requests.Done()
			if err := service.enqueue(hash, index, 4, owner); err != nil {
				t.Errorf("enqueue: %v", err)
			}
		}(i % 5)
	}
	requests.Wait()
	select {
	case <-starts:
	case <-time.After(3 * time.Second):
		t.Fatal("no request started")
	}
	service.mu.Lock()
	indices := map[int]bool{service.job.index: true}
	for _, job := range service.pending {
		if indices[job.index] {
			t.Errorf("duplicate file %d", job.index)
		}
		indices[job.index] = true
	}
	service.mu.Unlock()
	if len(indices) != 4 || owner.manualRequests.Load() != 4 {
		t.Fatalf("concurrent requests produced %v, pins %d", indices, owner.manualRequests.Load())
	}
}

func TestManualCacheMagnetMetadataCreatesFileJobs(t *testing.T) {
	initTestGlobals(t)
	config := manualCachePeerConfig()
	config.DefaultStorage = torrstor.NewStorage(16)
	client, err := torrent.NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	info := metainfo.Info{Name: "magnet", PieceLength: 4, Pieces: make([]byte, 3*metainfo.HashSize),
		Files: []metainfo.FileInfo{{Path: []string{"Episode 1"}, Length: 4}, {Path: []string{"Episode 2"}, Length: 4}, {Path: []string{"Episode 3"}, Length: 4}}}
	metadata := bencode.MustMarshal(info)
	hash := metainfo.HashBytes(metadata)
	native, _, err := client.AddTorrentSpec(&torrent.TorrentSpec{InfoHash: hash})
	if err != nil {
		t.Fatal(err)
	}
	bt := NewBTS()
	bt.client = client
	owner := &Torrent{Torrent: native, bt: bt}
	bt.torrents[hash] = owner
	starts := make(chan testedCacheRequest, 4)
	bt.manual.idleTimeout = time.Second * 3
	bt.manual.run = func(ctx context.Context, hash metainfo.Hash, index int, progress func(int64, int64)) error {
		starts <- testedCacheRequest{hash, index}
		if index == 0 {
			return bt.runManualCacheRequest(ctx, hash, index, progress)
		}
		<-ctx.Done()
		return ctx.Err()
	}
	t.Cleanup(bt.manual.close)
	if err := bt.manual.enqueue(hash, 0, 0, nil); err != nil {
		t.Fatal(err)
	}
	waitForCacheRequest(t, starts, hash, 0)
	if err := bt.manual.enqueue(hash, 2, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := native.SetInfoBytes(metadata); err != nil {
		t.Fatal(err)
	}
	waitForCacheRequest(t, starts, hash, 1)
	status, _ := bt.manual.snapshot(hash, 0, 0, 0)
	if !reflect.DeepEqual(status.Queued, map[int]int{2: 1, 3: 2}) || owner.manualRequests.Load() != 3 {
		t.Fatalf("metadata did not produce one job per file: %+v, pins %d", status, owner.manualRequests.Load())
	}
	if err := bt.manual.cancelTorrent(hash, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if owner.manualRequests.Load() != 0 {
		t.Fatal("cancel retained activated torrent pins")
	}
}

func TestManualCacheWholeRequestQueueLimitIsAtomic(t *testing.T) {
	service, starts, _ := controlledManualCacheQueue(t)
	hash := metainfo.HashBytes([]byte("full"))
	if err := service.enqueue(hash, 1, 1, nil); err != nil {
		t.Fatal(err)
	}
	waitForCacheRequest(t, starts, hash, 1)
	owner := &Torrent{}
	other := metainfo.HashBytes([]byte("other"))
	if err := service.enqueue(other, 0, maxPendingManualCacheJobs+1, owner); !errors.Is(err, ErrManualCacheQueueFull) {
		t.Fatalf("oversized whole request returned %v", err)
	}
	status, _ := service.snapshot(other, 0, 0, 0)
	if status != nil || owner.manualRequests.Load() != 0 || len(service.pending) != 0 || service.whole[other] != nil {
		t.Fatalf("rejected fanout retained partial jobs: %+v, pins %d", status, owner.manualRequests.Load())
	}
}

func TestManualCacheReactivationTransfersOwnerPins(t *testing.T) {
	service, starts, _ := controlledManualCacheQueue(t)
	hash := metainfo.HashBytes([]byte("reactivated"))
	oldOwner, newOwner := &Torrent{}, &Torrent{}
	if err := service.enqueue(hash, 0, 3, oldOwner); err != nil {
		t.Fatal(err)
	}
	waitForCacheRequest(t, starts, hash, 1)
	service.pinOwner(hash, newOwner)
	if oldOwner.manualRequests.Load() != 0 || newOwner.manualRequests.Load() != 3 {
		t.Fatalf("reactivation did not transfer pins: old %d, new %d", oldOwner.manualRequests.Load(), newOwner.manualRequests.Load())
	}
	if err := service.cancelTorrent(hash, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if newOwner.manualRequests.Load() != 0 {
		t.Fatal("cancel retained transferred pins")
	}
}

func TestManualCacheCanceledMetadataCannotCreateLateFileJobs(t *testing.T) {
	hash := metainfo.HashBytes([]byte("canceled metadata"))
	owner := &Torrent{}
	starts, result := make(chan testedCacheRequest, 1), make(chan error, 1)
	service := &manualCacheService{}
	service.run = func(ctx context.Context, hash metainfo.Hash, index int, _ func(int64, int64)) error {
		starts <- testedCacheRequest{hash, index}
		<-ctx.Done()
		err := service.expandActive(ctx, hash, 3, owner)
		result <- err
		return err
	}
	t.Cleanup(service.close)
	if err := service.enqueue(hash, 0, 0, owner); err != nil {
		t.Fatal(err)
	}
	waitForCacheRequest(t, starts, hash, 0)
	if err := service.cancelTorrent(hash, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("late fanout returned %v", err)
	}
	if owner.manualRequests.Load() != 0 || len(service.pending) != 0 || service.whole[hash] != nil {
		t.Fatal("metadata cancellation retained jobs or owner pins")
	}
}

func TestManualCacheFanoutCancellationAndRestartReleaseAllPins(t *testing.T) {
	service, starts, _ := controlledManualCacheQueue(t)
	hash := metainfo.HashBytes([]byte("cancel"))
	owner := &Torrent{}
	if err := service.enqueue(hash, 0, 4, owner); err != nil {
		t.Fatal(err)
	}
	waitForCacheRequest(t, starts, hash, 1)
	if err := service.cancelTorrent(hash, func() error {
		if owner.manualRequests.Load() != 0 {
			t.Errorf("cancel did not release all fanout pins: %d", owner.manualRequests.Load())
		}
		if err := service.enqueue(hash, 2, 4, owner); !errors.Is(err, ErrManualCacheBusy) {
			t.Errorf("enqueue during cancel: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.enqueue(hash, 0, 4, owner); err != nil {
		t.Fatal(err)
	}
	waitForCacheRequest(t, starts, hash, 1)
	service.close()
	if owner.manualRequests.Load() != 0 {
		t.Fatal("shutdown retained fanout owner pins")
	}
	service.run = func(ctx context.Context, hash metainfo.Hash, index int, _ func(int64, int64)) error {
		<-ctx.Done()
		return ctx.Err()
	}
	if err := service.enqueue(hash, 0, 2, owner); err != nil {
		t.Fatal(err)
	}
	status, _ := service.snapshot(hash, 0, 0, 0)
	if !status.Running || !reflect.DeepEqual(status.Queued, map[int]int{2: 1}) || owner.manualRequests.Load() != 2 {
		t.Fatalf("restart retained the previous whole request: %+v, pins %d", status, owner.manualRequests.Load())
	}
}

func waitForCacheRequest(t *testing.T, starts <-chan testedCacheRequest, hash metainfo.Hash, index int) {
	t.Helper()
	select {
	case request := <-starts:
		if request != (testedCacheRequest{hash, index}) {
			t.Fatalf("started %v, want %v", request, testedCacheRequest{hash, index})
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued download did not start")
	}
}

func TestManualCacheDisconnectCancelsBeforeClosingClient(t *testing.T) {
	bt := localBTServer(t)

	info := metainfo.Info{Name: "disconnect", Length: 4, PieceLength: 4, Pieces: make([]byte, metainfo.HashSize)}
	metadata := &metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
	spec := torrent.TorrentSpecFromMetaInfo(metadata)
	owner, err := NewTorrent(spec, bt)
	if err != nil {
		t.Fatal(err)
	}
	starts := make(chan testedCacheRequest, 1)
	bt.manual.capacity = 16
	bt.manual.run = func(ctx context.Context, hash metainfo.Hash, index int, _ func(int64, int64)) error {
		starts <- testedCacheRequest{hash, index}
		<-ctx.Done()
		select {
		case <-owner.closed:
			t.Error("client closed before the active job could clean up")
		default:
		}
		return ctx.Err()
	}
	if err := bt.manual.enqueue(spec.InfoHash, 1, 1, owner); err != nil {
		t.Fatal(err)
	}
	waitForCacheRequest(t, starts, spec.InfoHash, 1)

	bt.Disconnect()
	if owner.manualRequests.Load() != 0 || owner.Status().Stat != state.TorrentClosed || bt.GetTorrent(spec.InfoHash) != nil {
		t.Fatal("disconnect retained an active torrent or a queue pin")
	}
	if status, _ := bt.manual.snapshot(spec.InfoHash, 0, 0, 0); status != nil {
		t.Fatalf("disconnect retained manual cache state: %+v", status)
	}
}

func TestManualCacheQueueRunsFIFOAndDeduplicates(t *testing.T) {
	first, second, third := metainfo.HashBytes([]byte("first")), metainfo.HashBytes([]byte("second")), metainfo.HashBytes([]byte("third"))
	starts := make(chan testedCacheRequest, 4)
	finish := make(chan error)
	service := &manualCacheService{
		run: func(ctx context.Context, hash metainfo.Hash, index int, progress func(int64, int64)) error {
			progress(2, 4)
			starts <- testedCacheRequest{hash, index}
			select {
			case err := <-finish:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
	t.Cleanup(service.close)
	owner := &Torrent{}
	for _, job := range []struct {
		hash  metainfo.Hash
		index int
		owner *Torrent
	}{
		{first, 1, owner}, {second, 2, nil}, {first, 3, owner}, {third, 1, nil},
		{first, 1, owner}, {second, 2, nil}, {first, 3, owner},
	} {
		if err := service.enqueue(job.hash, job.index, 0, job.owner); err != nil {
			t.Fatal(err)
		}
	}
	waitForCacheRequest(t, starts, first, 1)
	if owner.manualRequests.Load() != 2 {
		t.Fatal("duplicate or missing torrent pins")
	}
	status, _ := service.snapshot(first, 0, 0, 0)
	if !status.Running || status.RunningIndex == nil || *status.RunningIndex != 1 || status.Loaded != 2 ||
		!reflect.DeepEqual(status.Queued, map[int]int{3: 2}) {
		t.Fatalf("first torrent status = %+v", status)
	}
	status, _ = service.snapshot(second, 0, 0, 0)
	if status.Running || status.RunningIndex != nil || !reflect.DeepEqual(status.Queued, map[int]int{2: 1}) {
		t.Fatalf("second torrent status = %+v", status)
	}

	finish <- nil
	waitForCacheRequest(t, starts, second, 2)
	if owner.manualRequests.Load() != 1 {
		t.Fatal("the later same-owner job lost its pin")
	}
	finish <- errors.New("no peers")
	waitForCacheRequest(t, starts, first, 3)
	status, _ = service.snapshot(second, 0, 0, 0)
	if status == nil || status.Running || status.Error != "no peers" || status.RunningIndex != nil {
		t.Fatalf("finished failure was not retained: %+v", status)
	}
	if err := service.enqueue(second, 4, 0, nil); err != nil {
		t.Fatal(err)
	}
	status, _ = service.snapshot(second, 0, 0, 0)
	if status == nil || status.Error != "" || status.Target != 0 || !reflect.DeepEqual(status.Queued, map[int]int{4: 2}) {
		t.Fatalf("queued retry retained the earlier failure: %+v", status)
	}
	finish <- nil
	waitForCacheRequest(t, starts, third, 1)
	if owner.manualRequests.Load() != 0 {
		t.Fatal("the finished owner's pin was not released")
	}
}

func TestManualCacheQueueClearAndDropPreserveOtherJobs(t *testing.T) {
	first, second, dropped, last := metainfo.HashBytes([]byte("first")), metainfo.HashBytes([]byte("second")),
		metainfo.HashBytes([]byte("dropped")), metainfo.HashBytes([]byte("last"))
	store, err := manualcache.Open(t.TempDir(), 16)
	if err != nil {
		t.Fatal(err)
	}
	starts := make(chan testedCacheRequest, 4)
	flushing := make(chan struct{})
	releaseFlush := make(chan struct{})
	service := &manualCacheService{
		store: store,
		run: func(ctx context.Context, hash metainfo.Hash, index int, _ func(int64, int64)) error {
			starts <- testedCacheRequest{hash, index}
			<-ctx.Done()
			return ctx.Err()
		},
		flushNotify: func() {
			close(flushing)
			<-releaseFlush
		},
	}
	t.Cleanup(service.close)
	defer close(releaseFlush)
	for _, job := range []testedCacheRequest{{first, 1}, {dropped, 0}, {first, 2}, {second, 0}} {
		if err := service.enqueue(job.hash, job.index, 0, nil); err != nil {
			t.Fatal(err)
		}
	}
	waitForCacheRequest(t, starts, first, 1)
	if err := service.cancelTorrent(dropped, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	clearResult := make(chan error, 1)
	go func() { clearResult <- service.clear(first) }()
	select {
	case <-flushing:
	case <-time.After(3 * time.Second):
		t.Fatal("clear did not reach the completion flush")
	}
	if err := service.enqueue(last, 1, 0, nil); err != nil {
		t.Fatal(err)
	}
	status, _ := service.snapshot(last, 0, 0, 0)
	if status == nil || !reflect.DeepEqual(status.Queued, map[int]int{1: 2}) {
		t.Fatalf("queue after clearing and dropping: %+v", status)
	}
	if status, _ := service.snapshot(first, 0, 0, 0); status == nil || status.Running || len(status.Queued) != 0 ||
		status.Cached != 0 || status.Loaded != 0 || status.Target != 0 || status.Error != "" {
		t.Fatalf("clearing a torrent left requests queued: %+v", status)
	}
	select {
	case job := <-starts:
		t.Fatalf("job started while the cache clear was flushing: %v", job)
	default:
	}
	releaseFlush <- struct{}{}
	select {
	case err := <-clearResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("clear did not complete")
	}
	waitForCacheRequest(t, starts, second, 0)
}

func TestManualCacheQueueShutdownDiscardsPendingRequests(t *testing.T) {
	first, second := metainfo.HashBytes([]byte("first")), metainfo.HashBytes([]byte("second"))
	starts := make(chan testedCacheRequest, 2)
	canceled := make(chan struct{})
	release := make(chan struct{})
	service := &manualCacheService{
		run: func(ctx context.Context, hash metainfo.Hash, index int, _ func(int64, int64)) error {
			starts <- testedCacheRequest{hash, index}
			<-ctx.Done()
			close(canceled)
			<-release
			return ctx.Err()
		},
	}
	t.Cleanup(service.close)
	defer close(release)
	owner := &Torrent{}
	if err := service.enqueue(first, 0, 0, owner); err != nil {
		t.Fatal(err)
	}
	if err := service.enqueue(second, 0, 0, owner); err != nil {
		t.Fatal(err)
	}
	waitForCacheRequest(t, starts, first, 0)
	stopped := make(chan struct{})
	go func() {
		service.close()
		close(stopped)
	}()
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not cancel the active request")
	}
	if err := service.enqueue(second, 1, 0, owner); !errors.Is(err, ErrManualCacheUnavailable) {
		t.Fatalf("enqueue while shutdown waits returned %v", err)
	}
	if n := owner.manualRequests.Load(); n != 1 {
		t.Fatalf("shutdown should release pending pins immediately, got %d", n)
	}
	release <- struct{}{}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not finish")
	}
	if status, _ := service.snapshot(second, 0, 0, 0); status != nil || owner.manualRequests.Load() != 0 {
		t.Fatalf("shutdown retained a queue entry or owner pin: %+v, %d", status, owner.manualRequests.Load())
	}
	select {
	case job := <-starts:
		t.Fatalf("shutdown dispatched another job: %v", job)
	default:
	}
}
