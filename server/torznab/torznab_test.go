package torznab

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"server/settings"
)

func TestSearchOneFormatsSizeInBinaryUnits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<rss><channel>
<item><title>a</title><enclosure url="magnet:?xt=urn:btih:aa" length="1610612736" type="application/x-bittorrent"/></item>
<item><title>b</title><size>512</size></item>
</channel></rss>`))
	}))
	defer srv.Close()

	results, ok := searchOne(t.Context(), settings.TorznabConfig{Host: srv.URL, Key: "key", CatType: settings.CategoryAll}, "q")
	if !ok || len(results) != 2 {
		t.Fatalf("got %d results (ok = %v), want 2", len(results), ok)
	}
	if results[0].Size != "1.5 GiB" {
		t.Errorf("size = %q, want %q", results[0].Size, "1.5 GiB")
	}
	if results[1].Size != "512 B" {
		t.Errorf("size = %q, want %q", results[1].Size, "512 B")
	}
}

func TestSearchOneAcceptsHostWithoutScheme(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") == "caps" {
			w.Write([]byte(`<caps></caps>`))
			return
		}
		w.Write([]byte(`<rss><channel><item><title>a</title><size>1</size></item></channel></rss>`))
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	if err := Test(host, "key"); err != nil {
		t.Fatalf("Test(%q) = %v", host, err)
	}
	if results, ok := searchOne(t.Context(), settings.TorznabConfig{Host: host, Key: "key", CatType: settings.CategoryAll}, "q"); !ok || len(results) != 1 {
		t.Fatalf("searchOne(%q) got %d results (ok = %v), want 1", host, len(results), ok)
	}
}

func TestExplainsResponseThatIsNotXML(t *testing.T) {
	const json = "\n" + `{"current":"v1","deprecated":[]}`
	for _, tc := range []struct {
		name, contentType, body string
		want                    []string
	}{
		{"Prowlarr without an indexer ID", "application/json", json, []string{"application/json", "/api", "indexer ID"}},
		{"plain text", "text/plain", "not found", []string{"not XML", "text/plain"}},
		{"empty", "text/xml", "", []string{"empty"}},
		{"broken XML", "text/xml", "<caps>", []string{"invalid xml response"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			err := Test(srv.URL, "secret")
			if err == nil {
				t.Fatal("Test() = nil, want an error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Test() = %q, want it to contain %q", err, want)
				}
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("Test() = %q, it contains the API key", err)
			}
		})
	}
}

func TestAcceptsXMLAfterBOMAndSpaces(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("\ufeff\r\n <caps></caps>"))
	}))
	defer srv.Close()

	if err := Test(srv.URL, "key"); err != nil {
		t.Fatalf("Test() = %v", err)
	}
}

func TestSearchDeadlineKeepsFastResults(t *testing.T) {
	stalled := make(chan struct{})
	cancelled := make(chan struct{})
	release := make(chan struct{})
	fast := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow/api":
			_, _ = w.Write([]byte(`<rss><channel>`))
			w.(http.Flusher).Flush()
			close(stalled)
			select {
			case <-r.Context().Done():
				close(cancelled)
			case <-release:
			}
		case "/fast/api":
			_, _ = w.Write([]byte(`<rss><channel><item><title>Fast result</title></item></channel></rss>`))
			close(fast)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	defer srv.Close()

	setSearchIndexes(t, []settings.TorznabConfig{
		{Host: srv.URL + "/slow", Key: "key"},
		{Host: srv.URL + "/fast", Key: "key"},
	})

	type searchReport struct {
		titles  []string
		elapsed time.Duration
	}
	done := make(chan searchReport, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		started := time.Now()
		results := Search("example", -1)
		report := searchReport{elapsed: time.Since(started)}
		for _, result := range results {
			report.titles = append(report.titles, result.Title)
		}
		done <- report
	}()
	// Allow a serial implementation to finish cleanly after reporting failure.
	defer func() {
		close(release)
		<-finished
	}()

	select {
	case <-stalled:
	case <-time.After(3 * time.Second):
		t.Error("slow index did not start")
	}
	select {
	case <-fast:
	case <-time.After(3 * time.Second):
		t.Error("fast index did not reply while the slow index body was stalled")
	}
	select {
	case <-cancelled:
	case <-time.After(8 * time.Second):
		t.Error("slow index request was not cancelled while reading its body")
	}
	select {
	case report := <-done:
		if len(report.titles) != 1 || report.titles[0] != "Fast result" {
			t.Errorf("titles = %q, want [Fast result]", report.titles)
		}
		if report.elapsed < 5500*time.Millisecond || report.elapsed > 7500*time.Millisecond {
			t.Errorf("search took %v, want around 6 seconds", report.elapsed)
		}
	case <-time.After(time.Second):
		t.Error("search did not finish")
	}
}

func setSearchIndexes(t *testing.T, indexes []settings.TorznabConfig) {
	t.Helper()
	oldSettings := settings.BTsets
	settings.BTsets = &settings.BTSets{EnableTorznabSearch: true, TorznabUrls: indexes}
	t.Cleanup(func() { settings.BTsets = oldSettings })
}

func TestSearchContextLimitsConcurrencyAndKeepsOrder(t *testing.T) {
	const limit = 4
	const count = 10
	started := make(chan struct{}, count)
	release := make(chan struct{})
	releaseFirst := make(chan struct{})
	var active atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := active.Add(1); n > limit {
			t.Errorf("%d simultaneous index requests, limit is %d", n, limit)
		}
		defer active.Add(-1)
		started <- struct{}{}
		name := r.URL.Query().Get("apikey")
		gate := release
		if name == "Index 0" {
			gate = releaseFirst
		}
		select {
		case <-gate:
			_, _ = fmt.Fprintf(w, `<rss><channel><item><title>%s</title></item></channel></rss>`, name)
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	var indexes []settings.TorznabConfig
	var want []string
	for i := range count {
		name := fmt.Sprintf("Index %d", i)
		indexes = append(indexes, settings.TorznabConfig{Host: srv.URL, Key: name})
		want = append(want, name)
	}
	setSearchIndexes(t, indexes)

	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	var titles []string
	var failed []int
	go func() {
		defer close(finished)
		results, failures := SearchContext(ctx, "example", -1)
		failed = failures
		for _, result := range results {
			titles = append(titles, result.Title)
		}
	}()
	defer func() {
		cancel()
		<-finished
	}()

	guard := time.NewTimer(4 * time.Second)
	defer guard.Stop()
	for range limit {
		select {
		case <-started:
		case <-guard.C:
			t.Fatal("first four index requests did not run in parallel")
		}
	}
	select {
	case <-started:
		t.Fatal("a fifth index started while four requests were still blocked")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	for range count - limit {
		select {
		case <-started:
		case <-guard.C:
			t.Fatal("queued indexes did not start after requests completed")
		}
	}
	// Results from later indexes arrive before the first configured index.
	close(releaseFirst)
	select {
	case <-finished:
	case <-guard.C:
		t.Fatal("search did not finish after all indexes replied")
	}
	if !reflect.DeepEqual(titles, want) || len(failed) != 0 {
		t.Errorf("titles = %q, failures = %v, want %q and no failures", titles, failed, want)
	}
}
