//go:build gst

package gstreamer

import (
	"context"
	"sync"
	"time"
)

const profileIdle = 45 * time.Second
const profileBytes = 96 << 20

// One producer owns the runner under Task.mu. Readers share immutable fragments
// and never hold a pipeline lock while writing to the network.
type profileWindow struct {
	task                                *Task
	mu                                  sync.Mutex
	changed                             chan struct{}
	cancel                              context.CancelFunc
	generation                          uint64
	lastSeek                            time.Time
	delivered                           bool
	cache                               map[int]Segment
	bytes, first, next, wanted, waiting int
	running                             bool
	failure                             error
}

func newProfileWindow(t *Task) *profileWindow {
	return &profileWindow{task: t, changed: make(chan struct{}), cache: make(map[int]Segment)}
}

func (w *profileWindow) notify() { close(w.changed); w.changed = make(chan struct{}) }

func (w *profileWindow) invalidate() {
	if w.cancel != nil {
		w.cancel()
	}
	w.generation++
	w.cancel = nil
	w.running = false
	w.waiting = 0
	w.failure = nil
	w.notify()
}

func (w *profileWindow) clear() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.invalidate()
	clear(w.cache)
	w.bytes = 0
	w.lastSeek = time.Time{}
}

func (w *profileWindow) prune() {
	for i, seg := range w.cache {
		// Preserve the previous seek's window briefly for late parallel requests.
		if (i < w.wanted-8 || i > w.wanted+14) && time.Since(w.lastSeek) >= 2*time.Second {
			delete(w.cache, i)
			w.bytes -= seg.Len()
		}
	}
}

func (w *profileWindow) get(ctx context.Context, index int) (Segment, error) {
	if err := w.task.validateSegmentIndex(index); err != nil {
		return Segment{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.task.IsDisposed() {
		return Segment{}, ErrTaskNotFound
	}
	if err := ctx.Err(); err != nil {
		return Segment{}, err
	}
	w.prune()
	if seg, ok := w.cache[index]; ok && (index < w.first || index > w.next+3) {
		return seg, nil
	}
	if w.cancel == nil || index < w.first || index > w.next+3 || index < w.next && w.cache[index].Empty() {
		if w.cancel != nil {
			if (!w.delivered && w.running) || time.Since(w.lastSeek) < 2*time.Second {
				return Segment{}, errProfileBusy
			}
			w.lastSeek = time.Now()
		}
		w.invalidate()
		w.delivered = false
		w.first = index
		w.wanted = index
		w.next = index
	}
	w.wanted = max(w.wanted, index)
	w.prune()
	if !w.running && w.failure == nil && w.task.validateSegmentIndex(w.next) == nil {
		if w.cancel != nil {
			w.cancel()
		}
		run, cancel := context.WithCancel(context.Background())
		w.cancel = cancel
		w.running = true
		go w.produce(run, w.generation)
	}
	generation := w.generation
	w.waiting++
	defer func() {
		if generation == w.generation {
			w.waiting--
			if w.waiting == 0 && (ctx.Err() != nil || w.failure != nil) {
				w.invalidate()
			}
		}
	}()
	need := max(index, w.first+2)
	for need > index && w.task.validateSegmentIndex(need) != nil {
		need--
	}
	for {
		if generation != w.generation {
			return Segment{}, errProfileBusy
		}
		if err := ctx.Err(); err != nil {
			return Segment{}, err
		}
		if seg, ok := w.cache[index]; ok && w.next > need {
			w.delivered = true
			return seg, nil
		}
		if w.failure != nil {
			return Segment{}, w.failure
		}
		if !w.running {
			return Segment{}, errProfileBusy
		}
		changed := w.changed
		w.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
		w.mu.Lock()
	}
}

func (w *profileWindow) produce(ctx context.Context, generation uint64) {
	for {
		w.mu.Lock()
		if w.generation != generation {
			w.mu.Unlock()
			return
		}
		i := w.next
		if i > w.wanted+14 || w.task.validateSegmentIndex(i) != nil {
			w.running = false
			w.notify()
			w.mu.Unlock()
			return
		}
		jump := i == w.first
		w.mu.Unlock()
		seg, err := w.read(ctx, i, jump)
		w.mu.Lock()
		if w.generation != generation {
			w.mu.Unlock()
			return
		}
		w.prune()
		if err == nil && seg.Empty() {
			err = ErrSegmentNotReady
		}
		size := seg.Len() - w.cache[i].Len()
		if err == nil && w.bytes+size > profileBytes {
			err = errProfileBusy
		}
		if err != nil {
			w.failure = err
			w.running = false
			w.notify()
			w.mu.Unlock()
			return
		}
		w.cache[i] = seg
		w.bytes += size
		w.next++
		w.notify()
		w.mu.Unlock()
	}
}

func (w *profileWindow) read(ctx context.Context, index int, jump bool) (Segment, error) {
	t := w.task
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Segment{}, err
	}
	if t.runner == nil || t.IsDisposed() {
		return Segment{}, ErrTaskNotFound
	}
	if jump && !t.runner.IsFrozen() && t.LastSentSegment >= 0 && index != t.LastSentSegment+1 {
		if err := t.seekToSegmentLocked(index); err != nil {
			return Segment{}, err
		}
		t.LastSentSegment = index - 1
	}
	ctx, cancel := context.WithTimeout(ctx, profileTimeout)
	defer cancel()
	seg, err := t.segmentLocked(ctx, index, t.Audio)
	if t.invalidInit.Load() {
		return Segment{}, ErrPipelineUnavailable
	}
	if err != nil {
		return Segment{}, err
	}
	// The MP4 reader releases its slices on the next pull. Own the data
	// before unlocking the runner, including the list of payloads.
	if seg.Len() > profileBytes {
		return Segment{}, errProfileBusy
	}
	seg.Header = append([]byte(nil), seg.Header...)
	payloads := make([][]byte, len(seg.Payloads))
	for i, p := range seg.Payloads {
		payloads[i] = append([]byte(nil), p...)
	}
	seg.Payloads = payloads
	return seg, nil
}
