package road_api

import (
	"net/http"
	"strconv"

	"senspace/pkg/app"
	"senspace/pkg/app/contextx"
	"senspace/pkg/bizerr"
	"senspace/pkg/e"
	"senspace/pkg/util"
	road_service "senspace/service/planet/road"
	"senspace/service/planet/snapshot"

	"github.com/gin-gonic/gin"
)

const roadCacheControl = "private, no-cache"

var (
	loadPublishedRoadMeta = road_service.GetPublishedMeta
	loadPublishedRoad     = road_service.GetPublished
)

// GetPublished 公开读取 planet 道路网络。
func GetPublished(c *gin.Context) {
	planetId, err := strconv.Atoi(c.Param("planetId"))
	e.PanicIfParameterError(err != nil || planetId <= 0, "planetId无效")

	meta, err := loadPublishedRoadMeta(planetId)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	etag := road_service.BuildPublishedETag(planetId, meta.SchemaVersion, meta.Revision, meta.ContentHash)
	c.Header("ETag", etag)
	c.Header("Cache-Control", roadCacheControl)
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return
	}
	if meta.Found && snapshot.CanAccelRedirect(c) && road_service.HasPublishedSnapshot(planetId, meta) {
		internalURL := "/_internal/planet-terrain/" + road_service.SnapshotRelURLPath(
			planetId,
			meta.SchemaVersion,
			meta.Revision,
			meta.ContentHash,
		)
		snapshot.SendAccelRedirect(c, internalURL, etag, roadCacheControl)
		return
	}

	document, err := loadPublishedRoad(planetId)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	if document.Revision > 0 {
		currentMeta := &road_service.PublishedMeta{
			SchemaVersion: document.SchemaVersion,
			Revision:      document.Revision,
			ContentHash:   document.ContentHash,
			Found:         true,
		}
		if !road_service.HasPublishedSnapshot(planetId, currentMeta) {
			_ = road_service.WritePublishedSnapshot(planetId, document)
		}
	}
	app.Response(c, e.SuccessData(document))
}

// SavePublished 由星球主人发布 planet 道路网络。
func SavePublished(c *contextx.AppContext) {
	planetId, err := strconv.Atoi(c.Gin.Param("planetId"))
	e.PanicIfParameterError(err != nil || planetId <= 0, "planetId无效")
	if err := util.LimitRequestBodyBytes(c.Gin.Writer, c.Gin.Request, road_service.MaxSaveRequestBodyBytes); err != nil {
		if util.IsRequestBodyTooLargeError(err) {
			panic(e.NewError(http.StatusRequestEntityTooLarge, 200413, "道路发布请求体超过上限"))
		}
		e.PanicServerErr(err)
	}
	var request road_service.SaveRequest
	if err := c.Gin.ShouldBindJSON(&request); err != nil {
		if util.IsRequestBodyTooLargeError(err) {
			panic(e.NewError(http.StatusRequestEntityTooLarge, 200413, "道路发布请求体超过上限"))
		}
		e.PanicParameterError(err)
	}
	document, err := road_service.SavePublished(planetId, request, c.User)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	app.Response(c.Gin, e.SuccessData(document))
}
