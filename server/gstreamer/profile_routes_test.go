//go:build gst

package gstreamer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"server/settings"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func newProfileTestService(t *testing.T) *Service {
	t.Helper()
	s := &Service{
		conf:  Config{QualityProfiles: true, MaxTasks: 1, MaxProfileTasks: 1}.normalized(),
		tasks: make(map[string]*Task),
	}
	t.Cleanup(s.Dispose)
	return s
}

func newTrackedProfileTask(s *Service, sid string) *Task {
	task, _ := newTrackedTask(testHash+".."+sid, time.Now().Add(-time.Minute))
	task.Hash = testHash
	task.Probe.DurationNS = int64(time.Minute)
	task.Config = Config{SegmentSeconds: 2}.normalized()
	task.Output = &OutputProfile{ID: "avc-720-v1", Width: 1280, Height: 720}
	task.profileRequest = ProfileRequest{Hash: testHash, FileID: task.FileID, SID: sid, Profile: task.Output.ID}
	task.profileConfig = s.conf
	task.window = newProfileWindow(task)
	return task
}

func TestProfileReclaimsFrozenTaskAtCombinedLimit(t *testing.T) {
	s := newProfileTestService(t)
	first := newTrackedProfileTask(s, "first")
	if _, err := s.registerProfileTask(first, 0); err != nil {
		t.Fatal(err)
	}
	first.Frozen()
	if first.profileActive.Load() {
		t.Fatal("frozen task still holds a profile slot")
	}
	second := newTrackedProfileTask(s, "second")
	got, err := s.registerProfileTask(second, 0)
	if err != nil || got != second {
		t.Fatalf("profile open after freeze = %v, %v", got, err)
	}
	if s.Get(first.ID) != nil || !first.IsDisposed() || s.Get(second.ID) != second {
		t.Fatal("the released task was not replaced")
	}
}

type blockingProfileRunner struct {
	trackingRunner
	stopping   chan struct{}
	finishStop chan struct{}
	stopOnce   sync.Once
}

func (r *blockingProfileRunner) Frozen()  { r.stop((*trackingRunner).Frozen) }
func (r *blockingProfileRunner) Dispose() { r.stop((*trackingRunner).Dispose) }

func (r *blockingProfileRunner) stop(stop func(*trackingRunner)) {
	r.stopOnce.Do(func() {
		close(r.stopping)
		<-r.finishStop
	})
	stop(&r.trackingRunner)
}

func TestProfileSlotsStayReservedUntilRunnerStops(t *testing.T) {
	for _, name := range []string{"freeze", "remove"} {
		t.Run(name, func(t *testing.T) {
			s := newProfileTestService(t)
			first := newTrackedProfileTask(s, "first")
			runner := &blockingProfileRunner{
				stopping: make(chan struct{}), finishStop: make(chan struct{}),
			}
			first.runner = runner
			if _, err := s.registerProfileTask(first, 0); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if name == "remove" {
					s.TryRemove(first.ID)
				} else {
					first.Frozen()
				}
			}()
			select {
			case <-runner.stopping:
			case <-time.After(time.Second):
				close(runner.finishStop)
				t.Fatal("runner did not reach stop")
			}
			type admissionErrors struct{ profile, legacy error }
			admissions := make(chan admissionErrors, 1)
			second := newTrackedProfileTask(s, "second")
			legacy, _ := newTrackedTask("legacy", time.Now())
			go func() {
				_, profileErr := s.registerProfileTask(second, 0)
				_, legacyErr := s.registerLegacyTask(legacy)
				admissions <- admissionErrors{profileErr, legacyErr}
			}()
			select {
			case result := <-admissions:
				if !errors.Is(result.profile, errProfileBusy) || !errors.Is(result.legacy, errProfileBusy) {
					t.Errorf("during %s: profile error=%v, legacy error=%v, want both busy", name, result.profile, result.legacy)
				}
				close(runner.finishStop)
			case <-time.After(time.Second):
				close(runner.finishStop)
				<-admissions
				t.Errorf("admission waited for %s to stop the runner", name)
			}
			<-done
			next := newTrackedProfileTask(s, "next")
			if got, err := s.registerProfileTask(next, 0); got != next || err != nil {
				t.Errorf("profile open after %s finished: %v", name, err)
			}
		})
	}
}

func TestProfileRetryDoesNotWaitForIdleShutdown(t *testing.T) {
	s := newProfileTestService(t)
	first := newTrackedProfileTask(s, "viewer")
	runner := &blockingProfileRunner{stopping: make(chan struct{}), finishStop: make(chan struct{})}
	first.runner = runner
	if _, err := s.registerProfileTask(first, 0); err != nil {
		t.Fatal(err)
	}
	first.activeMu.Lock()
	first.lastActive = time.Now().Add(-profileIdle - time.Second)
	first.activeMu.Unlock()
	s.cleanupInactive()
	select {
	case <-runner.stopping:
	case <-time.After(time.Second):
		close(runner.finishStop)
		t.Fatal("idle cleanup did not start runner shutdown")
	}

	retry := newTrackedProfileTask(s, "viewer")
	result := make(chan error, 1)
	go func() {
		_, err := s.registerProfileTask(retry, 0)
		result <- err
	}()
	select {
	case err := <-result:
		close(runner.finishStop)
		if !errors.Is(err, errProfileBusy) {
			t.Fatalf("retry during idle shutdown: %v, want busy", err)
		}
	case <-time.After(time.Second):
		close(runner.finishStop)
		<-result
		t.Fatal("retry held admission until the idle runner stopped")
	}
}

func TestProfileStartAtEndDoesNotReserveSlot(t *testing.T) {
	s := newProfileTestService(t)
	rejected := newTrackedProfileTask(s, "past-end")
	if _, err := s.registerProfileTask(rejected, 60); !errors.Is(err, ErrBadSource) {
		t.Fatalf("start at end of a 60-second file: %v, want bad source", err)
	}
	if s.Get(rejected.ID) != nil {
		t.Fatal("out-of-range start reserved a slot")
	}
	accepted := newTrackedProfileTask(s, "in-range")
	if _, err := s.registerProfileTask(accepted, 59); err != nil {
		t.Fatalf("last valid second: %v", err)
	}
}

func TestProfileListAudioMetadata(t *testing.T) {
	p := ProbeInfo{Tracks: []TrackInfo{
		{Type: "video", Index: 0, Title: "Picture"},
		{Type: "audio", Index: 2, Title: " Dub ", Language: "ru"},
		{Type: "subtitle", Index: 1, Title: "Captions"},
		{Type: "audio", Index: 5},
	}}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	writeProfileList(c, p, EncodeCaps{})
	var result struct {
		Audio  []int `json:"audio"`
		Tracks []struct {
			Index           int
			Title, Language string
		} `json:"audio_tracks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Audio) != 2 || result.Audio[0] != 2 || result.Audio[1] != 5 ||
		len(result.Tracks) != 2 || result.Tracks[0].Index != 2 || result.Tracks[0].Title != "Dub" ||
		result.Tracks[0].Language != "ru" || result.Tracks[1].Index != 5 || result.Tracks[1].Title != "" {
		t.Fatalf("unexpected audio metadata: %s", w.Body.String())
	}
}

func TestProfileRoutes(t *testing.T) {
	s := NewService(Config{QualityProfiles: true})
	defer s.Dispose()
	router := gin.New()
	s.SetupRoute(router)
	for _, path := range []string{"profiles?index=0", "profiles?index=1&index=2", "master.m3u8?profile=bad&index=1", "master.m3u8?profile=hevc-5k30-v1&index=1&audio=-2", "master.m3u8?profile=&index=1", "master.m3u8?profile=hevc-5k30-v1&index=1&sid=a.b"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/gst/"+testHash+"/"+path, nil))
		if w.Code != 400 {
			t.Errorf("%s returned %d", path, w.Code)
		}
	}
}
func TestProfileAccess(t *testing.T) {
	old := settings.HttpAuth
	settings.HttpAuth = true
	defer func() { settings.HttpAuth = old }()
	s := NewService(Config{QualityProfiles: true})
	defer s.Dispose()
	r := gin.New()
	s.SetupRoute(r)
	for _, path := range []string{"/gst/" + testHash + "/profiles?index=1", "/gst/" + testHash + "/master.m3u8?index=1&profile=hevc-5k30-v1", "/gst/remove?id=" + testHash + "..token", "/gst/" + testHash + "..token/video.m3u8", "/gst/" + testHash + "..token/seg/0.m4s", "/gst/" + testHash + "..token/init.mp4", "/gst/" + testHash + "..token/subs/0.m3u8"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 401 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}
func TestProfileSessions(t *testing.T) {
	s := NewService(Config{QualityProfiles: true, MaxProfileTasks: 1})
	defer s.Dispose()
	req := ProfileRequest{Hash: testHash, FileID: "1", Profile: "hevc-5k30-v1", User: "u"}
	a, b := req.withViewer(), req.withViewer()
	if a == b || a.SID == "" {
		t.Fatal("two opens share a viewer")
	}
	p := qualityProbe()
	q := resolveProfiles(p, EncodeCaps{HEVC: true})[0]
	ta := &Task{ID: testHash + "..first", Output: &q, profileRequest: a, profileConfig: s.conf, lastActive: time.Now()}
	s.tasks[ta.ID] = ta
	if s.reusableProfileLocked(a) != ta || s.reusableProfileLocked(b) != nil {
		t.Fatal("unexpected reuse")
	}
	for _, mutate := range []func(*ProfileRequest){func(r *ProfileRequest) { r.FileID = "2" }, func(r *ProfileRequest) { r.Audio = 1 }, func(r *ProfileRequest) { r.Profile = "avc-720-v1" }, func(r *ProfileRequest) { r.User = "other" }} {
		x := a
		mutate(&x)
		if s.reusableProfileLocked(x) != nil {
			t.Fatal("cross-profile reuse")
		}
	}

	if err := s.activateProfileLocked(ta); err != nil {
		t.Fatal(err)
	}
	if err := s.activateProfileLocked(s.reusableProfileLocked(a)); err != nil {
		t.Fatalf("the same session must not need another slot: %v", err)
	}
	tb := &Task{ID: testHash + "..second", Output: &q, profileRequest: b, profileConfig: s.conf}
	s.tasks[tb.ID] = tb
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set(gin.AuthUserKey, req.User) })
	s.SetupRoute(router)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/gst/"+tb.ID+"/init.mp4", nil))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "2" {
		t.Fatalf("different viewer: got HTTP %d, Retry-After=%q", w.Code, w.Header().Get("Retry-After"))
	}
	if !ta.profileActive.Load() || tb.profileActive.Load() {
		t.Fatal("busy request disturbed an existing session")
	}
}
func TestProfileRange(t *testing.T) {
	for _, ok := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ok {
				http.ServeContent(w, r, "media.mp4", time.Time{}, strings.NewReader("content"))
			} else {
				w.Write([]byte("content"))
			}
		}))
		err := checkProfileRange(context.Background(), srv.URL, 7)
		srv.Close()
		if (err == nil) != ok {
			t.Fatalf("range=%t: %v", ok, err)
		}
	}
}

func TestProfileAccessOwner(t *testing.T) {
	s := NewService(Config{QualityProfiles: true})
	defer s.Dispose()
	id := testHash + "..token"
	task := &Task{ID: id, Hash: testHash, Output: &OutputProfile{}, profileRequest: ProfileRequest{User: "first"}}
	s.tasks[id] = task
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(gin.AuthUserKey, "second") })
	s.SetupRoute(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/gst/"+id+"/video.m3u8", nil))
	if w.Code != 404 || !task.LastActive().IsZero() {
		t.Fatal("foreign access touched profile")
	}
	if s.GetAnyForHash(testHash) != nil {
		t.Fatal("legacy heartbeat can extend a protected session")
	}
}
func TestProfileErrors(t *testing.T) {
	for err, code := range map[error]int{context.DeadlineExceeded: 504, errProfileBusy: 503, errProfileUnsupported: 422, ErrTaskNotFound: 404} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		profileError(c, err)
		if w.Code != code || code == 503 && w.Header().Get("Retry-After") != "2" {
			t.Fatal(err, w.Code)
		}
	}
}

func TestProfileLinkWithoutSID(t *testing.T) {
	for _, master := range []bool{true, false} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Params = gin.Params{{Key: "hash", Value: testHash}}
		path := "/gst/" + testHash + "/profiles?index=1"
		if master {
			path = "/gst/" + testHash + "/master.m3u8?index=1&audio=0&profile=hevc-5k30-v1"
		}
		c.Request = httptest.NewRequest(http.MethodGet, path, nil)
		r, err := parseProfileRequest(c, master)
		if err != nil || r.FileID != "1" || r.SID != "" {
			t.Fatal("copyable link must not require a viewer ID", err)
		}
	}
}

func TestProfileColdSource(t *testing.T) {
	calls := 0
	size, err := waitProfileFile(context.Background(), func() (int64, bool) {
		calls++
		if calls == 1 {
			return 0, true
		}
		return 444, false
	})
	if err != nil || size != 444 || calls != 2 {
		t.Fatal(size, err, calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = waitProfileFile(ctx, func() (int64, bool) { return 0, true }); err != context.Canceled {
		t.Fatal(err)
	}
}
func TestProfileTail(t *testing.T) {
	q := OutputProfile{FPS: "30/1"}
	for _, item := range []struct{ in, want int64 }{{12032000000, 12000000000}, {12500000000, 12500000000}, {32000000, 32000000}} {
		if got := q.videoDuration(item.in); got != item.want {
			t.Fatal(got, item.want)
		}
	}
}
