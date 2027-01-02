//go:build gst

package gstreamer

import (
	"fmt"
	"math"
	"strings"
)

const profileQueue = "queue max-size-buffers=3 max-size-bytes=0 max-size-time=0 ! "

func (q OutputProfile) frameRate() float64 {
	n, d := parseDiscovererRate(q.FPS)
	if d <= 0 {
		return 0
	}
	return float64(n) / float64(d)
}

func profileConfig(c Config, q OutputProfile) Config {
	c.SegmentSeconds = 2
	c.AACChannels, c.AACSamplerate, c.AACBitrateKbps = 2, 48000, 160
	c.VideoBitrate = q.VideoKbps
	c.TranscodeH264, c.TranscodeH265 = true, true
	return c
}

// Only server-resolved numeric values and fixed pipeline fragments enter the graph.
func profilePipeline(q OutputProfile, c EncodeCaps) (string, error) {
	if !c.AVC && q.Codec == "avc" || (!c.HEVC || !c.VA) && q.Codec == "hevc" {
		return "", ErrPipelineUnavailable
	}
	n, d := parseDiscovererRate(q.FPS)
	if n <= 0 || d <= 0 || q.Width < 2 || q.Height < 2 || q.MaxKbps <= 0 {
		return "", ErrUnsupportedVideo
	}
	gop := max(1, int(math.Round(2*q.frameRate())))
	dims := fmt.Sprintf("width=%d,height=%d,pixel-aspect-ratio=1/1", q.Width, q.Height)
	var b strings.Builder
	if c.VA {
		input := "h265"
		if q.inputCodec == "video/x-h264" {
			input = "h264"
		}
		fmt.Fprintf(&b, "%sparse ! va%sdec ! video/x-raw(memory:VAMemory) ! videorate ! video/x-raw(memory:VAMemory),framerate=%d/%d ! ", input, input, n, d)
		// Some VA drivers fail in multi-pass geometric scaling above 4:1.
		// Bound each hardware operation explicitly, without downloading surfaces.
		b.WriteString(profileQueue)
		w, h := q.inputWidth, q.inputHeight
		for w > 4*q.Width || h > 4*q.Height {
			w = max(q.Width, 2*((w+7)/8))
			h = max(q.Height, 2*((h+7)/8))
			fmt.Fprintf(&b, "vapostproc ! video/x-raw(memory:VAMemory),format=NV12,width=%d,height=%d ! ", w, h)
		}
		b.WriteString("vapostproc ! video/x-raw(memory:VAMemory),format=NV12," + dims + " ! " + profileQueue)
		enc := "vah264enc"
		if q.Codec == "hevc" {
			enc = "vah265enc"
		}
		fmt.Fprintf(&b, "%s name=video_encoder rate-control=vbr bitrate=%d key-int-max=%d b-frames=0 target-percentage=%d cpb-size=%d ! ", enc, q.VideoKbps, gop, 100*q.VideoKbps/q.MaxKbps, q.BufferKbits)
	} else {
		if q.Codec != "avc" {
			return "", ErrPipelineUnavailable
		}
		b.WriteString("decodebin ! videoconvert ! ")
		if q.rotation != 0 {
			method := map[int]string{90: "clockwise", 180: "rotate-180", 270: "counterclockwise"}[q.rotation]
			if method == "" {
				return "", ErrUnsupportedVideo
			}
			b.WriteString("videoflip method=" + method + " ! ")
		}
		fmt.Fprintf(&b, "videorate ! video/x-raw,framerate=%d/%d ! videoscale add-borders=false ! video/x-raw,format=I420,%s ! x264enc name=video_encoder speed-preset=veryfast tune=zerolatency bitrate=%d key-int-max=%d bframes=0 ! ", n, d, dims, q.VideoKbps, gop)
	}
	switch q.Codec {
	case "hevc":
		b.WriteString("h265parse config-interval=0 ! video/x-h265,stream-format=hvc1,alignment=au ! ")
	case "avc":
		b.WriteString("h264parse config-interval=-1 ! video/x-h264,stream-format=avc,alignment=au ! ")
	default:
		return "", ErrUnsupportedVideo
	}
	return b.String(), nil
}
