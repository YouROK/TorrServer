package utils

import "testing"

func TestIsExternalTrack(t *testing.T) {
	for name, want := range map[string]bool{
		"Movie.rus.MKA": true,
		"Movie.ac3":     true,
		"Movie.eng.srt": true,
		"Movie.mkv":     false,
		"Movie.nfo":     false,
		"Movie.m3u":     false,
		"cover.jpg":     false,
		"Movie":         false,
	} {
		if got := IsExternalTrack(name); got != want {
			t.Errorf("IsExternalTrack(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestExternalTracksAreNoPlaylistItems(t *testing.T) {
	for _, name := range []string{"Movie.rus.mka", "Movie.dts", "Movie.srt"} {
		if got := GetMimeType(name); got != "*/*" {
			t.Errorf("GetMimeType(%q) = %q, want */*", name, got)
		}
	}
}
