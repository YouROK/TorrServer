//go:build gst

package gstreamer

import (
	"fmt"
	"math"
)

// OutputProfile is a resolved rendition. It never contains client supplied pipeline text.
type OutputProfile struct {
	inputCodec              string
	inputWidth, inputHeight int
	rotation                int
	ID                      string `json:"id"`
	Codec                   string `json:"codec"`
	Width                   int    `json:"width"`
	Height                  int    `json:"height"`
	FPS                     string `json:"fps"`
	VideoKbps               int    `json:"video_kbps"`
	MaxKbps                 int    `json:"max_kbps"`
	BufferKbits             int    `json:"buffer_kbits"`
}
type EncodeCaps struct{ AVC, HEVC, VA bool }

var profileSpecs = [...]OutputProfile{
	{ID: "hevc-5k30-v1", Codec: "hevc", Width: 5120, Height: 2880, VideoKbps: 8500, MaxKbps: 12500, BufferKbits: 17000},
	{ID: "hevc-4k30-v1", Codec: "hevc", Width: 3840, Height: 2160, VideoKbps: 8000, MaxKbps: 10000, BufferKbits: 16000},
	{ID: "avc-1440-v1", Codec: "avc", Width: 2560, Height: 1440, VideoKbps: 6000, MaxKbps: 7500, BufferKbits: 12000},
	{ID: "avc-1080-v1", Codec: "avc", Width: 1920, Height: 1080, VideoKbps: 4000, MaxKbps: 5000, BufferKbits: 8000},
	{ID: "avc-720-v1", Codec: "avc", Width: 1280, Height: 720, VideoKbps: 2500, MaxKbps: 3125, BufferKbits: 5000},
	{ID: "avc-480-v1", Codec: "avc", Width: 854, Height: 480, VideoKbps: 1000, MaxKbps: 1250, BufferKbits: 2000},
}

func resolveProfiles(p ProbeInfo, caps EncodeCaps) []OutputProfile {
	out := []OutputProfile{}
	v := p.Video()
	if v == nil || v.Rotation < 0 || v.IsHDRVideo() || v.HasMasteringDisplayInfo || v.HasContentLightLevel || p.DurationNS <= 0 || v.Width < 2 || v.Height < 2 || v.FrameRateNum <= 0 || v.FrameRateDen <= 0 {
		return out
	}
	w, h := float64(v.Width), float64(v.Height)
	if v.PARNum > 0 && v.PARDen > 0 {
		w *= float64(v.PARNum) / float64(v.PARDen)
	}
	if v.Rotation == 90 || v.Rotation == 270 {
		w, h = h, w
	}
	if w < 2 || w > 65536 || h > 65536 {
		return out
	}
	fps := fmt.Sprintf("%d/%d", v.FrameRateNum, v.FrameRateDen)
	reduce := float64(v.FrameRateNum)/float64(v.FrameRateDen) > 30
	if reduce {
		fps = "30/1"
	}
	// Keep only the closest ceiling above the input, and only if it does useful work.
	var same *OutputProfile
	for _, q := range profileSpecs {
		if q.Codec == "hevc" && !caps.HEVC || q.Codec == "avc" && !caps.AVC {
			continue
		}
		if h > w {
			q.Width, q.Height = q.Height, q.Width
		}
		scale := math.Min(float64(q.Width)/w, float64(q.Height)/h)
		q.Width = int(w*math.Min(scale, 1)+1e-8) &^ 1
		q.Height = int(h*math.Min(scale, 1)+1e-8) &^ 1
		q.FPS = fps
		q.inputCodec, q.rotation = v.CapsName, v.Rotation
		q.inputWidth, q.inputHeight = v.Width, v.Height
		if q.Width < 2 || q.Height < 2 {
			continue
		}
		if scale >= 1 {
			if reduce || v.Bitrate > q.VideoKbps*1000 {
				same = &q
			}
			continue
		}
		out = append(out, q)
	}
	if same != nil {
		out = append([]OutputProfile{*same}, out...)
	}
	return out
}
