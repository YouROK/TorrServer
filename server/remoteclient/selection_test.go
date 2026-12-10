package remoteclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"server/settings"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// multiFileTorrent has files in torrent order ep10, ep2, a.txt; TorrServer
// ids follow the natural path order: 1=a.txt, 2=ep2, 3=ep10.
func multiFileTorrent(t *testing.T) Torrent {
	t.Helper()
	info := metainfo.Info{
		Name:        "Show",
		PieceLength: 16384,
		Pieces:      make([]byte, 20),
		Files: []metainfo.FileInfo{
			{Path: []string{"b", "ep10.mkv"}, Length: 1},
			{Path: []string{"b", "ep2.mkv"}, Length: 1},
			{Path: []string{"a.txt"}, Length: 1},
		},
	}
	b, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	tor, err := FromSpec(&torrent.TorrentSpec{InfoBytes: b, InfoHash: metainfo.HashBytes(b)}, "")
	if err != nil {
		t.Fatal(err)
	}
	return tor
}

func TestSelectFiles(t *testing.T) {
	tor := multiFileTorrent(t)
	for _, tc := range []struct {
		ids  []int
		want []int
	}{
		{nil, nil},
		{[]int{2}, []int{0, 2}},    // only ep2
		{[]int{3, 2}, []int{2}},    // both episodes
		{[]int{1, 2, 3}, nil},      // everything
		{[]int{1, 1}, []int{0, 1}}, // duplicates are fine
	} {
		if err := tor.SelectFiles(tc.ids); err != nil {
			t.Fatalf("SelectFiles(%v): %v", tc.ids, err)
		}
		if !reflect.DeepEqual(tor.Unwanted, tc.want) {
			t.Errorf("SelectFiles(%v): unwanted = %v, want %v", tc.ids, tor.Unwanted, tc.want)
		}
	}
	for _, ids := range [][]int{{0}, {4}} {
		if err := tor.SelectFiles(ids); err == nil {
			t.Errorf("SelectFiles(%v): expected range error", ids)
		}
	}

	magnetOnly, _ := FromSpec(testSpec(t, false), "")
	if err := magnetOnly.SelectFiles([]int{1}); !errors.Is(err, ErrNoMetadata) {
		t.Fatalf("expected ErrNoMetadata, got %v", err)
	}
}

func TestQBittorrentSelectFiles(t *testing.T) {
	old := waitPollInterval
	waitPollInterval = time.Millisecond
	defer func() { waitPollInterval = old }()

	var mu sync.Mutex
	var calls []string
	var addFields, prioFields, startFields map[string]string
	filesLookups := 0
	record := func(r *http.Request) map[string]string {
		_ = r.ParseForm()
		m := map[string]string{}
		for k, v := range r.PostForm {
			m[k] = v[0]
		}
		return m
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.URL.Path)
		switch r.URL.Path {
		case "/api/v2/auth/login":
			io.WriteString(w, "Ok.")
		case "/api/v2/torrents/add":
			_ = r.ParseMultipartForm(1 << 20)
			addFields = map[string]string{}
			for k, v := range r.MultipartForm.Value {
				addFields[k] = v[0]
			}
			io.WriteString(w, "Ok.")
		case "/api/v2/torrents/files":
			// Not there yet, then no metadata yet, then the file list.
			filesLookups++
			switch filesLookups {
			case 1:
				http.NotFound(w, r)
			case 2:
				io.WriteString(w, "[]")
			default:
				json.NewEncoder(w).Encode([]map[string]any{{"index": 0}, {"index": 1}, {"index": 2}})
			}
		case "/api/v2/torrents/filePrio":
			prioFields = record(r)
		case "/api/v2/torrents/resume":
			startFields = record(r)
		default: // torrents/start is missing on qBittorrent 4.x
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tor := multiFileTorrent(t)
	if err := tor.SelectFiles([]int{2}); err != nil {
		t.Fatal(err)
	}
	c, _ := New(settings.RemoteClientConfig{Type: "qbittorrent", URL: srv.URL})
	if _, err := c.Add(context.Background(), tor); err != nil {
		t.Fatal(err)
	}

	if addFields["stopped"] != "true" || addFields["paused"] != "true" {
		t.Errorf("torrent should be added stopped while files are selected: %v", addFields)
	}
	if prioFields["hash"] != tor.InfoHash || prioFields["id"] != "0|2" || prioFields["priority"] != "0" {
		t.Errorf("filePrio = %v", prioFields)
	}
	if startFields["hashes"] != tor.InfoHash {
		t.Errorf("torrent was not resumed: %v (calls %v)", startFields, calls)
	}

	// With "add paused" on, the torrent stays stopped.
	startFields = nil
	c, _ = New(settings.RemoteClientConfig{Type: "qbittorrent", URL: srv.URL, Paused: true})
	if _, err := c.Add(context.Background(), tor); err != nil {
		t.Fatal(err)
	}
	if startFields != nil {
		t.Errorf("paused torrent was started")
	}
}

func TestTransmissionSelectFiles(t *testing.T) {
	var args map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(transmissionSessionHeader) == "" {
			w.Header().Set(transmissionSessionHeader, "s")
			w.WriteHeader(http.StatusConflict)
			return
		}
		var req trRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		args = req.Arguments
		io.WriteString(w, `{"result":"success","arguments":{"torrent-added":{"id":1}}}`)
	}))
	defer srv.Close()

	tor := multiFileTorrent(t)
	if err := tor.SelectFiles([]int{3, 2}); err != nil {
		t.Fatal(err)
	}
	c, _ := New(settings.RemoteClientConfig{Type: "transmission", URL: srv.URL})
	if _, err := c.Add(context.Background(), tor); err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(args["files-unwanted"]); string(got) != "[2]" {
		t.Fatalf("files-unwanted = %s", got)
	}
}
