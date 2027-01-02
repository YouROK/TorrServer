//go:build gst

package gstreamer

import (
	"server/settings"
	"testing"
)

func qualityProbe() ProbeInfo {
	return ProbeInfo{DurationNS: 60_000_000_000, Container: "video/mp4", Tracks: []TrackInfo{{Type: "video", CapsName: "video/x-h265", Width: 8192, Height: 4096, FrameRateNum: 60000, FrameRateDen: 1001}}}
}
func TestProfiles(t *testing.T) {
	p := qualityProbe()
	if got := resolveProfiles(p, EncodeCaps{}); len(got) != 0 {
		t.Fatal(got)
	}
	caps := EncodeCaps{AVC: true, HEVC: true}
	out := resolveProfiles(p, caps)
	if len(out) != 6 {
		t.Fatal(out)
	}
	for i, w := range []int{5120, 3840, 2560, 1920, 1280, 854} {
		v := out[i]
		if v.Width != w || v.Height != []int{2560, 1920, 1280, 960, 640, 426}[i] || v.FPS != "30/1" || v.VideoKbps != []int{8500, 8000, 6000, 4000, 2500, 1000}[i] {
			t.Fatal(v)
		}
	}
	if v := out[0]; v.ID != "hevc-5k30-v1" || v.Codec != "hevc" || v.MaxKbps != 12500 || v.BufferKbits != 17000 {
		t.Fatal(v)
	}
	p.DurationNS = 0
	if len(resolveProfiles(p, caps)) != 0 {
		t.Fatal("unknown duration")
	}
	p = qualityProbe()
	p.Tracks[0].VideoTransfer = "pq"
	if len(resolveProfiles(p, caps)) != 0 {
		t.Fatal("HDR passthrough")
	}
}
func TestProfileGeometry(t *testing.T) {
	for _, c := range []struct {
		w, h, pn, pd, rot, n, d, x, y int
		fps                           string
	}{
		{7680, 4320, 1, 1, 0, 50, 1, 5120, 2880, "30/1"},
		{4320, 7680, 1, 1, 0, 60, 1, 2880, 5120, "30/1"},
		{7680, 4320, 1, 1, 90, 25, 1, 2880, 5120, "25/1"},
		{720, 576, 16, 15, 0, 50, 1, 768, 576, "30/1"},
		{4096, 3072, 1, 1, 0, 24, 1, 3840, 2880, "24/1"},
		{1279, 719, 1, 1, 0, 24000, 1001, 1278, 718, "24000/1001"},
	} {
		p := qualityProbe()
		v := p.Video()
		v.Width, v.Height, v.PARNum, v.PARDen, v.Rotation, v.FrameRateNum, v.FrameRateDen, v.Bitrate = c.w, c.h, c.pn, c.pd, c.rot, c.n, c.d, 40_000_000
		out := resolveProfiles(p, EncodeCaps{AVC: true, HEVC: true})
		if len(out) == 0 || out[0].Width != c.x || out[0].Height != c.y || out[0].FPS != c.fps {
			t.Errorf("%+v => %+v", c, out)
		}
	}
}
func TestProfileSettings(t *testing.T) {
	old := settings.Path
	settings.Path = t.TempDir()
	defer func() { settings.Path = old }()
	c := DefaultConfig().normalized()
	if c.QualityProfiles || c.MaxProfileTasks != 1 {
		t.Fatal(c)
	}
	c.QualityProfiles = true
	c.MaxProfileTasks = 2
	if err := SaveConfig(c); err != nil {
		t.Fatal(err)
	}
	if got := DefaultConfig(); !got.QualityProfiles || got.MaxProfileTasks != 2 {
		t.Fatal(got)
	}
}

func TestDiscovererRotation(t *testing.T) {
	for _, c := range []struct {
		text    string
		degrees int
	}{{"rotate-90", 90}, {"rotate-180", 180}, {"rotate-270", 270}, {"flip-rotate-90", -1}} {
		v := TrackInfo{Type: "video"}
		parseDiscovererTrackLine(&v, "image orientation: "+c.text)
		if v.Rotation != c.degrees {
			t.Error(c, v.Rotation)
		}
	}
}
func TestProfileAccurateSeek(t *testing.T) {
	if flags := videoSeekFlags(true, false); flags != gstSeekFlagFlush|gstSeekFlagAccurate {
		t.Fatalf("snap after skips frames: %v", flags)
	}
	if videoSeekFlags(false, false)&gstSeekFlagSnapAfter == 0 {
		t.Fatal("changed direct seek")
	}
}
