//go:build gst

package gstreamer

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func windowTestTask(r *fakePipelineRunner) *Task {
	t := &Task{runner: r, LastSentSegment: -1, Output: &OutputProfile{}, Config: Config{SegmentSeconds: 2}, Probe: ProbeInfo{DurationNS: 1510506667000}}
	t.window = newProfileWindow(t)
	t.profileActive.Store(true)
	return t
}
func TestProfileSeekGeneration(t *testing.T) {
	var jumps atomic.Int32
	r := &fakePipelineRunner{seek: func(s float64) bool { jumps.Add(1); return true }, getSegment: func(ctx context.Context, i, a int) (Segment, error) { return Segment{Header: []byte{byte(i)}}, nil }}
	task := windowTestTask(r)
	defer task.Dispose()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, i := range []int{0, 1, 390, 390, 391, 0, 1, 391} {
		seg, err := task.window.get(ctx, i)
		if err != nil || seg.Header[0] != byte(i) {
			t.Fatal(i, err)
		}
	}
	if jumps.Load() != 1 {
		t.Fatal(jumps.Load())
	}
	if _, err := task.window.get(ctx, 90); !errors.Is(err, errProfileBusy) {
		t.Fatal("unbounded seek", err)
	}
	task.window.mu.Lock()
	task.window.lastSeek = time.Time{}
	task.window.mu.Unlock()
	if _, err := task.window.get(ctx, 90); err != nil {
		t.Fatal(err)
	}
	task.window.mu.Lock()
	task.window.lastSeek = time.Time{}
	task.window.mu.Unlock()
	if _, err := task.window.get(ctx, 755); err != nil {
		t.Fatal(err)
	}
	if _, err := task.window.get(ctx, 756); err == nil {
		t.Fatal("out of range")
	}
}
func TestProfileIdle(t *testing.T) {
	r := &fakePipelineRunner{getSegment: func(ctx context.Context, i, a int) (Segment, error) { return Segment{Header: []byte{1}}, nil }}
	task := windowTestTask(r)
	defer task.Dispose()
	task.lastActive = time.Now().Add(-46 * time.Second)
	if !task.FreezeIfInactive(time.Now().Add(-45*time.Second)) || task.profileActive.Load() {
		t.Fatal("slot not released")
	}
}
func TestProfileCancel(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	r := &fakePipelineRunner{getSegment: func(ctx context.Context, i, a int) (Segment, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return Segment{}, ctx.Err()
	}}
	task := windowTestTask(r)
	defer task.Dispose()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-started; cancel() }()
	if _, err := task.window.get(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("still reading")
	}
}
func TestProfileReusedStorage(t *testing.T) {
	buf := []byte{0}
	r := &fakePipelineRunner{getSegment: func(ctx context.Context, i, a int) (Segment, error) {
		buf[0] = byte(i + 1)
		return Segment{Payloads: [][]byte{buf}}, nil
	}}
	task := windowTestTask(r)
	defer task.Dispose()
	seg, err := task.window.get(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	task.mu.Lock()
	defer task.mu.Unlock()
	if seg.Payloads[0][0] != 1 {
		t.Fatal("segment cache aliases producer memory")
	}
}

func TestProfileIdleAfterRunnerFailure(t *testing.T) {
	r := &fakePipelineRunner{}
	task := windowTestTask(r)
	defer task.Dispose()
	task.lastActive = time.Now().Add(-time.Minute)
	r.Frozen()
	task.FreezeIfInactive(time.Now().Add(-profileIdle))
	if task.profileActive.Load() {
		t.Fatal("expired frozen session retains its slot")
	}
}

func TestProfileSeekRejectsLateMissDuringLongPreroll(t *testing.T) {
	r := &fakePipelineRunner{}
	task := windowTestTask(r)
	defer task.Dispose()
	w := task.window
	w.cancel = func() {}
	w.first, w.next, w.wanted = 390, 391, 390
	w.running = true
	w.lastSeek = time.Now().Add(-3 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := w.get(ctx, 0); !errors.Is(err, errProfileBusy) || w.first != 390 {
		t.Fatal("late miss cancelled a pending seek", err)
	}
}

func TestProfileRejectsIncompatibleInit(t *testing.T) {
	task := windowTestTask(&fakePipelineRunner{})
	defer task.Dispose()
	task.variant = &HLSVariantInfo{Width: 5120, Height: 2560, Codecs: "hvc1"}
	task.initMP4 = []byte{1, 2, 3}
	task.setInitMP4([]byte{4, 5, 6})
	if task.variant == nil || task.variant.Width != 5120 || task.initMP4[0] != 1 {
		t.Fatal("profile replaced advertised init")
	}
}
