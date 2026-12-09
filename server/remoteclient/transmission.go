package remoteclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"server/settings"
)

const transmissionSessionHeader = "X-Transmission-Session-Id"

// transmission talks to the Transmission RPC interface.
// https://github.com/transmission/transmission/blob/main/docs/rpc-spec.md
type transmission struct {
	cfg      settings.RemoteClientConfig
	endpoint string
	http     *http.Client

	mu        sync.Mutex
	sessionID string
}

func newTransmission(cfg settings.RemoteClientConfig, base *url.URL) *transmission {
	ep := *base
	if ep.Path == "" {
		// Bare host:port given: use the default RPC path.
		ep.Path = "/transmission/rpc"
	}
	return &transmission{
		cfg:      cfg,
		endpoint: ep.String(),
		http:     &http.Client{Timeout: requestTimeout},
	}
}

type trRequest struct {
	Method    string         `json:"method"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

type trResponse struct {
	Result    string          `json:"result"`
	Arguments json.RawMessage `json:"arguments"`
}

func (t *transmission) call(ctx context.Context, method string, args map[string]any, out any) error {
	payload, err := json.Marshal(trRequest{Method: method, Arguments: args})
	if err != nil {
		return err
	}
	// The first call usually gets 409 with a fresh session id; retry once with it.
	for range 2 {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if t.cfg.Username != "" || t.cfg.Password != "" {
			req.SetBasicAuth(t.cfg.Username, t.cfg.Password)
		}
		t.mu.Lock()
		if t.sessionID != "" {
			req.Header.Set(transmissionSessionHeader, t.sessionID)
		}
		t.mu.Unlock()

		resp, err := t.http.Do(req)
		if err != nil {
			return err
		}
		body := readBody(resp.Body)
		resp.Body.Close()

		switch resp.StatusCode {
		case http.StatusConflict:
			t.mu.Lock()
			t.sessionID = resp.Header.Get(transmissionSessionHeader)
			t.mu.Unlock()
			continue
		case http.StatusUnauthorized:
			return errors.New("Transmission: wrong username or password")
		case http.StatusForbidden:
			return errors.New("Transmission: access denied (check rpc-whitelist)")
		case http.StatusOK:
		default:
			return statusError(resp, body)
		}

		var r trResponse
		if err := json.Unmarshal(body, &r); err != nil {
			return fmt.Errorf("Transmission: bad response: %w", err)
		}
		if r.Result != "success" {
			return fmt.Errorf("Transmission: %s", r.Result)
		}
		if out != nil && len(r.Arguments) > 0 {
			if err := json.Unmarshal(r.Arguments, out); err != nil {
				return fmt.Errorf("Transmission: bad response: %w", err)
			}
		}
		return nil
	}
	return errors.New("Transmission: could not obtain session id")
}

func (t *transmission) Version(ctx context.Context) (string, error) {
	var out struct {
		Version string `json:"version"`
	}
	if err := t.call(ctx, "session-get", map[string]any{"fields": []string{"version"}}, &out); err != nil {
		return "", err
	}
	return "Transmission " + out.Version, nil
}

func (t *transmission) Add(ctx context.Context, tor Torrent) (Result, error) {
	args := map[string]any{}
	switch {
	case len(tor.File) > 0:
		args["metainfo"] = base64.StdEncoding.EncodeToString(tor.File)
	case tor.Magnet != "":
		args["filename"] = tor.Magnet
	default:
		return Result{}, errors.New("nothing to add")
	}
	if len(tor.Unwanted) > 0 {
		if len(tor.File) == 0 {
			return Result{}, ErrNoMetadata
		}
		args["files-unwanted"] = tor.Unwanted
	}
	if p := strings.TrimSpace(t.cfg.SavePath); p != "" {
		args["download-dir"] = p
	}
	if c := strings.TrimSpace(t.cfg.Category); c != "" {
		args["labels"] = []string{c}
	}
	if t.cfg.Paused {
		args["paused"] = true
	}
	var out struct {
		Added     json.RawMessage `json:"torrent-added"`
		Duplicate json.RawMessage `json:"torrent-duplicate"`
	}
	if err := t.call(ctx, "torrent-add", args, &out); err != nil {
		return Result{}, err
	}
	return Result{Duplicate: len(out.Duplicate) > 0 && len(out.Added) == 0}, nil
}
