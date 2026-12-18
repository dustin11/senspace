package terrain_api

import (
	"net/http"
	"strconv"
	"strings"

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

// 首次读取没有版本参数的客户端使用 V10。保存时默认按提交版本返回。
func responseSchema(c *gin.Context, fallback int) int {
	raw, present := c.GetQuery("schemaVersion")
	if !present {
		return fallback
	}
	version, err := strconv.Atoi(raw)
	e.PanicIfParameterError(err != nil || !terrain_service.SupportsSchemaVersion(version), "不支持的地形读取版本")
	return version
}

// GetPublished 公开读取 planet 地形。
func GetPublished(c *gin.Context) {
	planetId, err := strconv.Atoi(c.Param("planetId"))
	e.PanicIfParameterError(err != nil || planetId <= 0, "planetId无效")
	version := responseSchema(c, terrain_service.PreviousSchemaVersion)
	// Nginx 对旧版动态响应启用 gzip 后会把原 ETag 改为弱标记。
	ifNoneMatch := strings.TrimPrefix(c.GetHeader("If-None-Match"), "W/")

	meta, err := loadPublishedTerrainMeta(planetId)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	if !meta.Found || meta.SchemaVersion == terrain_service.CurrentSchemaVersion() {
		etag := terrain_service.BuildPublishedETag(planetId, version, meta.Revision, meta.ContentHash)
		c.Header("ETag", etag)
		c.Header("Cache-Control", terrainCacheControl)
		if ifNoneMatch == etag {
			c.Status(http.StatusNotModified)
			return
		}
		if version == meta.SchemaVersion && meta.Found && snapshot.CanAccelRedirect(c) && terrain_service.HasPublishedSnapshot(planetId, meta) {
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
	etag := terrain_service.BuildPublishedETag(planetId, version, document.Revision, document.ContentHash)
	c.Header("ETag", etag)
	c.Header("Cache-Control", terrainCacheControl)
	if ifNoneMatch == etag {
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
	respondTerrain(c, document, version)
}

// 共享快照只保存完整格式。旧客户端的兼容转换只应用于当前响应。
func respondTerrain(c *gin.Context, document *terrain_service.DocumentResponse, version int) {
	result, err := terrain_service.DocumentForSchema(document, version)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	app.Response(c, e.SuccessData(result))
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
	version := responseSchema(c.Gin, request.SchemaVersion)
	document, err := terrain_service.SavePublished(planetId, request, c.User)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	respondTerrain(c.Gin, document, version)
}
