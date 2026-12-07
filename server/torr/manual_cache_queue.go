package torr

import (
	"context"
	"errors"
	"os"
	"slices"

	"github.com/anacrolix/torrent/metainfo"

	"server/log"
	cacheState "server/torr/storage/state"
)

const (
	maxPendingManualCacheJobs = 1024
	maxManualCacheResults     = 256
)

type manualCacheRunner func(context.Context, metainfo.Hash, int, func(int64, int64)) error

// fileCount is zero until metadata is available. A whole-torrent request then
// reserves a queue entry which expands at its original FIFO position.
func (m *manualCacheService) enqueue(hash metainfo.Hash, index, fileCount int, owner *Torrent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run == nil {
		return ErrManualCacheUnavailable
	}
	if m.blocked != nil && *m.blocked == hash {
		return ErrManualCacheBusy
	}
	if index < 0 || fileCount > 0 && index > fileCount {
		return os.ErrInvalid
	}
	if m.whole[hash] != nil || m.containsLocked(hash, index) {
		return nil
	}
	indices := []int{index}
	available := maxPendingManualCacheJobs - len(m.pending)
	if index == 0 && fileCount > 0 {
		indices = make([]int, 0, min(fileCount, available))
		for i := 1; i <= fileCount; i++ {
			if !m.containsLocked(hash, i) {
				if len(indices) == available {
					return ErrManualCacheQueueFull
				}
				indices = append(indices, i)
			}
		}
	}
	if len(indices) > available {
		return ErrManualCacheQueueFull
	}
	var batch *manualCacheBatch
	if index == 0 {
		batch = &manualCacheBatch{covered: make(map[int]bool)}
		if m.whole == nil {
			m.whole = make(map[metainfo.Hash]*manualCacheBatch)
		}
		m.whole[hash] = batch
		// Existing file requests retain their positions. Remember them even if
		// they finish before a magnet's whole request gets its metadata.
		if m.job != nil && m.job.hash == hash {
			m.attachBatchLocked(m.job, batch)
		}
		for _, job := range m.pending {
			if job.hash == hash {
				m.attachBatchLocked(job, batch)
			}
		}
	}
	m.forgetLocked(hash)
	for _, index := range indices {
		job := newManualCacheJob(hash, index, owner)
		if batch != nil {
			m.attachBatchLocked(job, batch)
		}
		m.pending = append(m.pending, job)
	}
	m.dispatchLocked()
	return nil
}

func newManualCacheJob(hash metainfo.Hash, index int, owner *Torrent) *manualCacheJob {
	if owner != nil {
		owner.manualRequests.Add(1)
	}
	return &manualCacheJob{hash: hash, index: index, owner: owner}
}

// Saved torrents have no live owner at enqueue time. Once activated, pin that
// owner for every waiting file so it cannot expire between consecutive jobs.
func (m *manualCacheService) pinOwner(hash metainfo.Hash, owner *Torrent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	jobs := m.pending
	if m.job != nil {
		jobs = append(slices.Clone(jobs), m.job)
	}
	for _, job := range jobs {
		if job.hash == hash && job.owner != owner && owner != nil {
			releaseManualCacheOwner(job)
			job.owner = owner
			owner.manualRequests.Add(1)
		}
	}
}

func (m *manualCacheService) attachBatchLocked(job *manualCacheJob, batch *manualCacheBatch) {
	job.batch = batch
	batch.remaining++
	if job.index > 0 {
		batch.covered[job.index] = true
	}
}

func (m *manualCacheService) containsLocked(hash metainfo.Hash, index int) bool {
	if m.job != nil && m.job.hash == hash && m.job.index == index {
		return true
	}
	return slices.ContainsFunc(m.pending, func(job *manualCacheJob) bool { return job.hash == hash && job.index == index })
}

func (m *manualCacheService) expandActive(ctx context.Context, hash metainfo.Hash, fileCount int, owner *Torrent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	job := m.job
	if job == nil || job.hash != hash || job.index != 0 || m.run == nil {
		return context.Canceled
	}
	if fileCount <= 0 {
		return errors.New("torrent has no files")
	}
	batch := job.batch
	available := maxPendingManualCacheJobs - len(m.pending)
	indices := make([]int, 0, min(fileCount, available))
	for index := 1; index <= fileCount; index++ {
		if !batch.covered[index] && !m.containsLocked(hash, index) {
			if len(indices) == available {
				delete(m.whole, hash)
				return ErrManualCacheQueueFull
			}
			indices = append(indices, index)
		}
	}
	files := make([]*manualCacheJob, 0, len(indices)+len(m.pending))
	for _, index := range indices {
		file := newManualCacheJob(hash, index, owner)
		m.attachBatchLocked(file, batch)
		files = append(files, file)
	}
	// Retain the placeholder's FIFO position ahead of later requests, while
	// previously queued files remain deduplicated at their own positions.
	m.pending = append(files, m.pending...)
	for _, pending := range m.pending {
		if pending.hash == hash && pending.owner == nil && owner != nil {
			pending.owner = owner
			owner.manualRequests.Add(1)
		}
	}
	return nil
}

func (m *manualCacheService) move(hash metainfo.Hash, index int, direction string) error {
	if index <= 0 || direction != "up" && direction != "down" {
		return os.ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run == nil {
		return ErrManualCacheUnavailable
	}
	if m.blocked != nil && *m.blocked == hash {
		return ErrManualCacheBusy
	}
	for position, job := range m.pending {
		if job.hash != hash || job.index != index {
			continue
		}
		next := position - 1
		if direction == "down" {
			next = position + 1
		}
		if next >= 0 && next < len(m.pending) {
			m.pending[position], m.pending[next] = m.pending[next], m.pending[position]
		}
		return nil
	}
	return ErrManualCacheNotQueued
}

func (m *manualCacheService) dispatchLocked() {
	if m.run == nil || m.job != nil || m.blocked != nil || len(m.pending) == 0 {
		return
	}
	job := m.pending[0]
	m.pending[0] = nil
	m.pending = m.pending[1:]

	ctx, cancel := context.WithCancel(context.Background())
	job.cancel = cancel
	job.done = make(chan struct{})
	job.status.Running = true
	job.status.RunningIndex = &job.index
	m.job = job
	run := m.run
	go m.execute(ctx, job, run)
}

func (m *manualCacheService) execute(ctx context.Context, job *manualCacheJob, run manualCacheRunner) {
	defer job.cancel()
	err := run(ctx, job.hash, job.index, func(loaded, target int64) {
		m.mu.Lock()
		job.status.Loaded, job.status.Target = loaded, target
		m.mu.Unlock()
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		log.TLogln("manual cache:", job.hash, err)
	}
	m.mu.Lock()
	m.releaseJobLocked(job)
	if m.job == job {
		m.job = nil
		if ctx.Err() == nil {
			job.status.Running = false
			job.status.RunningIndex = nil
			if err != nil {
				job.status.Error = err.Error()
			}
			m.rememberLocked(job.hash, job.status)
		}
	}
	m.dispatchLocked()
	m.mu.Unlock()
	close(job.done)
}

func releaseManualCacheOwner(job *manualCacheJob) {
	if job.owner != nil {
		job.owner.manualRequests.Add(-1)
		job.owner = nil
	}
}

func (m *manualCacheService) releaseJobLocked(job *manualCacheJob) {
	releaseManualCacheOwner(job)
	if job.batch != nil {
		batch := job.batch
		batch.remaining--
		if batch.remaining == 0 && m.whole[job.hash] == batch {
			delete(m.whole, job.hash)
		}
		job.batch = nil
	}
}

func (m *manualCacheService) rememberLocked(hash metainfo.Hash, status cacheState.ManualCacheStatus) {
	if m.results == nil {
		m.results = make(map[metainfo.Hash]cacheState.ManualCacheStatus)
	}
	m.forgetLocked(hash)
	m.results[hash] = status
	m.resultOrder = append(m.resultOrder, hash)
	if len(m.resultOrder) > maxManualCacheResults {
		delete(m.results, m.resultOrder[0])
		m.resultOrder = m.resultOrder[1:]
	}
}

func (m *manualCacheService) forgetLocked(hash metainfo.Hash) {
	if _, exists := m.results[hash]; exists {
		delete(m.results, hash)
		m.resultOrder = slices.DeleteFunc(m.resultOrder, func(value metainfo.Hash) bool { return value == hash })
	}
}

// cancelTorrent removes one torrent's requests and waits for its active job
// to release the store. Other torrents can still enqueue during the operation.
func (m *manualCacheService) cancelTorrent(hash metainfo.Hash, operation func() error) error {
	m.operations.Lock()
	defer m.operations.Unlock()

	m.mu.Lock()
	m.blocked = &hash
	m.pending = slices.DeleteFunc(m.pending, func(job *manualCacheJob) bool {
		if job.hash != hash {
			return false
		}
		m.releaseJobLocked(job)
		return true
	})
	m.forgetLocked(hash)
	var done <-chan struct{}
	if m.job != nil && m.job.hash == hash {
		m.job.cancel()
		done = m.job.done
	}
	m.mu.Unlock()
	if done != nil {
		<-done
	}

	defer func() {
		m.mu.Lock()
		m.blocked = nil
		m.dispatchLocked()
		m.mu.Unlock()
	}()
	return operation()
}
