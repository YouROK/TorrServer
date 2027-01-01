package torznab

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

	results := searchOne(srv.URL, "key", "", settings.CategoryAll, "q")
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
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
	if results := searchOne(host, "key", "", settings.CategoryAll, "q"); len(results) != 1 {
		t.Fatalf("searchOne(%q) got %d results, want 1", host, len(results))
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
