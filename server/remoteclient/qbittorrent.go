package remoteclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"time"

	"server/settings"
)

// qBittorrent talks to the qBittorrent Web API v2.
// https://github.com/qbittorrent/qBittorrent/wiki/WebUI-API-(qBittorrent-4.1)
type qBittorrent struct {
	cfg  settings.RemoteClientConfig
	base *url.URL
	http *http.Client
}

// waitPollInterval is how often a just-added torrent is looked up.
var waitPollInterval = 250 * time.Millisecond

func newQBittorrent(cfg settings.RemoteClientConfig, base *url.URL) *qBittorrent {
	jar, _ := cookiejar.New(nil)
	return &qBittorrent{
		cfg:  cfg,
		base: base,
		http: &http.Client{Jar: jar, Timeout: requestTimeout},
	}
}

func (q *qBittorrent) do(req *http.Request) (*http.Response, []byte, error) {
	// qBittorrent's CSRF protection requires Referer/Origin to match its host.
	origin := q.base.Scheme + "://" + q.base.Host
	req.Header.Set("Referer", origin)
	req.Header.Set("Origin", origin)
	if key := strings.TrimSpace(q.cfg.ApiKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := q.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	return resp, readBody(resp.Body), nil
}

func (q *qBittorrent) login(ctx context.Context) error {
	if strings.TrimSpace(q.cfg.ApiKey) != "" {
		// API key auth (qBittorrent >= 5.2) is stateless: no session cookie needed.
		return nil
	}
	form := url.Values{"username": {q.cfg.Username}, "password": {q.cfg.Password}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(q.base, "/api/v2/auth/login"),
		strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, body, err := q.do(req)
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusForbidden:
		return errors.New("qBittorrent: login refused (IP banned after too many failed attempts)")
	case resp.StatusCode/100 != 2:
		return statusError(resp, body)
	case strings.TrimSpace(string(body)) == "Fails.":
		return errors.New("qBittorrent: wrong username or password")
	}
	return nil
}

func (q *qBittorrent) Version(ctx context.Context) (string, error) {
	if err := q.login(ctx); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint(q.base, "/api/v2/app/version"), nil)
	if err != nil {
		return "", err
	}
	resp, body, err := q.do(req)
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", q.authError()
	}
	if resp.StatusCode != http.StatusOK {
		return "", statusError(resp, body)
	}
	return "qBittorrent " + strings.TrimSpace(string(body)), nil
}

func (q *qBittorrent) Add(ctx context.Context, t Torrent) (Result, error) {
	if err := q.login(ctx); err != nil {
		return Result{}, err
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if len(t.File) > 0 {
		name := t.Name
		if name == "" {
			name = "torrent"
		}
		fw, err := mw.CreateFormFile("torrents", sanitizeFileName(name)+".torrent")
		if err != nil {
			return Result{}, err
		}
		if _, err := fw.Write(t.File); err != nil {
			return Result{}, err
		}
	} else if t.Magnet != "" {
		_ = mw.WriteField("urls", t.Magnet)
	} else {
		return Result{}, errors.New("nothing to add")
	}
	selecting := len(t.Unwanted) > 0
	if selecting && len(t.File) == 0 {
		return Result{}, ErrNoMetadata
	}
	if p := strings.TrimSpace(q.cfg.SavePath); p != "" {
		_ = mw.WriteField("savepath", p)
	}
	if c := strings.TrimSpace(q.cfg.Category); c != "" {
		_ = mw.WriteField("category", c)
	}
	if q.cfg.Paused || selecting {
		// "paused" for qBittorrent 4.x, "stopped" for 5.x. When selecting files
		// the torrent starts stopped, so nothing unwanted is fetched meanwhile.
		_ = mw.WriteField("paused", "true")
		_ = mw.WriteField("stopped", "true")
	}
	if err := mw.Close(); err != nil {
		return Result{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(q.base, "/api/v2/torrents/add"), &buf)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, body, err := q.do(req)
	if err != nil {
		return Result{}, err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return Result{}, q.authError()
	case resp.StatusCode == http.StatusConflict:
		return Result{Duplicate: true}, nil
	case resp.StatusCode == http.StatusUnsupportedMediaType:
		return Result{}, errors.New("qBittorrent: torrent file is not valid")
	case resp.StatusCode/100 != 2:
		return Result{}, statusError(resp, body)
	case strings.TrimSpace(string(body)) == "Fails.":
		return Result{}, fmt.Errorf("qBittorrent: torrent was rejected (already added or invalid)")
	}
	if !selecting {
		return Result{}, nil
	}
	if err := q.skipFiles(ctx, t.InfoHash, t.Unwanted); err != nil {
		return Result{}, err
	}
	if !q.cfg.Paused {
		if err := q.start(ctx, t.InfoHash); err != nil {
			return Result{}, err
		}
	}
	return Result{}, nil
}

// postForm posts a urlencoded form and returns the response status and body.
func (q *qBittorrent) postForm(ctx context.Context, path string, form url.Values) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(q.base, path), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return q.do(req)
}

// skipFiles sets "do not download" priority on the given file indexes. The
// torrent is added asynchronously, so it waits for it to appear first.
func (q *qBittorrent) skipFiles(ctx context.Context, hash string, unwanted []int) error {
	if err := q.waitTorrent(ctx, hash); err != nil {
		return err
	}
	ids := make([]string, len(unwanted))
	for i, idx := range unwanted {
		ids[i] = strconv.Itoa(idx)
	}
	resp, body, err := q.postForm(ctx, "/api/v2/torrents/filePrio",
		url.Values{"hash": {hash}, "id": {strings.Join(ids, "|")}, "priority": {"0"}})
	if err != nil {
		return fmt.Errorf("qBittorrent: torrent added, but selecting files failed: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("qBittorrent: torrent added, but selecting files failed: %w", statusError(resp, body))
	}
	return nil
}

// waitTorrent polls until qBittorrent lists the torrent's files.
func (q *qBittorrent) waitTorrent(ctx context.Context, hash string) error {
	ticker := time.NewTicker(waitPollInterval)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			endpoint(q.base, "/api/v2/torrents/files")+"?"+url.Values{"hash": {hash}}.Encode(), nil)
		if err != nil {
			return err
		}
		resp, body, err := q.do(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			var files []json.RawMessage
			if json.Unmarshal(body, &files) == nil && len(files) > 0 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("qBittorrent: torrent added, but it did not show up in time to select files")
		case <-ticker.C:
		}
	}
}

// start resumes a stopped torrent: torrents/start (5.x), else torrents/resume (4.x).
func (q *qBittorrent) start(ctx context.Context, hash string) error {
	for _, path := range []string{"/api/v2/torrents/start", "/api/v2/torrents/resume"} {
		resp, body, err := q.postForm(ctx, path, url.Values{"hashes": {hash}})
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusNotFound {
			continue
		}
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("qBittorrent: files selected, but starting the torrent failed: %w", statusError(resp, body))
		}
		return nil
	}
	return errors.New("qBittorrent: files selected, but starting the torrent failed")
}

func (q *qBittorrent) authError() error {
	if strings.TrimSpace(q.cfg.ApiKey) != "" {
		return errors.New("qBittorrent: API key rejected (needs qBittorrent 5.2 or later)")
	}
	return errors.New("qBittorrent: not authorized")
}

func sanitizeFileName(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\r', '\n':
			return '_'
		}
		return r
	}, name)
}
