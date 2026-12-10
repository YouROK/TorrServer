// Package remoteclient hands torrents over to an external torrent client
// (qBittorrent Web API or Transmission RPC) for a regular full download.
package remoteclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"server/settings"
	"server/utils"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// ErrDisabled is returned when no remote client is enabled in settings.
var ErrDisabled = errors.New("remote client is disabled")

// requestTimeout bounds a whole add/version exchange with the remote client.
const requestTimeout = 30 * time.Second

// Torrent is what gets sent to the remote client. File (a bencoded .torrent)
// is preferred; Magnet is used when the metainfo is not known yet.
type Torrent struct {
	Name     string
	InfoHash string // lowercase hex v1 info hash
	Magnet   string
	File     []byte
	// Unwanted lists files not to download, as 0-based indexes in the
	// torrent's own file order. Needs File.
	Unwanted []int

	info *metainfo.Info
}

// ErrNoMetadata is returned when file selection is asked for a torrent whose
// metadata (file list) is not known.
var ErrNoMetadata = errors.New("torrent metadata is not known yet, files can't be selected")

// SelectFiles keeps only the files with the given TorrServer file ids (the
// 1-based "id" of file_stats, files sorted by path) and marks the rest unwanted.
// An empty ids list selects every file.
func (t *Torrent) SelectFiles(ids []int) error {
	t.Unwanted = nil
	if len(ids) == 0 {
		return nil
	}
	if t.info == nil {
		return ErrNoMetadata
	}
	order := fileOrder(t.info)
	wanted := make(map[int]bool, len(ids))
	for _, id := range ids {
		if id < 1 || id > len(order) {
			return fmt.Errorf("file id %d out of range 1..%d", id, len(order))
		}
		wanted[order[id-1]] = true
	}
	for i := range order {
		if !wanted[i] {
			t.Unwanted = append(t.Unwanted, i)
		}
	}
	return nil
}

// fileOrder maps TorrServer file ids (index+1) to torrent file indexes,
// sorting files by path the same way torr.Torrent.Status does.
func fileOrder(info *metainfo.Info) []int {
	files := info.UpvertedFiles()
	paths := make([]string, len(files))
	order := make([]int, len(files))
	for i, fi := range files {
		paths[i] = strings.Join(append([]string{info.BestName()}, fi.BestPath()...), "/")
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		return utils.CompareStrings(paths[order[a]], paths[order[b]])
	})
	return order
}

// Result describes the outcome of a successful add.
type Result struct {
	// Duplicate is true when the client reported it already has the torrent.
	Duplicate bool `json:"duplicate"`
}

// Client is a remote torrent client.
type Client interface {
	// Version checks connectivity and credentials and returns the client version.
	Version(ctx context.Context) (string, error)
	// Add hands the torrent over to the client.
	Add(ctx context.Context, t Torrent) (Result, error)
}

// New returns a client for cfg. It does not check cfg.Enabled.
func New(cfg settings.RemoteClientConfig) (Client, error) {
	base, err := parseBaseURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case settings.RemoteClientQBittorrent:
		return newQBittorrent(cfg, base), nil
	case settings.RemoteClientTransmission:
		return newTransmission(cfg, base), nil
	default:
		return nil, fmt.Errorf("unknown remote client type %q", cfg.Type)
	}
}

// Configured returns the client from the current settings, or ErrDisabled.
func Configured() (Client, error) {
	if settings.BTsets == nil || !settings.BTsets.RemoteClient.Enabled {
		return nil, ErrDisabled
	}
	return New(settings.BTsets.RemoteClient)
}

// Send adds t to the configured remote client.
func Send(ctx context.Context, t Torrent) (Result, error) {
	c, err := Configured()
	if err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	return c.Add(ctx, t)
}

// Version connects with cfg (enabled or not), checking address and credentials,
// and returns the client version.
func Version(ctx context.Context, cfg settings.RemoteClientConfig) (string, error) {
	c, err := New(cfg)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	return c.Version(ctx)
}

// FromSpec builds a Torrent from a spec: a .torrent file when the info
// dictionary is known, always with a magnet link as well.
func FromSpec(spec *torrent.TorrentSpec, name string) (Torrent, error) {
	if spec == nil {
		return Torrent{}, errors.New("torrent is empty")
	}
	if name == "" {
		name = spec.DisplayName
	}
	var trackers []string
	for _, tier := range spec.Trackers {
		trackers = append(trackers, tier...)
	}
	t := Torrent{
		Name:     name,
		InfoHash: spec.InfoHash.HexString(),
		Magnet: metainfo.Magnet{
			InfoHash:    spec.InfoHash,
			Trackers:    trackers,
			DisplayName: name,
		}.String(),
	}
	if len(spec.InfoBytes) > 0 {
		mi := metainfo.MetaInfo{InfoBytes: spec.InfoBytes}
		if len(trackers) > 0 {
			mi.Announce = trackers[0]
			mi.AnnounceList = nonEmptyTiers(spec.Trackers)
		}
		var buf bytes.Buffer
		if err := mi.Write(&buf); err != nil {
			return Torrent{}, fmt.Errorf("encode torrent: %w", err)
		}
		t.File = buf.Bytes()
		info, err := mi.UnmarshalInfo()
		if err != nil {
			return Torrent{}, fmt.Errorf("decode torrent info: %w", err)
		}
		t.info = &info
	}
	return t, nil
}

func nonEmptyTiers(tiers [][]string) metainfo.AnnounceList {
	var out metainfo.AnnounceList
	for _, tier := range tiers {
		if len(tier) > 0 {
			out = append(out, tier)
		}
	}
	return out
}

func parseBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("remote client URL is empty")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid remote client URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("invalid remote client URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("invalid remote client URL: host is empty")
	}
	u.RawQuery, u.Fragment = "", ""
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

// endpoint joins base and path, keeping any path prefix of base (reverse proxy).
func endpoint(base *url.URL, path string) string {
	u := *base
	u.Path = base.Path + path
	return u.String()
}

// readBody reads at most 1 MiB of a response body.
func readBody(r io.Reader) []byte {
	b, _ := io.ReadAll(io.LimitReader(r, 1<<20))
	return b
}

func statusError(resp *http.Response, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	if msg == "" {
		return fmt.Errorf("remote client: %s", resp.Status)
	}
	return fmt.Errorf("remote client: %s: %s", resp.Status, msg)
}
