package terrain_api

import (
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"senspace/pkg/app"
	"senspace/pkg/app/contextx"
	"senspace/pkg/app/security"
	"senspace/pkg/bizerr"
	"senspace/pkg/e"
	"senspace/pkg/util"
	"senspace/service/planet/snapshot"
	terrain_service "senspace/service/planet/terrain"

	"github.com/gin-gonic/gin"
)

var (
	listTerrainAssets             = terrain_service.ListAssets
	getTerrainAsset               = terrain_service.GetAsset
	getTerrainAssetForCaller      = terrain_service.GetAssetForCaller
	resolveTerrainAssetFile       = terrain_service.ResolveAssetVariantFileAccess
	resolveTerrainAssetFileCaller = terrain_service.ResolveAssetVariantFileAccessForCaller
	readTerrainAssetFallback      = terrain_service.ReadAssetFileFallback
	saveTerrainAsset              = terrain_service.SaveAsset
	promoteTerrainAsset           = terrain_service.PromoteAssetToShared
	deleteTerrainAsset            = terrain_service.DeleteAsset
	getTerrainAssetCatalog        = terrain_service.GetAITerrainCatalog
	getContinentManifest          = terrain_service.GetContinentManifest
	listOfficialContinents        = terrain_service.ListOfficialContinents
	resolveContinentFile          = terrain_service.ResolveContinentFileAccess
)

func optionalCallerUserID(c *gin.Context) uint64 {
	if c == nil {
		return 0
	}
	raw, exists := c.Get("user")
	if !exists || raw == nil {
		return 0
	}
	if u, ok := raw.(*security.JwtUser); ok && u != nil {
		return u.Id
	}
	return 0
}

// ListAssets 公开分页检索已就绪动态地形模型／贴图目录（免登录，支持按 ids 批量水合与按 scope/ownerContinentId 筛选）。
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
	callerID := optionalCallerUserID(c)
	res, err := listTerrainAssets(terrain_service.AssetListQuery{
		Kind:             c.Query("kind"),
		Scope:            c.Query("scope"),
		OwnerContinentId: c.Query("ownerContinentId"),
		Category:         c.Query("category"),
		Keyword:          c.Query("q"),
		Ids:              ids,
		CallerUserID:     callerID,
		Page:             page,
		PageSize:         pageSize,
	})
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	if callerID != 0 || strings.TrimSpace(c.Query("ownerContinentId")) != "" {
		c.Header("Cache-Control", "private, no-store")
	} else {
		c.Header("Vary", "Cookie")
		c.Header("Cache-Control", "public, max-age=30")
	}
	app.Response(c, e.SuccessData(res))
}

// GetAssetCatalog 返回面向 AI 场景生成工作流的权威复用资产目录、命名规范、预算限制与声明式能力描述。
func GetAssetCatalog(c *gin.Context) {
	continentID := c.Query("continentId")
	callerID := optionalCallerUserID(c)
	res, err := getTerrainAssetCatalog(continentID, callerID)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	if callerID != 0 || (res.ContinentPrivateAssets != nil && res.ContinentPrivateAssets.Origin != terrain_service.AssetOriginOfficial) {
		c.Header("Cache-Control", "private, no-store")
	} else {
		c.Header("Vary", "Cookie")
		c.Header("Cache-Control", "public, max-age=30")
	}
	app.Response(c, e.SuccessData(res))
}

// GetAsset 公开读取单个动态地形资产元数据（支持可选登录查看本人私有草稿）。
func GetAsset(c *gin.Context) {
	id := c.Param("id")
	callerID := optionalCallerUserID(c)
	var (
		res *terrain_service.AssetResponse
		err error
	)
	if callerID == 0 {
		res, err = getTerrainAsset(id)
	} else {
		res, err = getTerrainAssetForCaller(id, callerID)
	}
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	if callerID != 0 || res.Visibility == terrain_service.AssetVisibilityPrivate || (res.Scope == terrain_service.AssetScopeContinent && res.Origin != terrain_service.AssetOriginOfficial) {
		c.Header("Cache-Control", "private, no-store")
	} else {
		c.Header("Vary", "Cookie")
		c.Header("Cache-Control", "public, max-age=30")
	}
	app.Response(c, e.SuccessData(res))
}

// GetAssetFile 公开分发经校验的动态或大陆私有资产文件（支持 ?lod=1|2 与 ?format=ktx2|normal|data）：经 Nginx 走 X-Accel-Redirect 零拷贝直出。
func GetAssetFile(c *gin.Context) {
	id := c.Param("id")
	requestedVersion := c.Query("v")
	lod := c.Query("lod")
	format := c.Query("format")
	callerID := optionalCallerUserID(c)
	var (
		access *terrain_service.AssetFileAccess
		err    error
	)
	if callerID == 0 {
		access, err = resolveTerrainAssetFile(id, requestedVersion, lod, format)
	} else {
		access, err = resolveTerrainAssetFileCaller(id, requestedVersion, lod, format, callerID)
	}
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	serveTerrainAssetAccess(c, access)
}

func serveTerrainAssetAccess(c *gin.Context, access *terrain_service.AssetFileAccess) {
	c.Header("ETag", access.ETag)
	c.Header("Cache-Control", access.CacheControl)
	if c.GetHeader("If-None-Match") == access.ETag {
		c.Status(http.StatusNotModified)
		return
	}
	if snapshot.CanAccelRedirectRaw(c) {
		internalURL := access.InternalPrefix + access.RelURLPath
		snapshot.SendAccelRedirectBinary(c, internalURL, access.MimeType, access.ETag, access.CacheControl)
		return
	}
	if c.Request.Method == http.MethodHead {
		if info, statErr := os.Stat(access.FullPath); statErr == nil && !info.IsDir() {
			c.Header("Content-Length", strconv.FormatInt(info.Size(), 10))
		}
		c.Header("Content-Type", access.MimeType)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Status(http.StatusOK)
		return
	}
	raw, err := readTerrainAssetFallback(access.FullPath)
	if err != nil {
		e.PanicServerErr(err)
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, access.MimeType, raw)
}

// ListOfficialContinents 返回当前服务可用的全部官方大陆摘要列表（前端动态发现，零硬编码大陆清单）。
func ListOfficialContinents(c *gin.Context) {
	items, err := listOfficialContinents()
	if err != nil {
		e.PanicServerErr(err)
	}
	c.Header("Cache-Control", "public, max-age=60")
	app.Response(c, e.SuccessData(items))
}

// GetContinentManifest 返回单个大陆空间的自包含私有资产总清单（官方与用户自建大陆统一协议）。
func GetContinentManifest(c *gin.Context) {
	continentID := c.Param("id")
	manifest, etag, err := getContinentManifest(continentID, optionalCallerUserID(c))
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	c.Header("ETag", etag)
	if manifest.Origin == terrain_service.AssetOriginOfficial {
		c.Header("Cache-Control", "public, max-age=60")
	} else {
		c.Header("Cache-Control", "private, no-store")
	}
	if c.GetHeader("If-None-Match") == etag {
		c.Status(http.StatusNotModified)
		return
	}
	app.Response(c, e.SuccessData(manifest))
}

// GetContinentFile 分发大陆私有空间内的 Kit GLB / LOD / KTX2 / 辅助数据文件（经鉴权后走 Nginx 零拷贝直出）。
func GetContinentFile(c *gin.Context) {
	continentID := c.Param("id")
	relPath := strings.TrimPrefix(c.Param("filepath"), "/")
	requestedVersion := c.Query("v")
	access, err := resolveContinentFile(continentID, relPath, requestedVersion, optionalCallerUserID(c))
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	serveTerrainAssetAccess(c, access)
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

	var normalRaw []byte
	if normalHeader, nerr := c.Gin.FormFile("normalFile"); nerr == nil && normalHeader != nil {
		nf, openErr := normalHeader.Open()
		if openErr != nil {
			bizerr.PanicHTTP(bizerr.Parameter("无法读取法线贴图文件"))
		}
		normalBytes, readErr := io.ReadAll(io.LimitReader(nf, terrain_service.MaxTerrainTextureAssetBytes+1))
		_ = nf.Close()
		if readErr != nil {
			e.PanicServerErr(readErr)
		}
		if len(normalBytes) > terrain_service.MaxTerrainTextureAssetBytes {
			panic(e.NewError(http.StatusRequestEntityTooLarge, 200413, "法线贴图文件超过 4MB 上限"))
		}
		normalRaw = normalBytes
	}

	req := terrain_service.SaveAssetRequest{
		Id:               c.Gin.PostForm("id"),
		Scope:            c.Gin.PostForm("scope"),
		OwnerContinentId: c.Gin.PostForm("ownerContinentId"),
		Visibility:       c.Gin.PostForm("visibility"),
		PackId:           c.Gin.PostForm("packId"),
		Kind:             c.Gin.PostForm("kind"),
		Name:             c.Gin.PostForm("name"),
		Category:         c.Gin.PostForm("category"),
		RoughnessStorage: c.Gin.PostForm("roughnessStorage"),
		BaseColorHex:     c.Gin.PostForm("baseColorHex"),
		MetaJson:         c.Gin.PostForm("metaJson"),
		SupportSurface:   parseOptionalBoolForm(c.Gin.PostForm("supportSurface"), false),
		RawBytes:         raw,
		NormalRawBytes:   normalRaw,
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

// PromoteAsset 由资产原作者零拷贝将大陆私有资产晋升为公用公开资产。
func PromoteAsset(c *contextx.AppContext) {
	id := c.Gin.Param("id")
	res, err := promoteTerrainAsset(id, c.User)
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
