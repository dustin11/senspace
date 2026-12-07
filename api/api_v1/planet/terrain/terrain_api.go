package terrain_api

import (
	"fmt"
	"net/http"
	"strconv"

	"senspace/pkg/app"
	"senspace/pkg/app/contextx"
	"senspace/pkg/bizerr"
	"senspace/pkg/e"
	"senspace/pkg/util"
	terrain_service "senspace/service/planet/terrain"

	"github.com/gin-gonic/gin"
)

// GetPublished 公开读取 planet 地形。
func GetPublished(c *gin.Context) {
	planetId, err := strconv.Atoi(c.Param("planetId"))
	e.PanicIfParameterError(err != nil || planetId <= 0, "planetId无效")
	document, err := terrain_service.GetPublished(planetId)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	// 修订和结构版本共同标识发布态；命中时无需传输完整地形 JSON。
	etag := fmt.Sprintf(`"terrain-%d-%d-%d-%s"`, planetId, document.SchemaVersion, document.Revision, document.ContentHash)
	c.Header("ETag", etag)
	c.Header("Cache-Control", "private, no-cache")
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return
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
