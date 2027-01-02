//go:build gst

package gstreamer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"server/settings"
)

var errProfileBusy = errors.New("profile capacity reached")
var errProfileUnsupported = errors.New("unsupported output profile")

const profileTimeout = 30 * time.Second

type ProfileRequest struct {
	Hash, FileID, SID, User, Profile string
	Audio                            int
}

func (r ProfileRequest) withViewer() ProfileRequest {
	if r.SID == "" {
		r.SID = rand.Text()
	}
	return r
}

func parseProfileRequest(c *gin.Context, master bool) (ProfileRequest, error) {
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	r := ProfileRequest{Hash: strings.ToLower(c.Param("hash")), FileID: q.Get("index"), SID: q.Get("sid"), Profile: q.Get("profile"), User: c.GetString(gin.AuthUserKey)}
	if err != nil || len(r.Hash) != 40 {
		return r, ErrBadSource
	}
	if _, err := hex.DecodeString(r.Hash); err != nil {
		return r, ErrBadSource
	}
	for key, values := range q {
		if len(values) != 1 || values[0] == "" {
			return r, ErrBadSource
		}
		if key != "index" && (!master || key != "profile" && key != "sid" && key != "seconds" && key != "audio") {
			return r, ErrBadSource
		}
	}
	index, err := strconv.Atoi(r.FileID)
	if err != nil || index < 1 || strconv.Itoa(index) != r.FileID || (r.SID != "" && !validSession(r.SID)) {
		return r, ErrBadSource
	}
	if !master {
		return r, nil
	}
	if q.Has("audio") {
		r.Audio, err = strconv.Atoi(q.Get("audio"))
		if err != nil || r.Audio < 0 {
			return r, ErrBadSource
		}
	}
	if q.Has("seconds") {
		if v, e := strconv.ParseUint(q.Get("seconds"), 10, 31); e != nil || v > 7*24*3600 {
			return r, ErrBadSource
		}
	}
	for _, v := range profileSpecs {
		if r.Profile == v.ID {
			return r, nil
		}
	}
	return r, ErrBadSource
}

func profileError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		c.AbortWithStatus(408)
	case errors.Is(err, context.DeadlineExceeded):
		c.AbortWithStatus(504)
	case errors.Is(err, ErrBadSource):
		c.AbortWithStatus(400)
	case errors.Is(err, ErrTaskNotFound):
		c.AbortWithStatus(404)
	case errors.Is(err, errProfileBusy):
		c.Header("Retry-After", "2")
		c.AbortWithStatus(503)
	case errors.Is(err, errProfileUnsupported), errors.Is(err, ErrUnsupportedVideo), errors.Is(err, ErrUnsupportedContainer), errors.Is(err, ErrUnsupportedHDRTransfer):
		c.AbortWithStatus(422)
	default:
		c.AbortWithStatus(502)
	}
}

// The second separator cannot occur in a legacy hash.sid identifier.
func (s *Service) profileAccess(c *gin.Context) {
	id := c.Param("hash")
	if id == "" {
		id = firstNonEmpty(c.Query("hash"), c.Query("id"))
	}
	child := strings.Contains(id, "..")
	if !child && !c.Request.URL.Query().Has("profile") && !strings.HasSuffix(c.FullPath(), "/profiles") {
		return
	}
	user := c.GetString(gin.AuthUserKey)
	if settings.HttpAuth && user == "" {
		c.Header("WWW-Authenticate", "Basic realm=\"TorrServer\"")
		c.AbortWithStatus(401)
		return
	}
	if !s.currentConfig().QualityProfiles {
		c.AbortWithStatus(404)
		return
	}
	if child {
		s.mu.RLock()
		task := s.tasks[id]
		s.mu.RUnlock()
		if task == nil || task.Output == nil || task.profileRequest.User != user {
			c.AbortWithStatus(404)
			return
		}
		if audio, ok := c.GetQuery("audio"); ok && audio != strconv.Itoa(task.Audio) {
			c.AbortWithStatus(400)
			return
		}
	}
	if child && (strings.HasSuffix(c.FullPath(), "/init.mp4") || strings.HasSuffix(c.FullPath(), "/seg/*segment")) {
		s.mu.Lock()
		t := s.tasks[id]
		if t == nil || t.profileRequest.User != user {
			s.mu.Unlock()
			c.AbortWithStatus(404)
			return
		}
		err := s.activateProfileLocked(t)
		s.mu.Unlock()
		if err != nil {
			profileError(c, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), profileTimeout)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	c.Next()
}

func (s *Service) profileList(c *gin.Context) {
	noCache(c)
	r, err := parseProfileRequest(c, false)
	if err != nil {
		profileError(c, err)
		return
	}
	probe, caps, err := s.profileSource(c.Request.Context(), r.Hash, r.FileID, s.currentConfig())
	if err != nil {
		profileError(c, err)
		return
	}
	writeProfileList(c, probe, caps)
}

func writeProfileList(c *gin.Context, probe ProbeInfo, caps EncodeCaps) {
	type audioTrack struct {
		Index    int    `json:"index"`
		Language string `json:"language,omitempty"`
		Title    string `json:"title,omitempty"`
	}
	// Keep the original numeric indices for clients that build links from audio.
	audio := []int{}
	tracks := []audioTrack{}
	for _, tr := range probe.Tracks {
		if tr.Type == "audio" {
			audio = append(audio, tr.Index)
			tracks = append(tracks, audioTrack{Index: tr.Index, Language: strings.TrimSpace(tr.Language), Title: strings.TrimSpace(tr.Title)})
		}
	}
	c.JSON(200, gin.H{"profiles": resolveProfiles(probe, caps), "auth_required": settings.HttpAuth, "audio": audio, "audio_tracks": tracks})
}

var profileHTTP = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func checkProfileRange(ctx context.Context, src string, size int64) error {
	for _, offset := range []int64{0, size - 1} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset))
		res, err := profileHTTP.Do(req)
		if err != nil {
			return err
		}
		valid := res.StatusCode == 206 && res.Header.Get("Content-Range") == fmt.Sprintf("bytes %d-%d/%d", offset, offset, size)
		data, err := io.ReadAll(io.LimitReader(res.Body, 2))
		res.Body.Close()
		if err != nil {
			return err
		}
		if res.StatusCode == 404 {
			return ErrTaskNotFound
		}
		if !valid || len(data) != 1 {
			return errProfileUnsupported
		}
	}
	return nil
}

func profileCaps(p ProbeInfo, conf Config) EncodeCaps {
	gstInitOnce.Do(func() { initGStreamerRuntime(conf) })
	if gstInitErr != nil || gstRuntime == nil {
		return EncodeCaps{}
	}
	v := p.Video()
	if v == nil || !p.IsH264() && !p.IsH265() {
		return EncodeCaps{}
	}
	if p.HasAudio() && (!gstElementAvailable("avenc_aac") || !gstElementAvailable("aacparse")) {
		return EncodeCaps{}
	}
	dec := "vah265dec"
	if p.IsH264() {
		dec = "vah264dec"
	}
	va := conf.UseGPU && conf.HardwareAcceleration && v.Rotation == 0 && gstElementAvailable(dec) && gstElementAvailable("vapostproc")
	return EncodeCaps{HEVC: va && gstElementAvailable("vah265enc"), AVC: va && gstElementAvailable("vah264enc") || gstElementAvailable("x264enc"), VA: va}
}

func (s *Service) profileSource(ctx context.Context, hash, file string, conf Config) (ProbeInfo, EncodeCaps, error) {
	if !conf.QualityProfiles || s.disposed.Load() {
		return ProbeInfo{}, EncodeCaps{}, ErrTaskNotFound
	}
	// Bound range reads and gst-discoverer before allocating a playback slot.
	select {
	case s.profileProbe <- struct{}{}:
		defer func() { <-s.profileProbe }()
	case <-ctx.Done():
		return ProbeInfo{}, EncodeCaps{}, ctx.Err()
	}
	index, err := strconv.Atoi(file)
	if err != nil || index < 1 {
		return ProbeInfo{}, EncodeCaps{}, ErrBadSource
	}
	size, err := waitProfileFile(ctx, func() (int64, bool) {
		tor := getTorrentForGStreamer(hash)
		if tor == nil {
			return 0, false
		}
		st := tor.Status()
		return torrentStatusFileSize(st, index), len(st.FileStats) == 0
	})
	if err != nil {
		return ProbeInfo{}, EncodeCaps{}, err
	}
	if p, ok, err := s.cachedProbe(hash, file); ok && err == nil && p.rangeVerified && p.rangeSource == conf.Source {
		return p, profileCaps(p, conf), nil
	}

	src := sourceURL(conf, hash, file)
	if settings.InternalPort == "" {
		return ProbeInfo{}, EncodeCaps{}, ErrServiceClosed
	}
	sep := "?"
	if strings.Contains(src, "?") {
		sep = "&"
	}
	src += sep + "profile_probe=1"
	if err := checkProfileRange(ctx, src, size); err != nil {
		return ProbeInfo{}, EncodeCaps{}, err
	}
	p, err := probeSourceContext(ctx, src, conf)
	if err != nil {
		return p, EncodeCaps{}, err
	}
	if err = validateProbe(p, conf); err != nil {
		return p, EncodeCaps{}, err
	}
	p.FileSize = size
	p.rangeVerified = true
	p.rangeSource = conf.Source
	s.setCachedProbe(hash, file, p)
	return p, profileCaps(p, conf), nil
}

func (s *Service) reusableProfileLocked(req ProfileRequest) *Task {
	for _, t := range s.tasks {
		if t != nil && t.Output != nil && !t.IsDisposed() && t.profileRequest == req && t.profileConfig == s.conf {
			return t
		}
	}
	return nil
}
func (s *Service) activateProfileLocked(t *Task) error {
	t.UpdateLastActive()
	// Idle cleanup sets freezing before checking the last activity. A
	// request arriving during shutdown may retry once the runner has stopped.
	if t.freezing.Load() {
		return errProfileBusy
	}
	if t.profileActive.Load() {
		return nil
	}
	active := len(s.drainingProfiles)
	for _, other := range s.tasks {
		if other != nil && other.profileActive.Load() {
			active++
		}
	}
	if active >= s.conf.MaxProfileTasks {
		return errProfileBusy
	}
	t.profileActive.Store(true)
	return nil
}

func (s *Service) OpenProfile(ctx context.Context, req ProfileRequest, seconds int) (*Task, error) {
	req = req.withViewer()
	conf := s.currentConfig()
	p, caps, err := s.profileSource(ctx, req.Hash, req.FileID, conf)
	if err != nil {
		return nil, err
	}
	if track := p.AudioTrack(req.Audio); track == nil && req.Audio != 0 || track != nil && track.Index != req.Audio {
		return nil, ErrBadSource
	}
	var out OutputProfile
	for _, candidate := range resolveProfiles(p, caps) {
		if candidate.ID == req.Profile {
			out = candidate
			break
		}
	}
	if out.ID == "" {
		return nil, errProfileUnsupported
	}
	if out.Codec == "avc" && caps.VA && !gstElementAvailable("vah264enc") {
		caps.VA = false
	}
	graph, err := profilePipeline(out, caps)
	if err != nil {
		return nil, err
	}
	p.DurationNS = out.videoDuration(p.DurationNS)
	id := req.Hash + ".." + rand.Text()
	task := &Task{ID: id, Hash: req.Hash, FileID: req.FileID, Audio: req.Audio, Probe: p, Config: profileConfig(conf, out), SourceURL: sourceURL(conf, req.Hash, req.FileID), Output: &out, profileRequest: req, profileConfig: conf, profileVideo: graph, LastSentSegment: -1, lastActive: time.Now().UTC()}
	task.window = newProfileWindow(task)
	task.runner, err = newPipelineRunner(task, req.Audio)
	if err != nil {
		return nil, err
	}
	return s.registerProfileTask(task, seconds)
}

func (s *Service) registerProfileTask(task *Task, seconds int) (selected *Task, err error) {
	// Serialize the final lookup and reservation; no source I/O under the lock.
	var evicted *Task
	s.mu.Lock()
	defer func() {
		s.mu.Unlock()
		if selected != task {
			task.Dispose()
		}
		if evicted != nil {
			evicted.Dispose()
		}
	}()
	if s.disposed.Load() || task.profileConfig != s.conf {
		return nil, ErrServiceClosed
	}
	if seconds < 0 || int64(seconds) > (task.Probe.DurationNS-1)/int64(time.Second) {
		return nil, ErrBadSource
	}
	if t := s.reusableProfileLocked(task.profileRequest); t != nil {
		if err = s.activateProfileLocked(t); err != nil {
			return nil, err
		}
		t.pendingMasters++
		return t, nil
	}
	evictID, ok := s.taskAdmissionLocked(true)
	if !ok {
		return nil, errProfileBusy
	}
	if err = s.activateProfileLocked(task); err != nil {
		return nil, err
	}
	if evictID != "" {
		evicted = s.tasks[evictID]
		delete(s.tasks, evictID)
	}
	task.pendingMasters++
	s.tasks[task.ID] = task
	return task, nil
}

func (s *Service) finishProfileMaster(task *Task, served bool) {
	s.mu.Lock()
	if s.tasks[task.ID] != task || task.pendingMasters == 0 {
		s.mu.Unlock()
		return
	}
	task.pendingMasters--
	task.masterServed = task.masterServed || served
	// A new task with no successful master response has no client that
	// knows its ID. Give overlapping opens a chance to publish that ID.
	retire := task.invalidInit.Load() || !task.masterServed && task.pendingMasters == 0
	if retire {
		s.detachTaskLocked(task.ID, task)
	}
	s.mu.Unlock()
	if retire {
		s.disposeDetachedTask(task)
	}
}

// A saved torrent may be returned before its live file list is restored.
func waitProfileFile(ctx context.Context, lookup func() (int64, bool)) (int64, error) {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		size, pending := lookup()
		if size > 0 {
			return size, nil
		}
		if !pending {
			return 0, ErrTaskNotFound
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-ticker.C:
		}
	}
}

// AAC padding can extend the container past a GOP boundary by less than
// one output frame. Such a tail has no independently decodable video.
func (q OutputProfile) videoDuration(ns int64) int64 {
	const span = int64(2 * time.Second)
	if fps := q.frameRate(); fps > 0 && ns > span && float64(ns%span)*fps < float64(time.Second) {
		return ns - ns%span
	}
	return ns
}
