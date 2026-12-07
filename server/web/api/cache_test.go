package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	config "server/settings"
	"server/torr"
	"server/web/auth"
)

func TestClearCacheRequiresAuthAndValidRequest(t *testing.T) {
	previousMode, previousAuth := gin.Mode(), config.HttpAuth
	t.Cleanup(func() {
		gin.SetMode(previousMode)
		config.HttpAuth = previousAuth
	})
	gin.SetMode(gin.TestMode)
	config.HttpAuth = true
	const username, password = "test-user", "test-password"
	router := gin.New()
	router.Use(auth.BasicAuth(gin.Accounts{username: password}))
	SetupRoute(router)

	for _, tc := range []struct {
		name          string
		body          string
		authenticated bool
		status        int
	}{
		{"unauthenticated", `{"action":"clear","hash":"0123456789abcdef0123456789abcdef01234567"}`, false, http.StatusUnauthorized},
		{"empty hash", `{"action":"clear"}`, true, http.StatusBadRequest},
		{"malformed hash", `{"action":"clear","hash":"zz"}`, true, http.StatusNotFound},
		{"file index", `{"action":"clear","hash":"0123456789abcdef0123456789abcdef01234567","index":1}`, true, http.StatusBadRequest},
		{"malformed JSON", `{"action":"clear"`, true, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/cache", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			if tc.authenticated {
				req.SetBasicAuth(username, password)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("status=%d, want %d, response=%q", w.Code, tc.status, w.Body.String())
			}
			if !tc.authenticated {
				if w.Header().Get("WWW-Authenticate") == "" {
					t.Fatal("unauthorized response is missing its authentication challenge")
				}
				return
			}
			var problem struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || problem.Error == "" {
				t.Errorf("expected a JSON error, got %q (%v)", w.Body.String(), err)
			}
		})
	}
}

func TestMoveCacheRequiresAuthAndValidRequest(t *testing.T) {
	previousMode, previousAuth := gin.Mode(), config.HttpAuth
	t.Cleanup(func() { gin.SetMode(previousMode); config.HttpAuth = previousAuth })
	gin.SetMode(gin.TestMode)
	config.HttpAuth = true
	router := gin.New()
	router.Use(auth.BasicAuth(gin.Accounts{"user": "password"}))
	SetupRoute(router)
	for _, tc := range []struct {
		name, body    string
		authenticated bool
		status        int
	}{
		{"unauthenticated", `{"action":"move","hash":"0123456789abcdef0123456789abcdef01234567","index":1,"direction":"up"}`, false, http.StatusUnauthorized},
		{"empty hash", `{"action":"move","index":1,"direction":"up"}`, true, http.StatusBadRequest},
		{"whole torrent", `{"action":"move","hash":"0123456789abcdef0123456789abcdef01234567","index":0,"direction":"up"}`, true, http.StatusBadRequest},
		{"negative index", `{"action":"move","hash":"0123456789abcdef0123456789abcdef01234567","index":-1,"direction":"up"}`, true, http.StatusBadRequest},
		{"missing direction", `{"action":"move","hash":"0123456789abcdef0123456789abcdef01234567","index":1}`, true, http.StatusBadRequest},
		{"invalid direction", `{"action":"move","hash":"0123456789abcdef0123456789abcdef01234567","index":1,"direction":"top"}`, true, http.StatusBadRequest},
		{"malformed hash", `{"action":"move","hash":"zz","index":1,"direction":"down"}`, true, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/cache", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			if tc.authenticated {
				req.SetBasicAuth("user", "password")
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			if response.Code != tc.status {
				t.Fatalf("status=%d, want %d: %s", response.Code, tc.status, response.Body.String())
			}
		})
	}
}

func TestManualCacheErrorsHaveActionableHTTPStatuses(t *testing.T) {
	previousMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(previousMode) })
	for _, tc := range []struct {
		err    error
		status int
	}{
		{os.ErrInvalid, http.StatusBadRequest},
		{torr.ErrManualCacheNotQueued, http.StatusConflict},
		{torr.ErrManualCacheBusy, http.StatusConflict},
		{torr.ErrManualCacheQueueFull, http.StatusTooManyRequests},
		{torr.ErrManualCacheUnavailable, http.StatusServiceUnavailable},
		{torr.ErrManualCacheTorrentNotFound, http.StatusNotFound},
	} {
		response := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(response)
		writeManualCacheError(ctx, errors.Join(errors.New("request failed"), tc.err))
		if response.Code != tc.status {
			t.Errorf("%v: status=%d, want %d", tc.err, response.Code, tc.status)
		}
	}
}
