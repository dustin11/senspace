package terrain_api

import (
	"io"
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

var (
	listTerrainAssets        = terrain_service.ListAssets
	getTerrainAsset          = terrain_service.GetAsset
	resolveTerrainAssetFile  = terrain_service.ResolveAssetVariantFileAccess
	readTerrainAssetFallback = terrain_service.ReadAssetFileFallback
	saveTerrainAsset         = terrain_service.SaveAsset
	deleteTerrainAsset       = terrain_service.DeleteAsset
)

// ListAssets 公开分页检索已就绪动态地形模型／贴图目录（免登录，支持按 ids 批量水合）。
func ListAssets(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "24"))
	var ids []string
	if rawIds := strings.TrimSpace(c.Query("ids")); rawIds != "" {
		for _, part := range strings.Split(rawIds, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				ids = append(ids, trimmed)
			}
		}
	}
	res, err := listTerrainAssets(terrain_service.AssetListQuery{
		Kind:     c.Query("kind"),
		Category: c.Query("category"),
		Keyword:  c.Query("q"),
		Ids:      ids,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	c.Header("Cache-Control", "public, max-age=30")
	app.Response(c, e.SuccessData(res))
}

// GetAsset 公开读取单个动态地形资产元数据（免登录）。
func GetAsset(c *gin.Context) {
	id := c.Param("id")
	res, err := getTerrainAsset(id)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	c.Header("Cache-Control", "public, max-age=30")
	app.Response(c, e.SuccessData(res))
}

// GetAssetFile 公开分发经校验的动态资产文件（支持 ?lod=1|2 与 ?format=ktx2）：经 Nginx 走 X-Accel-Redirect 零拷贝直出。
func GetAssetFile(c *gin.Context) {
	id := c.Param("id")
	requestedVersion := c.Query("v")
	lod := c.Query("lod")
	format := c.Query("format")
	access, err := resolveTerrainAssetFile(id, requestedVersion, lod, format)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	c.Header("ETag", access.ETag)
	c.Header("Cache-Control", access.CacheControl)
	if c.GetHeader("If-None-Match") == access.ETag {
		c.Status(http.StatusNotModified)
		return
	}
	if snapshot.CanAccelRedirectRaw(c) {
		internalURL := "/_internal/terrain-assets/" + access.RelURLPath
		snapshot.SendAccelRedirectBinary(c, internalURL, access.MimeType, access.ETag, access.CacheControl)
		return
	}
	raw, err := readTerrainAssetFallback(access.FullPath)
	if err != nil {
		e.PanicServerErr(err)
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, access.MimeType, raw)
}

// UploadAsset 由已登录创作者上传或更新动态模型（GLB）或贴图（KTX2/WebP/PNG/JPEG）。
func UploadAsset(c *contextx.AppContext) {
	if err := util.LimitRequestBodyBytes(c.Gin.Writer, c.Gin.Request, terrain_service.MaxUploadAssetRequestBodyBytes); err != nil {
		if util.IsRequestBodyTooLargeError(err) {
			panic(e.NewError(http.StatusRequestEntityTooLarge, 200413, "动态地形资产上传体积超过上限"))
		}
		e.PanicServerErr(err)
	}
	fileHeader, err := c.Gin.FormFile("file")
	if err != nil {
		if util.IsRequestBodyTooLargeError(err) {
			panic(e.NewError(http.StatusRequestEntityTooLarge, 200413, "动态地形资产上传体积超过上限"))
		}
		bizerr.PanicHTTP(bizerr.Parameter("缺少待上传的资产文件字段 file"))
	}
	file, err := fileHeader.Open()
	if err != nil {
		bizerr.PanicHTTP(bizerr.Parameter("无法读取上传文件"))
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, terrain_service.MaxTerrainModelAssetBytes+1))
	if err != nil {
		e.PanicServerErr(err)
	}
	if len(raw) > terrain_service.MaxTerrainModelAssetBytes {
		panic(e.NewError(http.StatusRequestEntityTooLarge, 200413, "动态地形资产文件超过 8MB 上限"))
	}

	req := terrain_service.SaveAssetRequest{
		Id:             c.Gin.PostForm("id"),
		Kind:           c.Gin.PostForm("kind"),
		Name:           c.Gin.PostForm("name"),
		Category:       c.Gin.PostForm("category"),
		BaseColorHex:   c.Gin.PostForm("baseColorHex"),
		SupportSurface: parseOptionalBoolForm(c.Gin.PostForm("supportSurface"), false),
		RawBytes:       raw,
	}
	if rawRepeat := strings.TrimSpace(c.Gin.PostForm("repeat")); rawRepeat != "" {
		v := parseOptionalBoolForm(rawRepeat, true)
		req.Repeat = &v
	}
	if rawRough := strings.TrimSpace(c.Gin.PostForm("roughness")); rawRough != "" {
		v, perr := strconv.ParseFloat(rawRough, 64)
		if perr != nil {
			bizerr.PanicHTTP(bizerr.Parameter("roughness 必须为数字"))
		}
		req.Roughness = &v
	}

	res, err := saveTerrainAsset(req, c.User)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	app.Response(c.Gin, e.SuccessData(res))
}

// DeleteAsset 由资产作者删除动态地形资产。
func DeleteAsset(c *contextx.AppContext) {
	id := c.Gin.Param("id")
	if err := deleteTerrainAsset(id, c.User); err != nil {
		bizerr.PanicHTTP(err)
	}
	app.Response(c.Gin, e.SuccessData(gin.H{"deleted": true, "id": id}))
}

func parseOptionalBoolForm(raw string, fallback bool) bool {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return fallback
	}
	return trimmed == "1" || trimmed == "true" || trimmed == "yes" || trimmed == "on"
}
