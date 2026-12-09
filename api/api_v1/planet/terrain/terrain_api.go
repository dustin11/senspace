package terrain_api

import (
	"net/http"
	"strconv"

	"senspace/pkg/app"
	"senspace/pkg/app/contextx"
	"senspace/pkg/bizerr"
	"senspace/pkg/e"
	"senspace/pkg/util"
	"senspace/service/planet/snapshot"
	terrain_service "senspace/service/planet/terrain"

	"github.com/gin-gonic/gin"
)

const terrainCacheControl = "private, no-cache"

var (
	loadPublishedTerrainMeta = terrain_service.GetPublishedMeta
	loadPublishedTerrain     = terrain_service.GetPublished
)

// GetPublished 公开读取 planet 地形。
func GetPublished(c *gin.Context) {
	planetId, err := strconv.Atoi(c.Param("planetId"))
	e.PanicIfParameterError(err != nil || planetId <= 0, "planetId无效")

	meta, err := loadPublishedTerrainMeta(planetId)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	if !meta.Found || meta.SchemaVersion == terrain_service.CurrentSchemaVersion() {
		etag := terrain_service.BuildPublishedETag(planetId, meta.SchemaVersion, meta.Revision, meta.ContentHash)
		c.Header("ETag", etag)
		c.Header("Cache-Control", terrainCacheControl)
		if c.GetHeader("If-None-Match") == etag {
			c.Status(http.StatusNotModified)
			return
		}
		if meta.Found && snapshot.CanAccelRedirect(c) && terrain_service.HasPublishedSnapshot(planetId, meta) {
			internalURL := "/_internal/planet-terrain/" + terrain_service.SnapshotRelURLPath(
				planetId,
				meta.SchemaVersion,
				meta.Revision,
				meta.ContentHash,
			)
			snapshot.SendAccelRedirect(c, internalURL, etag, terrainCacheControl)
			return
		}
	}

	// 未经 Nginx、客户端不支持 gzip、旧版本待惰性迁移或磁盘快照缺失时，回退 MySQL 并在需要时自愈快照。
	document, err := loadPublishedTerrain(planetId)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	etag := terrain_service.BuildPublishedETag(planetId, document.SchemaVersion, document.Revision, document.ContentHash)
	c.Header("ETag", etag)
	c.Header("Cache-Control", terrainCacheControl)
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return
	}
	if document.Revision > 0 {
		currentMeta := &terrain_service.PublishedMeta{
			SchemaVersion: document.SchemaVersion,
			Revision:      document.Revision,
			ContentHash:   document.ContentHash,
			Found:         true,
		}
		if !terrain_service.HasPublishedSnapshot(planetId, currentMeta) {
			_ = terrain_service.WritePublishedSnapshot(planetId, document)
		}
	}
	app.Response(c, e.SuccessData(document))
}

// SavePublished 由星球主人发布 planet 地形。
func SavePublished(c *contextx.AppContext) {
	planetId, err := strconv.Atoi(c.Gin.Param("planetId"))
	e.PanicIfParameterError(err != nil || planetId <= 0, "planetId无效")
	if err := util.LimitRequestBodyBytes(c.Gin.Writer, c.Gin.Request, terrain_service.MaxSaveRequestBodyBytes); err != nil {
		if util.IsRequestBodyTooLargeError(err) {
			panic(e.NewError(http.StatusRequestEntityTooLarge, 200413, "地形发布请求体超过上限"))
		}
		e.PanicServerErr(err)
	}
	var request terrain_service.SaveRequest
	if err := c.Gin.ShouldBindJSON(&request); err != nil {
		if util.IsRequestBodyTooLargeError(err) {
			panic(e.NewError(http.StatusRequestEntityTooLarge, 200413, "地形发布请求体超过上限"))
		}
		e.PanicParameterError(err)
	}
	document, err := terrain_service.SavePublished(planetId, request, c.User)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	app.Response(c.Gin, e.SuccessData(document))
}
