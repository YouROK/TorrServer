package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"server/rutor/models"
	sets "server/settings"
)

func TestTorznabSearchReportsFailedIndexes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/error/api":
			_, _ = w.Write([]byte(`<error code="100" description="private indexer response"/>`))
		case "/success/api":
			_, _ = w.Write([]byte(`<rss><channel><item><title>Result</title></item></channel></rss>`))
		case "/empty/api":
			_, _ = w.Write([]byte(`<rss><channel/></rss>`))
		case "/unavailable/api":
			http.Error(w, "private indexer response", http.StatusServiceUnavailable)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	defer srv.Close()

	oldSettings := sets.BTsets
	t.Cleanup(func() { sets.BTsets = oldSettings })
	sets.BTsets = &sets.BTSets{
		EnableTorznabSearch: true,
		TorznabUrls: []sets.TorznabConfig{
			{Host: srv.URL + "/error", Key: "private-key"},
			{},
			{Host: srv.URL + "/success", Key: "private-key"},
			{Host: srv.URL + "/empty", Key: "private-key"},
			{Host: srv.URL + "/unavailable", Key: "private-key"},
		},
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/torznab/search/*query", torznabSearch)
	for _, tc := range []struct {
		name, index, failed, title string
	}{
		{name: "partial success", index: "-1", failed: "0,4", title: "Result"},
		{name: "selected failure", index: "4", failed: "4"},
		{name: "selected success", index: "2", title: "Result"},
		{name: "empty success", index: "3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/torznab/search/?query=example&index="+tc.index, nil)
			router.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", w.Code)
			}
			if got := w.Header().Get("X-Torznab-Failed-Indexes"); got != tc.failed {
				t.Errorf("failure header = %q, want %q", got, tc.failed)
			}
			if tc.title == "" {
				if got := w.Body.String(); got != "[]" {
					t.Errorf("body = %q, want []", got)
				}
				return
			}
			var results []models.TorrentDetails
			if err := json.Unmarshal(w.Body.Bytes(), &results); err != nil || len(results) != 1 || results[0].Title != tc.title {
				t.Fatalf("body = %s, want one result titled %q", w.Body.String(), tc.title)
			}
			for _, private := range []string{"private-key", "private indexer response", srv.URL} {
				if strings.Contains(w.Body.String(), private) {
					t.Errorf("body contains private indexer information")
				}
			}
		})
	}
}

func TestTorznabSearchCancelsIndexRequest(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<rss><channel>`))
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-release:
		}
	}))
	defer srv.Close()

	oldSettings := sets.BTsets
	t.Cleanup(func() { sets.BTsets = oldSettings })
	sets.BTsets = &sets.BTSets{
		EnableTorznabSearch: true,
		TorznabUrls:         []sets.TorznabConfig{{Host: srv.URL, Key: "key"}},
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/torznab/search/*query", torznabSearch)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/torznab/search/?query=example", nil)
	go func() {
		defer close(done)
		router.ServeHTTP(w, r)
	}()
	defer func() {
		cancel()
		close(release)
		<-done
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("index request did not start")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelling the search did not cancel the index request")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("search handler did not finish after cancellation")
	}
}
