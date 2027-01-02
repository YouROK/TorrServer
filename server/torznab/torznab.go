package torznab

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"server/log"
	"server/rutor/models"
	"server/settings"
	"server/version"
)

const (
	searchTimeout        = 6 * time.Second
	maxConcurrentIndexes = 4
)

type TorznabAttribute struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type TorznabEnclosure struct {
	URL    string `xml:"url,attr"`
	Length int64  `xml:"length,attr"`
	Type   string `xml:"type,attr"`
}

type TorznabItem struct {
	Title       string             `xml:"title"`
	Link        string             `xml:"link"`
	Description string             `xml:"description"`
	PubDate     string             `xml:"pubDate"`
	Size        int64              `xml:"size"`
	Indexer     string             `xml:"jackettindexer"`
	Prowlarr    string             `xml:"prowlarrindexer"`
	Enclosure   []TorznabEnclosure `xml:"enclosure"`
	Attributes  []TorznabAttribute `xml:"attr"`
}

type TorznabChannel struct {
	Items []TorznabItem `xml:"item"`
}

type TorznabResponse struct {
	XMLName xml.Name        `xml:"rss"`
	Channel *TorznabChannel `xml:"channel"`
}

// httpGet performs a GET request with a browser-like User-Agent, because
// some Torznab indexers (e.g. behind a WAF) return 403 without one.
func httpGet(ctx context.Context, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "TorrServer-Torznab/"+version.Version)
	return http.DefaultClient.Do(req)
}

// buildAPIURL normalizes a Torznab host and returns the parsed URL
// pointing to the "api" endpoint. It accepts hosts with or without an
// http(s):// scheme and with or without a trailing "/api" or "/api/" segment.
func buildAPIURL(host string) (*url.URL, error) {
	host = strings.TrimSpace(host)
	if !strings.HasPrefix(host, "http://") && !strings.HasPrefix(host, "https://") {
		host = "http://" + host
	}
	host = strings.TrimRight(host, "/")
	host = strings.TrimSuffix(host, "/api")
	host = strings.TrimRight(host, "/")

	return url.Parse(host + "/api")
}

// decodeXML decodes an XML response into v. The XML decoder skips text outside
// of elements, so for a body with no XML at all it only reports EOF. Such a
// response usually means a wrong host, so the error says what was received.
func decodeXML(resp *http.Response, v any) error {
	body := bufio.NewReader(resp.Body)
	first, err := firstRune(body)
	if errors.Is(err, io.EOF) {
		return errors.New("empty response")
	}
	if err != nil {
		return err
	}
	if first != '<' {
		// Only the path: the query has the API key.
		msg := fmt.Sprintf("response from %s is not XML (content type %q)", resp.Request.URL.Path, resp.Header.Get("Content-Type"))
		if first == '{' {
			msg += "; for Prowlarr, add the indexer ID to the host, like http://localhost:9696/1"
		}
		return errors.New(msg)
	}
	if err := xml.NewDecoder(body).Decode(v); err != nil {
		return fmt.Errorf("invalid xml response: %v", err)
	}
	return nil
}

// firstRune returns the first character that is not a space or a byte order
// mark, and leaves it unread.
func firstRune(r *bufio.Reader) (rune, error) {
	for {
		c, _, err := r.ReadRune()
		if err != nil {
			return 0, err
		}
		if c != '\ufeff' && !unicode.IsSpace(c) {
			return c, r.UnreadRune()
		}
	}
}

func Search(query string, index int) []*models.TorrentDetails {
	results, _ := SearchContext(context.Background(), query, index)
	return results
}

// SearchContext searches configured indexes within a shared deadline. It
// returns results in configuration order and zero-based positions of indexes
// that failed or could not run before cancellation.
func SearchContext(ctx context.Context, query string, index int) ([]*models.TorrentDetails, []int) {
	config := settings.BTsets
	if config == nil || !config.EnableTorznabSearch {
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()

	indexes := config.TorznabUrls
	first, end := 0, len(indexes)
	if index >= 0 && index < len(indexes) {
		first, end = index, index+1
	}
	var selected []int
	for i := first; i < end; i++ {
		if indexes[i].Host != "" && indexes[i].Key != "" {
			selected = append(selected, i)
		}
	}

	type indexResult struct {
		torrents []*models.TorrentDetails
		ok       bool
	}
	outcomes := make([]indexResult, len(selected))
	slots := make(chan struct{}, maxConcurrentIndexes)
	var workers sync.WaitGroup
schedule:
	for i, selectedIndex := range selected {
		select {
		case <-ctx.Done():
			break schedule
		case slots <- struct{}{}:
		}
		workers.Go(func() {
			defer func() { <-slots }()
			if ctx.Err() == nil {
				torrents, ok := searchOne(ctx, indexes[selectedIndex], query)
				outcomes[i] = indexResult{torrents: torrents, ok: ok}
			}
		})
	}
	workers.Wait()

	var results []*models.TorrentDetails
	var failedIndexes []int
	for i, outcome := range outcomes {
		if outcome.ok {
			results = append(results, outcome.torrents...)
		} else {
			failedIndexes = append(failedIndexes, selected[i])
		}
	}
	if len(failedIndexes) > 0 {
		log.TLogln("Torznab search failed for indexes", failedIndexes)
	}
	return results, failedIndexes
}

func searchOne(ctx context.Context, config settings.TorznabConfig, query string) ([]*models.TorrentDetails, bool) {
	u, err := buildAPIURL(config.Host)
	if err != nil {
		return nil, false
	}

	q := u.Query()
	q.Set("apikey", config.Key)
	q.Set("t", "search")
	q.Set("q", query)

	switch config.CatType {
	case settings.CategoryAll:
	case settings.CategoryManual:
		if config.Categories != "" {
			q.Set("cat", config.Categories)
		}
	default:
		q.Set("cat", "5000,2000") // Movies, TV
	}

	u.RawQuery = q.Encode()

	resp, err := httpGet(ctx, u.String())
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, false
	}

	var torznabResp TorznabResponse
	if err := decodeXML(resp, &torznabResp); err != nil || torznabResp.Channel == nil {
		return nil, false
	}

	var results []*models.TorrentDetails
	for _, item := range torznabResp.Channel.Items {
		if ctx.Err() != nil {
			return nil, false
		}
		if item.Indexer == "" {
			item.Indexer = item.Prowlarr
		}
		detail := &models.TorrentDetails{
			Title:      item.Title,
			Name:       item.Title, // Use Title as Name for now
			Link:       item.Link,
			Tracker:    item.Indexer,
			CreateDate: parseDate(item.PubDate),
		}

		if len(item.Enclosure) > 0 {
			detail.Link = item.Enclosure[0].URL
			detail.Size = formatSize(item.Enclosure[0].Length)
		} else {
			detail.Size = formatSize(item.Size)
		}

		for _, attr := range item.Attributes {
			if attr.Name == "magneturl" {
				detail.Magnet = attr.Value
				detail.Hash = extractHash(detail.Magnet)
			}
			if attr.Name == "seeders" {
				detail.Seed, _ = strconv.Atoi(attr.Value)
			}
			if attr.Name == "peers" {
				detail.Peer, _ = strconv.Atoi(attr.Value)
			}
		}

		// Fallback if magnet not in attributes but link is a magnet
		if detail.Magnet == "" && strings.HasPrefix(detail.Link, "magnet:") {
			detail.Magnet = detail.Link
			detail.Hash = extractHash(detail.Magnet)
		}

		results = append(results, detail)
	}

	return results, true
}

func Test(host, key string) error {
	if !strings.HasSuffix(host, "/") {
		host += "/"
	}

	u, err := buildAPIURL(host)
	if err != nil {
		return err
	}

	q := u.Query()
	q.Set("apikey", key)
	q.Set("t", "caps")
	u.RawQuery = q.Encode()

	resp, err := httpGet(context.Background(), u.String())
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status: %s", resp.Status)
	}

	var probe struct {
		XMLName     xml.Name
		Code        string `xml:"code,attr"`
		Description string `xml:"description,attr"`
	}

	if err := decodeXML(resp, &probe); err != nil {
		return err
	}

	if probe.XMLName.Local == "error" {
		msg := probe.Description
		if msg == "" {
			msg = probe.Code
		}
		return fmt.Errorf("api error: %s", msg)
	}

	if probe.XMLName.Local != "caps" {
		return fmt.Errorf("unexpected xml root: %s", probe.XMLName.Local)
	}

	return nil
}

func parseDate(dateStr string) time.Time {
	// RFC1123 is common in RSS
	t, err := time.Parse(time.RFC1123, dateStr)
	if err != nil {
		// Try RFC1123Z
		t, err = time.Parse(time.RFC1123Z, dateStr)
		if err != nil {
			return time.Now()
		}
	}
	return t
}

func formatSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func extractHash(magnet string) string {
	if strings.HasPrefix(magnet, "magnet:?") {
		u, err := url.Parse(magnet)
		if err == nil {
			xt := u.Query().Get("xt")
			if strings.HasPrefix(xt, "urn:btih:") {
				return strings.TrimPrefix(xt, "urn:btih:")
			}
		}
	}
	return ""
}
