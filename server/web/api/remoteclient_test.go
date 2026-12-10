package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	sets "server/settings"
)

func remoteClientRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/remoteclient", remoteClientStatus)
	router.POST("/remoteclient", remoteClientAdd)
	return router
}

func serveRemoteClient(router *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

const testMagnet = "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"

func TestRemoteClientAPI(t *testing.T) {
	var gotFilename string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method    string         `json:"method"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "session-get" {
			io.WriteString(w, `{"result":"success","arguments":{"version":"4.0.6"}}`)
			return
		}
		gotFilename, _ = req.Arguments["filename"].(string)
		io.WriteString(w, `{"result":"success","arguments":{"torrent-added":{"id":1}}}`)
	}))
	defer fake.Close()

	old := sets.BTsets
	t.Cleanup(func() { sets.BTsets = old })
	sets.BTsets = &sets.BTSets{}
	router := remoteClientRouter()

	// Disabled: status says so and add is refused.
	if w := serveRemoteClient(router, http.MethodGet, "/remoteclient", ""); !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("status body = %s", w.Body.String())
	}
	if w := serveRemoteClient(router, http.MethodPost, "/remoteclient", `{"link":"`+testMagnet+`"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("disabled add: status = %d", w.Code)
	}

	sets.BTsets.RemoteClient = sets.RemoteClientConfig{Enabled: true, Type: sets.RemoteClientTransmission, URL: fake.URL}

	w := serveRemoteClient(router, http.MethodGet, "/remoteclient", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"enabled":true`) ||
		!strings.Contains(w.Body.String(), `"version":"Transmission 4.0.6"`) {
		t.Fatalf("status: code = %d body = %s", w.Code, w.Body.String())
	}

	w = serveRemoteClient(router, http.MethodPost, "/remoteclient", `{"link":"`+testMagnet+`&amp;dn=Movie","title":"Movie"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"hash":"0123456789abcdef0123456789abcdef01234567"`) {
		t.Fatalf("add: status = %d body = %s", w.Code, w.Body.String())
	}
	if !strings.HasPrefix(gotFilename, testMagnet) || !strings.Contains(gotFilename, "dn=Movie") {
		t.Fatalf("client got filename %q", gotFilename)
	}

	// A magnet has no file list, so files can't be selected.
	if w := serveRemoteClient(router, http.MethodPost, "/remoteclient", `{"link":"`+testMagnet+`","files":[1]}`); w.Code != http.StatusConflict {
		t.Fatalf("files on magnet: status = %d body = %s", w.Code, w.Body.String())
	}
	if w := serveRemoteClient(router, http.MethodPost, "/remoteclient", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("empty add: status = %d", w.Code)
	}

	// Status reports connection errors without failing.
	sets.BTsets.RemoteClient.URL = "http://127.0.0.1:1"
	w = serveRemoteClient(router, http.MethodGet, "/remoteclient", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"error":`) || strings.Contains(w.Body.String(), `"version"`) {
		t.Fatalf("status error: code = %d body = %s", w.Code, w.Body.String())
	}
}
