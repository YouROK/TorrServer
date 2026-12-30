package torr

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/anacrolix/torrent"

	"server/settings"
	"server/torr/storage/diskspace"
)

type SavedDownloadStatus struct {
	Policy    settings.TorrentCachePolicy `json:"policy"`
	State     string                      `json:"state"`
	Completed int64                       `json:"completed"`
	Total     int64                       `json:"total"`
	Error     string                      `json:"error,omitempty"`
}

type savedDownload struct {
	tor       *Torrent
	cancel    context.CancelFunc
	done      chan struct{}
	state     string
	err       string
	remaining int64
}

var savedDownloads = struct {
	sync.Mutex
	jobs map[string]*savedDownload
}{jobs: make(map[string]*savedDownload)}

// Serialize commands across the wait in Pause: a concurrent resume must not
// create a new task that the previous pause would then unpin or forget.
var cacheActions sync.Mutex

func CachePolicyStatus(hashHex string) (SavedDownloadStatus, error) {
	hash, ok := hashFromHex(hashHex)
	if !ok {
		return SavedDownloadStatus{}, errors.New("invalid torrent hash")
	}
	key := hash.HexString()
	ret := SavedDownloadStatus{Policy: settings.GetTorrentCachePolicy(key), State: "idle"}
	if ret.Policy.Keep {
		ret.State = "saved"
	}
	if ret.Policy.Download {
		ret.State = "pending"
	}
	if bts != nil {
		if tor := bts.GetTorrent(hash); tor != nil {
			tor.muTorrent.Lock()
			if tor.Torrent != nil && tor.Torrent.Info() != nil {
				ret.Total = tor.Torrent.Length()
				ret.Completed = tor.Torrent.BytesCompleted()
			}
			tor.muTorrent.Unlock()
		}
	}
	savedDownloads.Lock()
	if job := savedDownloads.jobs[key]; job != nil {
		ret.State, ret.Error = job.state, job.err
	}
	savedDownloads.Unlock()
	return ret, nil
}

func SetCachePolicy(hashHex string, p settings.TorrentCachePolicy) error {
	cacheActions.Lock()
	defer cacheActions.Unlock()
	hash, ok := hashFromHex(hashHex)
	if !ok {
		return errors.New("invalid torrent hash")
	}
	if err := p.Validate(); err != nil {
		return err
	}
	savedDownloads.Lock()
	defer savedDownloads.Unlock()
	old := settings.GetTorrentCachePolicy(hash.HexString())
	// The form cannot accidentally unpin a film or supply a filesystem path.
	p.Keep, p.Download, p.DiskPath = old.Keep, old.Download, old.DiskPath
	if err := settings.SetTorrentCachePolicy(hash.HexString(), p); err != nil {
		return err
	}
	if bts != nil {
		if tor := bts.GetTorrent(hash); tor != nil && tor.cache != nil {
			tor.cache.UpdatePolicy(p)
		}
	}
	return nil
}

func StartSavedDownload(hashHex string) error {
	if settings.ReadOnly {
		return errors.New("database is read-only")
	}
	hash, ok := hashFromHex(hashHex)
	if !ok {
		return errors.New("invalid torrent hash")
	}
	if bts == nil {
		return errors.New("torrent client is unavailable")
	}
	tor := bts.GetTorrent(hash)
	if tor == nil {
		db := GetTorrentDB(hash)
		if db == nil {
			return errors.New("torrent not found")
		}
		tor = LoadTorrent(db)
	}
	if tor == nil || !tor.GotInfo() {
		return errors.New("torrent metadata is not ready")
	}
	// Waiting for metadata must not block commands for unrelated torrents.
	cacheActions.Lock()
	defer cacheActions.Unlock()
	tor.muTorrent.Lock()
	defer tor.muTorrent.Unlock()
	if tor.Torrent == nil || tor.cache == nil {
		return errors.New("torrent was closed")
	}
	path := tor.cache.DiskPath()
	if path == "" {
		return errors.New("full downloads require disk cache; enable disk storage first")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve disk cache path: %w", err)
	}
	key := hash.HexString()
	savedDownloads.Lock()
	defer savedDownloads.Unlock()
	if job := savedDownloads.jobs[key]; job != nil && job.state == "downloading" {
		return nil
	}
	remaining := tor.Torrent.Length() - tor.Torrent.BytesCompleted()
	free, err := diskspace.Available(path)
	if err != nil {
		return fmt.Errorf("check free disk space: %w", err)
	}
	needed := remaining + 64<<20
	for k, job := range savedDownloads.jobs {
		if k != key && job.state == "downloading" {
			needed += job.remaining
		}
	}
	if uint64(needed) > free {
		return errors.New("not enough free disk space for queued downloads")
	}
	p := settings.GetTorrentCachePolicy(key)
	p.Keep, p.Download, p.DiskPath = true, true, filepath.Clean(path)
	if err := settings.SetTorrentCachePolicy(key, p); err != nil {
		return err
	}
	tor.cache.UpdatePolicy(p)
	// Persist metadata too, so unfinished tasks can resume after a restart.
	// AddTorrentDB takes Status(), so it must run outside muTorrent.
	ctx, cancel := context.WithCancel(context.Background())
	job := &savedDownload{tor: tor, cancel: cancel, done: make(chan struct{}), state: "downloading", remaining: remaining}
	savedDownloads.jobs[key] = job
	tor.fullDownload.Store(true)
	go func() {
		SaveTorrentToDB(tor)
		job.run(ctx, key)
	}()
	return nil
}

func (job *savedDownload) run(ctx context.Context, key string) {
	defer close(job.done)
	defer job.tor.fullDownload.Store(false)
	var downloadErr error
	job.tor.muTorrent.Lock()
	tor := job.tor.Torrent
	job.tor.muTorrent.Unlock()
	if tor == nil {
		downloadErr = errors.New("torrent closed")
	} else {
		// Request every file directly. A streaming reader only requests a small
		// moving window, rereads the saved prefix on resume, and Close does not
		// interrupt a read waiting for an unavailable piece in our torrent fork.
		files := tor.Files()
		for _, file := range files {
			file.SetPriority(torrent.PiecePriorityNormal)
		}
		defer func() {
			// Remove only this job's file priorities; playback readers retain
			// their own priorities and Keep continues to protect the disk data.
			for _, file := range files {
				file.SetPriority(torrent.PiecePriorityNone)
			}
		}()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
	download:
		for {
			if tor.BytesCompleted() == tor.Length() {
				break
			}
			free, err := diskspace.Available(job.tor.cache.DiskPath())
			if err != nil || free < 16<<20 {
				downloadErr = errors.New("download stopped: disk space is unavailable or low")
				break
			}
			savedDownloads.Lock()
			job.remaining = tor.Length() - tor.BytesCompleted()
			savedDownloads.Unlock()
			select {
			case <-ctx.Done():
				downloadErr = ctx.Err()
				break download
			case <-tor.Closed():
				downloadErr = errors.New("torrent closed")
				break download
			case <-ticker.C:
			}
		}
	}
	savedDownloads.Lock()
	defer savedDownloads.Unlock()
	if ctx.Err() != nil {
		job.state = "paused"
	} else if downloadErr != nil || job.err != "" {
		job.state = "error"
		if job.err == "" {
			job.err = downloadErr.Error()
		}
	} else if tor != nil && tor.BytesCompleted() == tor.Length() {
		job.state = "complete"
		p := settings.GetTorrentCachePolicy(key)
		p.Download = false
		_ = settings.SetTorrentCachePolicy(key, p)
		if job.tor.cache != nil {
			job.tor.cache.UpdatePolicy(p)
		}
	} else {
		job.state = "error"
		job.err = "download did not complete"
	}
	job.remaining = 0
}

// Pausing preserves every cached piece. Only release returns data to eviction.
func PauseSavedDownload(hashHex string, release bool) error {
	cacheActions.Lock()
	defer cacheActions.Unlock()
	if settings.ReadOnly {
		return errors.New("database is read-only")
	}
	hash, ok := hashFromHex(hashHex)
	if !ok {
		return errors.New("invalid torrent hash")
	}
	key := hash.HexString()
	savedDownloads.Lock()
	job := savedDownloads.jobs[key]
	if job != nil {
		job.cancel()
	}
	savedDownloads.Unlock()
	if job != nil {
		<-job.done
	}
	savedDownloads.Lock()
	defer savedDownloads.Unlock()
	p := settings.GetTorrentCachePolicy(key)
	p.Download = false
	if release {
		p.Keep = false
	}
	if err := settings.SetTorrentCachePolicy(key, p); err != nil {
		return err
	}
	if bts != nil {
		if tor := bts.GetTorrent(hash); tor != nil && tor.cache != nil {
			tor.cache.UpdatePolicy(p)
		}
	}
	delete(savedDownloads.jobs, key)
	return nil
}

func (bt *BTServer) resumeSavedDownloads() {
	for _, key := range settings.PendingTorrentDownloads() {
		savedDownloads.Lock()
		job := savedDownloads.jobs[key]
		savedDownloads.Unlock()
		if job != nil {
			<-job.done
		}
		// Each task can wait for metadata independently of the rest of the queue.
		go func() { _ = StartSavedDownload(key) }()
	}
}
