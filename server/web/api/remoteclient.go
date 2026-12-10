package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"server/log"
	"server/remoteclient"
	sets "server/settings"
	"server/torr"
	"server/web/api/utils"

	"github.com/anacrolix/torrent"
	"github.com/gin-gonic/gin"
)

// remoteClientAddReqJS is the body of POST /remoteclient.
type remoteClientAddReqJS struct {
	// Hash of a torrent known to TorrServer; or use Link.
	Hash string `json:"hash,omitempty"`
	// Link: magnet, http(s) .torrent, torrs:// or a bare info hash.
	Link  string `json:"link,omitempty"`
	Title string `json:"title,omitempty"`
	// Files to download, as file_stats ids of /torrents "get"; empty = all.
	// Needs the torrent metadata (known for TorrServer torrents and .torrent links).
	Files []int `json:"files,omitempty"`
}

type remoteClientStatusJS struct {
	Enabled bool   `json:"enabled"`
	Type    string `json:"type,omitempty"`
	// Version reported by the client when enabled and reachable.
	Version string `json:"version,omitempty"`
	// Error tells why the client could not be reached (when enabled).
	Error string `json:"error,omitempty"`
}

// remoteClientErrorJS is the body of every remote client error response.
type remoteClientErrorJS struct {
	Error string `json:"error" example:"remote client is disabled"`
}

type remoteClientAddJS struct {
	Hash      string `json:"hash"`
	Duplicate bool   `json:"duplicate"`
}

// remoteClientStatusTimeout bounds the version lookup done by GET /remoteclient,
// so an unreachable client doesn't hold up the UI.
const remoteClientStatusTimeout = 5 * time.Second

// remoteClientStatus godoc
//
//	@Summary		Remote torrent client status
//	@Description	Tells whether a remote torrent client (qBittorrent / Transmission) is enabled and which one. When enabled, it connects with the saved settings and returns the client version, or the connection error.
//
//	@Tags			API
//
//	@Produce		json
//	@Security		BasicAuth
//	@Success		200	{object}	remoteClientStatusJS
//	@Router			/remoteclient [get]
func remoteClientStatus(c *gin.Context) {
	st := remoteClientStatusJS{}
	if sets.BTsets == nil || !sets.BTsets.RemoteClient.Enabled {
		c.JSON(http.StatusOK, st)
		return
	}
	cfg := sets.BTsets.RemoteClient
	st.Enabled = true
	st.Type = cfg.Type
	ctx, cancel := context.WithTimeout(c.Request.Context(), remoteClientStatusTimeout)
	defer cancel()
	if version, err := remoteclient.Version(ctx, cfg); err != nil {
		st.Error = err.Error()
	} else {
		st.Version = version
	}
	c.JSON(http.StatusOK, st)
}

// remoteClientAdd godoc
//
//	@Summary		Send a torrent to the remote torrent client
//	@Description	Sends a torrent (by hash of a TorrServer torrent, or by link) to the configured qBittorrent / Transmission. "files" limits the download to the given file ids.
//
//	@Tags			API
//
//	@Param			request	body	remoteClientAddReqJS	true	"Torrent to send: hash or link, optional title and files"
//
//	@Accept			json
//	@Produce		json
//	@Security		BasicAuth
//	@Success		200	{object}	remoteClientAddJS
//	@Failure		400	{object}	remoteClientErrorJS	"Bad request or remote client disabled"
//	@Failure		404	{object}	remoteClientErrorJS	"Torrent not found"
//	@Failure		409	{object}	remoteClientErrorJS	"Files selected but torrent metadata unknown"
//	@Failure		502	{object}	remoteClientErrorJS	"Remote client error"
//	@Router			/remoteclient [post]
func remoteClientAdd(c *gin.Context) {
	var req remoteClientAddReqJS
	if err := c.ShouldBindJSON(&req); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, remoteClientErrorJS{Error: err.Error()})
		return
	}
	if sets.BTsets == nil || !sets.BTsets.RemoteClient.Enabled {
		c.AbortWithStatusJSON(http.StatusBadRequest, remoteClientErrorJS{Error: remoteclient.ErrDisabled.Error()})
		return
	}

	spec, title, status, err := remoteClientSpec(req)
	if err != nil {
		c.AbortWithStatusJSON(status, remoteClientErrorJS{Error: err.Error()})
		return
	}
	t, err := remoteclient.FromSpec(spec, title)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, remoteClientErrorJS{Error: err.Error()})
		return
	}
	if err := t.SelectFiles(req.Files); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, remoteclient.ErrNoMetadata) {
			status = http.StatusConflict
		}
		c.AbortWithStatusJSON(status, remoteClientErrorJS{Error: err.Error()})
		return
	}

	log.TLogln("send torrent to remote client", sets.BTsets.RemoteClient.Type, t.InfoHash, "skip files:", len(t.Unwanted))
	res, err := remoteclient.Send(c.Request.Context(), t)
	if err != nil {
		log.TLogln("error send torrent to remote client:", err)
		c.AbortWithStatusJSON(http.StatusBadGateway, remoteClientErrorJS{Error: err.Error()})
		return
	}
	c.JSON(http.StatusOK, remoteClientAddJS{Hash: t.InfoHash, Duplicate: res.Duplicate})
}

// remoteClientSpec resolves the request to a torrent spec and display name.
func remoteClientSpec(req remoteClientAddReqJS) (*torrent.TorrentSpec, string, int, error) {
	if req.Hash != "" {
		tor := torr.FindTorrent(req.Hash)
		if tor == nil || tor.TorrentSpec == nil {
			return nil, "", http.StatusNotFound, errors.New("torrent not found")
		}
		spec := *tor.TorrentSpec
		if len(spec.InfoBytes) == 0 && tor.Torrent != nil && tor.Torrent.Info() != nil {
			spec.InfoBytes = tor.Torrent.Metainfo().InfoBytes
		}
		title := req.Title
		if title == "" {
			title = tor.Title
		}
		return &spec, title, http.StatusOK, nil
	}

	link := strings.ReplaceAll(strings.TrimSpace(req.Link), "&amp;", "&")
	if link == "" {
		return nil, "", http.StatusBadRequest, errors.New("hash or link is required")
	}
	if strings.HasPrefix(link, "torrs://") {
		spec, th, err := utils.ParseTorrsHash(link)
		if err != nil {
			return nil, "", http.StatusBadRequest, err
		}
		title := req.Title
		if title == "" {
			title = th.Title()
		}
		return spec, title, http.StatusOK, nil
	}
	spec, err := utils.ParseLink(link)
	if err != nil {
		return nil, "", http.StatusBadRequest, err
	}
	return spec, req.Title, http.StatusOK, nil
}
