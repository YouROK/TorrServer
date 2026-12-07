package api

import (
	"net/http"

	"server/bonjour"
	"server/dlna"
	"server/rutor"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"

	sets "server/settings"
	"server/torr"
)

// Action: get, set, def
type setsReqJS struct {
	requestI
	Sets *settingsUpdate `json:"sets,omitempty"`
}

type settingsUpdate struct {
	sets.BTSets
	// Legacy clients omit these settings. Pointers distinguish that from an explicit reset.
	ManualCacheSize *int64
	ManualCachePath *string
}

// settings godoc
//
//	@Summary		Get / Set server settings
//	@Description	Allow to get or set server settings.
//
//	@Tags			API
//
//	@Param			request	body	setsReqJS	true	"Settings request. Available params for action: get, set, def"
//
//	@Accept			json
//	@Produce		json
//	@Security		BasicAuth
//	@Success		200	{object}	sets.BTSets	"Settings JSON or nothing. Depends on what action has been asked."
//	@Router			/settings [post]
func settings(c *gin.Context) {
	var req setsReqJS
	err := c.ShouldBindJSON(&req)
	if err != nil {
		c.AbortWithError(http.StatusBadRequest, err)
		return
	}

	if req.Action == "get" {
		c.JSON(200, sets.BTsets)
		return
	} else if req.Action == "set" {
		if req.Sets == nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "sets is empty"})
			return
		}
		updated := &req.Sets.BTSets
		if current := sets.BTsets; current != nil {
			updated.ManualCacheSize = current.ManualCacheSize
			updated.ManualCachePath = current.ManualCachePath
		}
		if req.Sets.ManualCacheSize != nil {
			updated.ManualCacheSize = *req.Sets.ManualCacheSize
		}
		if req.Sets.ManualCachePath != nil {
			updated.ManualCachePath = *req.Sets.ManualCachePath
		}
		torr.SetSettings(updated)
		restartServices()
		c.Status(200)
		return
	} else if req.Action == "def" {
		torr.SetDefSettings()
		restartServices()
		c.Status(200)
		return
	}
	c.AbortWithError(http.StatusBadRequest, errors.New("action is empty"))
}

// restartServices applies the settings now in effect to DLNA, Bonjour and the
// rutor search.
func restartServices() {
	dlna.Stop()
	if sets.BTsets.EnableDLNA {
		dlna.Start()
	}
	bonjour.Stop()
	if sets.BTsets.EnableBonjour {
		bonjour.Start()
	}
	rutor.Stop()
	rutor.Start()
}
