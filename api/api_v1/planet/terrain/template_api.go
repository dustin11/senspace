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

var (
	listPublishedTemplates      = terrain_service.ListPublishedTemplates
	getTemplatePreview          = terrain_service.GetTemplatePreview
	resolveTemplateAccess       = terrain_service.ResolveTemplatePackageAccess
	readTemplatePackageFallback = terrain_service.ReadTemplatePackageFallback
	incrementTemplateUseCount   = terrain_service.IncrementTemplateUseCount
	saveTerrainTemplate         = terrain_service.SaveTemplate
	deleteTerrainTemplate       = terrain_service.DeleteTemplate
)

// ListTemplates 公开检索已上架地块模板轻量目录（无需登录）。
func ListTemplates(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "24"))
	res, err := listPublishedTemplates(terrain_service.TemplateListQuery{
		Category: c.Query("category"),
		Keyword:  c.Query("q"),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	c.Header("Cache-Control", "public, max-age=30")
	app.Response(c, e.SuccessData(res))
}

// GetTemplatePreview 公开读取单个已上架地块模板预览元数据（无需登录，不返回完整包）。
func GetTemplatePreview(c *gin.Context) {
	id := c.Param("id")
	res, err := getTemplatePreview(id)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	c.Header("Cache-Control", "public, max-age=30")
	app.Response(c, e.SuccessData(res))
}

// GetTemplatePackage 由已登录用户鉴权下载地块模板包：经 Nginx 走 X-Accel-Redirect 零拷贝直出，直连走解压回退。
func GetTemplatePackage(c *contextx.AppContext) {
	id := c.Gin.Param("id")
	requestedVersion := c.Gin.Query("v")
	access, err := resolveTemplateAccess(id, requestedVersion, c.User)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	c.Gin.Header("ETag", access.ETag)
	c.Gin.Header("Cache-Control", access.CacheControl)
	if c.Gin.GetHeader("If-None-Match") == access.ETag {
		c.Gin.Status(http.StatusNotModified)
		return
	}
	if c.User != nil && c.User.Id != access.AuthorId {
		incrementTemplateUseCount(access.TemplateId)
	}
	if snapshot.CanAccelRedirect(c.Gin) {
		internalURL := "/_internal/terrain-templates/" + access.RelURLPath
		snapshot.SendAccelRedirect(c.Gin, internalURL, access.ETag, access.CacheControl)
		return
	}
	rawEnvelope, err := readTemplatePackageFallback(access.FullPath)
	if err != nil {
		e.PanicServerErr(err)
	}
	c.Gin.Data(http.StatusOK, "application/json; charset=utf-8", rawEnvelope)
}

// SaveTemplate 由已登录创作者发布或更新地块模板。
func SaveTemplate(c *contextx.AppContext) {
	if err := util.LimitRequestBodyBytes(c.Gin.Writer, c.Gin.Request, terrain_service.MaxSaveTemplateRequestBodyBytes); err != nil {
		if util.IsRequestBodyTooLargeError(err) {
			panic(e.NewError(http.StatusRequestEntityTooLarge, 200413, "地块模板发布请求体超过上限"))
		}
		e.PanicServerErr(err)
	}
	var request terrain_service.SaveTemplateRequest
	if err := c.Gin.ShouldBindJSON(&request); err != nil {
		if util.IsRequestBodyTooLargeError(err) {
			panic(e.NewError(http.StatusRequestEntityTooLarge, 200413, "地块模板发布请求体超过上限"))
		}
		e.PanicParameterError(err)
	}
	res, err := saveTerrainTemplate(request, c.User)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	app.Response(c.Gin, e.SuccessData(res))
}

// DeleteTemplate 由模板作者删除自己的地块模板。
func DeleteTemplate(c *contextx.AppContext) {
	id := c.Gin.Param("id")
	if err := deleteTerrainTemplate(id, c.User); err != nil {
		bizerr.PanicHTTP(err)
	}
	app.Response(c.Gin, e.SuccessData(gin.H{"deleted": true, "id": id}))
}
