package torr

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	sets "server/settings"
	"testing"
)

func TestViewingProbeHistory(t *testing.T) {
	old := sets.InternalPort
	defer func() { sets.InternalPort = old }()
	sets.InternalPort = "20202"
	req := httptest.NewRequest("GET", "http://localhost/stream/?play&profile_probe=1", nil)
	if isProfileProbe(req) {
		t.Fatal("external request")
	}
	r := req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 20202}))
	if !isProfileProbe(r) {
		t.Fatal("internal profile probe must not register a view")
	}
	r.URL.RawQuery = "play"
	if isProfileProbe(r) {
		t.Fatal("playback still marks viewed")
	}
}
