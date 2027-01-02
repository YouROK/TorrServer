//go:build gst

package gstreamer

import (
	"strings"
	"testing"
)

func TestProfilePipeline(t *testing.T) {
	p := qualityProbe()
	caps := EncodeCaps{AVC: true, HEVC: true, VA: true}
	outs := resolveProfiles(p, caps)
	q := outs[0]
	if _, err := profilePipeline(q, EncodeCaps{AVC: true}); err == nil {
		t.Fatal("silent codec fallback")
	}
	r := newVersionedVideoPipelineRunner(1.28)
	r.task.Probe = p
	r.task.Output = &q
	var err error
	r.task.profileVideo, err = profilePipeline(q, caps)
	if err != nil {
		t.Fatal(err)
	}
	args := r.createPipelineArgs()
	for _, part := range []string{"qtdemux", "vah265dec", "videorate", "framerate=30/1", "vapostproc", "width=5120,height=2560", "vah265enc", "key-int-max=60", "target-percentage=68", "cpb-size=17000", "stream-format=hvc1"} {
		n := strings.Index(args, part)
		if n < 0 {
			t.Fatalf("missing %s in %s", part, args)
		}
		args = args[n+len(part):]
	}
	if strings.Contains(args, "mux.audio_0") {
		t.Fatal("phantom audio")
	}
	r.task.Probe.Tracks = append(p.Tracks, TrackInfo{Type: "audio", CapsName: "audio/mpeg", Codec: "AAC LC", Channels: 6, Rate: 44100})
	if !strings.Contains(r.createPipelineArgs(), "bitrate=160000") {
		t.Fatal("AAC not normalized")
	}
	for _, hw := range []bool{true, false} {
		v, err := profilePipeline(outs[3], EncodeCaps{AVC: true, VA: hw})
		if err != nil || !strings.Contains(v, "stream-format=avc") || !strings.Contains(v, map[bool]string{true: "vah264enc", false: "x264enc"}[hw]) {
			t.Fatal(v, err)
		}
	}
}
func TestProfilePlaylist(t *testing.T) {
	p := qualityProbe()
	q := resolveProfiles(p, EncodeCaps{HEVC: true})[0]
	task := &Task{ID: "hash.session", Probe: p, Output: &q, Config: Config{TranscodeH265: true}}
	s := buildVariantPlaylist(task, 0, 0)
	for _, v := range []string{"RESOLUTION=5120x2560", "FRAME-RATE=30", "CODECS=\"hvc1", "BANDWIDTH=12500000", "AVERAGE-BANDWIDTH=8500000", "../hash.session/video.m3u8"} {
		if !strings.Contains(s, v) {
			t.Fatalf("missing %s in %s", v, s)
		}
	}
}

func TestProfileScaleStages(t *testing.T) {
	caps := EncodeCaps{AVC: true, HEVC: true, VA: true}
	for _, q := range resolveProfiles(qualityProbe(), caps) {
		args, err := profilePipeline(q, caps)
		if err != nil {
			t.Fatal(err)
		}
		steps := strings.Count(args, "vapostproc")
		if q.Width >= 2048 && steps != 1 || q.Width < 2048 && (steps != 2 || !strings.Contains(args, "width=2048,height=1024")) {
			t.Errorf("%s: unsafe scaling in %d steps", q.ID, steps)
		}
	}
}
