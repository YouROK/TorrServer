#!/bin/sh
# Use an empty directory on a VA-API host supporting Main 10 HEVC.
set -eu
test ! -e source.mp4 || { echo 'source.mp4 already exists' >&2; exit 1; }
gst-launch-1.0 -q -e mp4mux name=m ! \
  filesink location=source.mp4 videotestsrc pattern=ball num-buffers=720 ! \
  'video/x-raw,format=P010_10LE,width=8192,height=4096,framerate=60/1,colorimetry=bt709' ! \
  vah265enc rate-control=vbr bitrate=40000 key-int-max=120 b-frames=0 ! \
  h265parse ! \
  queue ! \
  m.video_0 audiotestsrc wave=ticks num-buffers=563 samplesperbuffer=1024 ! \
  'audio/x-raw,rate=48000,channels=2' ! \
  audioconvert ! \
  avenc_aac bitrate=320000 ! \
  aacparse ! \
  queue ! \
  m.audio_0
