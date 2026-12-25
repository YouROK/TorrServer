package remoteclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"server/settings"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

func testSpec(t *testing.T, withInfo bool) *torrent.TorrentSpec {
	t.Helper()
	spec := &torrent.TorrentSpec{
		DisplayName: "Some Movie",
		Trackers:    [][]string{{"udp://tracker.example:1337/announce"}},
	}
	if withInfo {
		info := metainfo.Info{Name: "Some Movie.mkv", PieceLength: 16384, Length: 1, Pieces: make([]byte, 20)}
		b, err := bencode.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		spec.InfoBytes = b
		spec.InfoHash = metainfo.HashBytes(b)
	} else {
		spec.InfoHash = metainfo.NewHashFromHex("0123456789abcdef0123456789abcdef01234567")
	}
	return spec
}

func TestFromSpec(t *testing.T) {
	tor, err := FromSpec(testSpec(t, false), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(tor.File) != 0 {
		t.Fatal("expected no file without info bytes")
	}
	if !strings.HasPrefix(tor.Magnet, "magnet:?xt=urn:btih:0123456789abcdef") || !strings.Contains(tor.Magnet, "tr=") {
		t.Fatalf("bad magnet %q", tor.Magnet)
	}

	spec := testSpec(t, true)
	tor, err = FromSpec(spec, "Title")
	if err != nil {
		t.Fatal(err)
	}
	mi, err := metainfo.Load(strings.NewReader(string(tor.File)))
	if err != nil {
		t.Fatal(err)
	}
	if mi.HashInfoBytes() != spec.InfoHash {
		t.Fatal("info hash changed in encoded torrent")
	}
	if mi.Announce != "udp://tracker.example:1337/announce" {
		t.Fatalf("announce = %q", mi.Announce)
	}
}

func TestNewValidation(t *testing.T) {
	for _, cfg := range []settings.RemoteClientConfig{
		{Type: "qbittorrent"},
		{Type: "qbittorrent", URL: "ftp://host"},
		{Type: "deluge", URL: "http://host"},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("New(%+v): expected error", cfg)
		}
	}
	c, err := New(settings.RemoteClientConfig{Type: "transmission", URL: "nas:9091"})
	if err != nil {
		t.Fatal(err)
	}
	if ep := c.(*transmission).endpoint; ep != "http://nas:9091/transmission/rpc" {
		t.Fatalf("endpoint = %q", ep)
	}
}

// authorized accepts the session cookie from login or the API key "k1".
func authorized(r *http.Request) bool {
	if auth := r.Header.Get("Authorization"); auth != "" {
		return auth == "Bearer k1"
	}
	c, err := r.Cookie("SID")
	return err == nil && c.Value == "s1"
}

func TestQBittorrent(t *testing.T) {
	var gotFile []byte
	var gotFields map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") == "" {
			http.Error(w, "csrf", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v2/auth/login":
			if r.FormValue("username") != "admin" || r.FormValue("password") != "secret" {
				io.WriteString(w, "Fails.")
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "s1", Path: "/"})
			io.WriteString(w, "Ok.")
		case "/api/v2/app/version":
			if !authorized(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			io.WriteString(w, "v5.0.0")
		case "/api/v2/torrents/add":
			if !authorized(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			gotFields = map[string]string{}
			for k, v := range r.MultipartForm.Value {
				gotFields[k] = v[0]
			}
			gotFile = nil
			if fh := r.MultipartForm.File["torrents"]; len(fh) > 0 {
				f, _ := fh[0].Open()
				gotFile, _ = io.ReadAll(f)
				f.Close()
			}
			io.WriteString(w, "Ok.")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := settings.RemoteClientConfig{Type: "qbittorrent", URL: srv.URL, Username: "admin", Password: "secret",
		SavePath: "/downloads", Category: "movies", Paused: true}
	ctx := context.Background()

	v, err := Version(ctx, cfg)
	if err != nil || v != "qBittorrent v5.0.0" {
		t.Fatalf("Test = %q, %v", v, err)
	}

	c, _ := New(cfg)
	tor, _ := FromSpec(testSpec(t, true), "")
	if _, err := c.Add(ctx, tor); err != nil {
		t.Fatal(err)
	}
	if len(gotFile) == 0 || gotFields["savepath"] != "/downloads" || gotFields["category"] != "movies" ||
		gotFields["paused"] != "true" || gotFields["stopped"] != "true" {
		t.Fatalf("unexpected add request: file=%d fields=%v", len(gotFile), gotFields)
	}

	tor, _ = FromSpec(testSpec(t, false), "")
	if _, err := c.Add(ctx, tor); err != nil {
		t.Fatal(err)
	}
	if len(gotFile) != 0 || !strings.HasPrefix(gotFields["urls"], "magnet:") {
		t.Fatalf("expected magnet add, got fields=%v", gotFields)
	}

	cfg.Password = "wrong"
	if _, err := Version(ctx, cfg); err == nil || !strings.Contains(err.Error(), "wrong username") {
		t.Fatalf("expected auth error, got %v", err)
	}

	// API key: no login call, Bearer header on every request.
	cfg.Username, cfg.Password, cfg.ApiKey = "", "", "k1"
	if v, err := Version(ctx, cfg); err != nil || v != "qBittorrent v5.0.0" {
		t.Fatalf("Version with API key = %q, %v", v, err)
	}
	c, _ = New(cfg)
	if _, err := c.Add(ctx, tor); err != nil {
		t.Fatalf("Add with API key: %v", err)
	}
	cfg.ApiKey = "bad"
	if _, err := Version(ctx, cfg); err == nil || !strings.Contains(err.Error(), "API key rejected") {
		t.Fatalf("expected API key error, got %v", err)
	}
}

func TestTransmission(t *testing.T) {
	var lastArgs map[string]any
	duplicate := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/transmission/rpc" {
			http.NotFound(w, r)
			return
		}
		if u, p, ok := r.BasicAuth(); !ok || u != "admin" || p != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get(transmissionSessionHeader) != "sess" {
			w.Header().Set(transmissionSessionHeader, "sess")
			w.WriteHeader(http.StatusConflict)
			return
		}
		var req trRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		switch req.Method {
		case "session-get":
			io.WriteString(w, `{"result":"success","arguments":{"version":"4.0.6"}}`)
		case "torrent-add":
			lastArgs = req.Arguments
			key := "torrent-added"
			if duplicate {
				key = "torrent-duplicate"
			}
			io.WriteString(w, `{"result":"success","arguments":{"`+key+`":{"id":1}}}`)
		default:
			io.WriteString(w, `{"result":"method name not recognized"}`)
		}
	}))
	defer srv.Close()

	cfg := settings.RemoteClientConfig{Type: "transmission", URL: srv.URL, Username: "admin", Password: "secret",
		SavePath: "/downloads", Category: "movies"}
	ctx := context.Background()

	v, err := Version(ctx, cfg)
	if err != nil || v != "Transmission 4.0.6" {
		t.Fatalf("Test = %q, %v", v, err)
	}

	c, _ := New(cfg)
	tor, _ := FromSpec(testSpec(t, true), "")
	res, err := c.Add(ctx, tor)
	if err != nil || res.Duplicate {
		t.Fatalf("Add = %+v, %v", res, err)
	}
	if b, _ := base64.StdEncoding.DecodeString(lastArgs["metainfo"].(string)); string(b) != string(tor.File) {
		t.Fatal("metainfo mismatch")
	}
	if lastArgs["download-dir"] != "/downloads" || lastArgs["paused"] != nil {
		t.Fatalf("unexpected args %v", lastArgs)
	}

	duplicate = true
	tor, _ = FromSpec(testSpec(t, false), "")
	res, err = c.Add(ctx, tor)
	if err != nil || !res.Duplicate {
		t.Fatalf("Add = %+v, %v", res, err)
	}
	if !strings.HasPrefix(lastArgs["filename"].(string), "magnet:") {
		t.Fatalf("expected magnet, got %v", lastArgs)
	}

	cfg.Password = "wrong"
	if _, err := Version(ctx, cfg); err == nil || !strings.Contains(err.Error(), "wrong username") {
		t.Fatalf("expected auth error, got %v", err)
	}
}

func TestSendDisabled(t *testing.T) {
	old := settings.BTsets
	defer func() { settings.BTsets = old }()
	settings.BTsets = &settings.BTSets{}
	if _, err := Send(context.Background(), Torrent{Magnet: "magnet:?xt=urn:btih:x"}); err != ErrDisabled {
		t.Fatalf("expected ErrDisabled, got %v", err)
	}
}
