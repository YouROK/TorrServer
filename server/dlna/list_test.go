package dlna

import (
	"encoding/xml"
	"net/url"
	"path"
	"strings"
	"testing"

	"github.com/anacrolix/dms/upnpav"

	"server/settings"
	"server/torr/state"
)

func TestGetLinkFollowsHTTPSMode(t *testing.T) {
	oldSsl, oldArgs, oldPort, oldSslPort := settings.Ssl, settings.Args, settings.Port, settings.SslPort
	t.Cleanup(func() {
		settings.Ssl, settings.Args, settings.Port, settings.SslPort = oldSsl, oldArgs, oldPort, oldSslPort
	})
	settings.Port, settings.SslPort = "8090", "8091"

	tests := []struct {
		args *settings.ExecArgs
		want string
	}{
		{&settings.ExecArgs{}, "http://192.168.1.10:8090/play"},
		{&settings.ExecArgs{Ssl: true}, "http://192.168.1.10:8090/play"},
		{&settings.ExecArgs{Ssl: true, ForceHTTPS: true, HTTPMedia: true}, "http://192.168.1.10:8090/play"},
		{&settings.ExecArgs{Ssl: true, ForceHTTPS: true}, "https://192.168.1.10:8091/play"},
		{&settings.ExecArgs{Ssl: true, HTTPSOnly: true}, "https://192.168.1.10:8091/play"},
	}
	for _, tt := range tests {
		settings.Ssl, settings.Args = tt.args.Ssl, tt.args
		for _, host := range []string{"192.168.1.10:1900", "http://192.168.1.10:1900"} {
			if got := getLink(host, "play"); got != tt.want {
				t.Errorf("%+v, host %q: getLink = %q, want %q", *tt.args, host, got, tt.want)
			}
		}
	}
}

// dmsObjectPath mirrors how github.com/anacrolix/dms turns an ObjectID into the path
// passed to the browse handlers (contentDirectoryService.objectFromID).
func dmsObjectPath(t *testing.T, id string) string {
	t.Helper()
	p, err := url.QueryUnescape(id)
	if err != nil {
		t.Fatalf("QueryUnescape(%q): %v", id, err)
	}
	return path.Clean(p)
}

const testHash = "0123456789abcdef0123456789abcdef01234567"

func TestFindFileByObjectPath(t *testing.T) {
	parent := "%2F" + testHash
	files := []*state.TorrentFileStat{
		{Id: 1, Path: "Show/S01/E01.mkv"},
		{Id: 2, Path: "Show/S02/E01.mkv"},
		{Id: 3, Path: "Movie (2020) A+B.mkv"},
		{Id: 4, Path: "Фильм’s 100% & co #1?.mkv"},
		{Id: 5, Path: "single.mkv"},
		nil,
	}

	// IDs as emitted by BrowseDirectChildren, written out literally.
	tests := []struct {
		id     string
		wantID int
	}{
		{"%2F" + testHash + "%2FShow%2FS01%2FE01.mkv", 1},
		{"%2F" + testHash + "%2FShow%2FS02%2FE01.mkv", 2},
		{"%2F" + testHash + "%2FMovie%20%282020%29%20A+B.mkv", 3},
		{"%2F" + testHash + "%2F%D0%A4%D0%B8%D0%BB%D1%8C%D0%BC%E2%80%99s%20100%25%20&%20co%20%231%3F.mkv", 4},
		{"%2F" + testHash + "%2Fsingle.mkv", 5},
	}
	for _, tt := range tests {
		if got := fileObjectID(parent, files[tt.wantID-1].Path); got != tt.id {
			t.Errorf("fileObjectID(%q) = %q, want %q", files[tt.wantID-1].Path, got, tt.id)
		}
		objPath := dmsObjectPath(t, tt.id)
		got := findFileByObjectPath(parent, objPath, files)
		if got == nil || got.Id != tt.wantID {
			t.Errorf("object path %q: got %+v, want id %d", objPath, got, tt.wantID)
		}
	}

	for _, objPath := range []string{"/" + testHash + "/missing.mkv", "/" + testHash + "/Show/S03/E01.mkv", "/" + testHash + "/E01.mkv"} {
		if got := findFileByObjectPath(parent, objPath, files); got != nil {
			t.Errorf("object path %q: got %+v, want nil", objPath, got)
		}
	}

	// "A+B" and "A B" decode to the same path: never guess.
	collide := []*state.TorrentFileStat{{Id: 1, Path: "A+B.mkv"}, {Id: 2, Path: "A B.mkv"}}
	for _, f := range collide {
		objPath := dmsObjectPath(t, fileObjectID(parent, f.Path))
		if got := findFileByObjectPath(parent, objPath, collide); got != nil {
			t.Errorf("ambiguous object path %q: got %+v, want nil", objPath, got)
		}
	}
}

func TestFileMetaFromStats(t *testing.T) {
	oldSsl, oldArgs, oldPort, oldSets := settings.Ssl, settings.Args, settings.Port, settings.BTsets
	t.Cleanup(func() {
		settings.Ssl, settings.Args, settings.Port, settings.BTsets = oldSsl, oldArgs, oldPort, oldSets
	})
	settings.Ssl, settings.Args, settings.Port, settings.BTsets = false, &settings.ExecArgs{}, "8090", &settings.BTSets{}

	files := []*state.TorrentFileStat{
		{Id: 1, Path: "Movie/info.nfo", Length: 100},
		{Id: 2, Path: "Movie/Movie.2020.1080p.mkv", Length: 5512091237},
	}
	objPath := "/" + testHash + "/Movie/Movie.2020.1080p.mkv"

	ret := fileMetaFromStats(objPath, "192.168.1.10:1900", testHash, "Movie", files)
	item, ok := ret.(upnpav.Item)
	if !ok {
		t.Fatalf("got %T, want upnpav.Item", ret)
	}
	if want := "%2F" + testHash + "%2FMovie%2FMovie.2020.1080p.mkv"; item.ID != want {
		t.Errorf("ID = %q, want %q", item.ID, want)
	}
	if want := "%2F" + testHash; item.ParentID != want {
		t.Errorf("ParentID = %q, want %q", item.ParentID, want)
	}
	if item.Class != "object.item.videoItem" {
		t.Errorf("Class = %q, want object.item.videoItem", item.Class)
	}
	if len(item.Res) != 1 {
		t.Fatalf("got %d resources, want 1", len(item.Res))
	}
	res := item.Res[0]
	if want := "http://192.168.1.10:8090/play/" + testHash + "/2"; res.URL != want {
		t.Errorf("res URL = %q, want %q", res.URL, want)
	}
	if !strings.HasPrefix(res.ProtocolInfo, "http-get:*:video/x-matroska:") || res.Size != 5512091237 {
		t.Errorf("res = %+v", res)
	}
	xmlOut, err := xml.Marshal(ret)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<item ", "<upnp:class>object.item.videoItem</upnp:class>", "<res ", "/play/" + testHash + "/2</res>"} {
		if !strings.Contains(string(xmlOut), want) {
			t.Errorf("marshalled metadata lacks %q: %s", want, xmlOut)
		}
	}

	// Not found and non-media files: nil, so getTorrentMeta keeps its old answer.
	for _, p := range []string{"/" + testHash + "/Movie/missing.mkv", "/" + testHash + "/Movie/info.nfo"} {
		if ret := fileMetaFromStats(p, "192.168.1.10:1900", testHash, "Movie", files); ret != nil {
			t.Errorf("%q: got %#v, want nil", p, ret)
		}
	}
}
