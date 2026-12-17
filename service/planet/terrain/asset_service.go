package terrain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"senspace/domain"
	"senspace/domain/ds"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/app/security"
	"senspace/pkg/bizerr"
	"senspace/service/planet/snapshot"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	defaultAssetPageSize = 24
	maxAssetPageSize     = 100

	AssetOptimizeStatusPending    = "pending"
	AssetOptimizeStatusProcessing = "processing"
	AssetOptimizeStatusReady      = "ready"
	AssetOptimizeStatusSkipped    = "skipped"
	AssetOptimizeStatusFailed     = "failed"
)

// AssetListQuery 描述动态资产目录检索参数。
type AssetListQuery struct {
	Kind             string
	Scope            string
	OwnerContinentId string
	Category         string
	Keyword          string
	Ids              []string
	CallerUserID     uint64
	Page             int
	PageSize         int
}

// AssetResponse 为对外返回的动态地形资产元数据（不含内部磁盘路径）。
type AssetResponse struct {
	Id               string                    `json:"id"`
	Scope            string                    `json:"scope"`
	OwnerContinentId string                    `json:"ownerContinentId,omitempty"`
	Visibility       string                    `json:"visibility"`
	Origin           string                    `json:"origin"`
	PackId           string                    `json:"packId,omitempty"`
	Kind             string                    `json:"kind"`
	Name             string                    `json:"name"`
	Category         string                    `json:"category,omitempty"`
	AuthorId         uint64                    `json:"authorId"`
	Status           string                    `json:"status"`
	OptimizeStatus   string                    `json:"optimizeStatus"`
	OptimizeError    string                    `json:"optimizeError,omitempty"`
	Format           string                    `json:"format"`
	MimeType         string                    `json:"mimeType"`
	ContentHash      string                    `json:"contentHash"`
	FileUrl          string                    `json:"fileUrl"`
	Lod1Url          string                    `json:"lod1Url,omitempty"`
	Lod2Url          string                    `json:"lod2Url,omitempty"`
	Ktx2Url          string                    `json:"ktx2Url,omitempty"`
	NormalUrl        string                    `json:"normalUrl,omitempty"`
	NormalFormat     string                    `json:"normalFormat,omitempty"`
	DataUrl          string                    `json:"dataUrl,omitempty"`
	FileBytes        int                       `json:"fileBytes"`
	Revision         int64                     `json:"revision"`
	TriangleCount    int                       `json:"triangleCount,omitempty"`
	Lod1Triangles    int                       `json:"lod1Triangles,omitempty"`
	Lod2Triangles    int                       `json:"lod2Triangles,omitempty"`
	VertexCount      int                       `json:"vertexCount,omitempty"`
	TextureWidth     int                       `json:"textureWidth,omitempty"`
	TextureHeight    int                       `json:"textureHeight,omitempty"`
	Bounds           *[6]float64               `json:"bounds,omitempty"`
	Collision        *AssetCollisionDescriptor `json:"collision,omitempty"`
	Repeat           bool                      `json:"repeat"`
	Roughness        float64                   `json:"roughness"`
	RoughnessStorage string                    `json:"roughnessStorage,omitempty"`
	BaseColorHex     string                    `json:"baseColorHex"`
	UpdatedAt        string                    `json:"updatedAt"`
}

// AssetListResponse 为动态地形资产分页列表响应。
type AssetListResponse struct {
	Version  int             `json:"version"`
	Assets   []AssetResponse `json:"assets"`
	Total    int64           `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"pageSize"`
}

// SaveAssetRequest 描述已登录创作者上传或更新动态模型／贴图资产的请求参数。
// 支持公用池（shared，默认）与大陆私有空间（continent + ownerContinentId）。
type SaveAssetRequest struct {
	// Id 可传纯 slug（如 desert-tent）、公用 ID（dyn-model:desert-tent）或大陆私有 ID（continent:desert-demo:model:oasis-arch）。
	Id               string
	Scope            string
	OwnerContinentId string
	Visibility       string
	PackId           string
	Kind             string
	Name             string
	Category         string
	Repeat           *bool
	Roughness        *float64
	RoughnessStorage string
	BaseColorHex     string
	SupportSurface   bool
	MetaJson         string
	RawBytes         []byte
	NormalRawBytes   []byte
}

// AssetFileAccess 描述校验通过后的资产文件分发凭据（内部路径绝不外泄）。
type AssetFileAccess struct {
	AssetId      string
	ContentHash  string
	MimeType     string
	ETag         string
	CacheControl string
	RelURLPath   string
	FullPath     string
}

// NormalizeDynamicAssetID 将输入 ID 规范化为带标准前缀的 dyn-model:<slug> / dyn-tex:<slug>，并返回纯 slug。
func NormalizeDynamicAssetID(rawID, kind string) (fullID, slug string, err error) {
	trimmed := strings.TrimSpace(rawID)
	switch kind {
	case AssetKindModel:
		slug = strings.TrimPrefix(trimmed, DynamicModelPresetPrefix)
		if !terrainAssetSlugPattern.MatchString(slug) {
			return "", "", bizerr.Parameter("模型资产编号无效（须以小写字母开头，仅支持小写字母、数字和 -，最多 48 位）")
		}
		return DynamicModelPresetPrefix + slug, slug, nil
	case AssetKindTexture:
		slug = strings.TrimPrefix(trimmed, DynamicTextureMaterialPrefix)
		if !terrainAssetSlugPattern.MatchString(slug) {
			return "", "", bizerr.Parameter("贴图资产编号无效（须以小写字母开头，仅支持小写字母、数字和 -，最多 48 位）")
		}
		return DynamicTextureMaterialPrefix + slug, slug, nil
	default:
		return "", "", bizerr.Parameter("资产类型无效（仅支持 model 或 texture）")
	}
}

// NormalizeScopedAssetID 解析并规范化公用资产（dyn-*）或大陆私有资产（continent:<id>:(model|tex):<slug>）。
func NormalizeScopedAssetID(rawID, kind, rawScope, rawContinentID string) (fullID, slug, scope, continentID string, err error) {
	trimmed := strings.TrimSpace(rawID)
	scope = strings.ToLower(strings.TrimSpace(rawScope))
	continentID = NormalizeContinentID(rawContinentID)

	if parsedCID, parsedType, parsedSlug, ok := ParseContinentAssetID(trimmed); ok {
		if (kind == AssetKindModel && parsedType != "model" && parsedType != "pack") ||
			(kind == AssetKindTexture && parsedType != "tex") ||
			(kind == AssetKindData && parsedType != "data") {
			return "", "", "", "", bizerr.Parameter("资产编号前缀与资产类型不匹配")
		}
		if continentID != "" && continentID != parsedCID {
			return "", "", "", "", bizerr.Parameter("资产编号中的大陆标识与 ownerContinentId 不一致")
		}
		return BuildContinentAssetID(parsedCID, parsedType, parsedSlug), parsedSlug, AssetScopeContinent, parsedCID, nil
	}

	if scope == AssetScopeContinent || continentID != "" {
		if !IsValidContinentID(continentID) {
			return "", "", "", "", bizerr.Parameter("大陆标识无效（须以小写字母开头，仅支持小写字母、数字和 -，最多 48 位）")
		}
		switch kind {
		case AssetKindModel:
			slug = strings.TrimPrefix(trimmed, DynamicModelPresetPrefix)
			if !terrainAssetSlugPattern.MatchString(slug) {
				return "", "", "", "", bizerr.Parameter("模型资产编号无效（须以小写字母开头，仅支持小写字母、数字和 -，最多 48 位）")
			}
			return BuildContinentAssetID(continentID, "model", slug), slug, AssetScopeContinent, continentID, nil
		case AssetKindTexture:
			slug = strings.TrimPrefix(trimmed, DynamicTextureMaterialPrefix)
			if !terrainAssetSlugPattern.MatchString(slug) {
				return "", "", "", "", bizerr.Parameter("贴图资产编号无效（须以小写字母开头，仅支持小写字母、数字和 -，最多 48 位）")
			}
			return BuildContinentAssetID(continentID, "tex", slug), slug, AssetScopeContinent, continentID, nil
		case AssetKindData:
			slug = strings.TrimSpace(trimmed)
			if !terrainAssetSlugPattern.MatchString(slug) {
				return "", "", "", "", bizerr.Parameter("数据资产编号无效（须以小写字母开头，仅支持小写字母、数字和 -，最多 48 位）")
			}
			return BuildContinentAssetID(continentID, "data", slug), slug, AssetScopeContinent, continentID, nil
		default:
			return "", "", "", "", bizerr.Parameter("资产类型无效（仅支持 model、texture 或 data）")
		}
	}

	if kind == AssetKindData {
		return "", "", "", "", bizerr.Parameter("data 类型辅助数据仅允许归属指定大陆私有空间（需传 scope=continent 与 ownerContinentId）")
	}

	fullID, slug, err = NormalizeDynamicAssetID(trimmed, kind)
	if err != nil {
		return "", "", "", "", err
	}
	return fullID, slug, AssetScopeShared, "", nil
}

func assetStorageDir(kind, slug string) string {
	return filepath.Join(ds.TerrainAssetsRoot(), kind, slug)
}

func continentStorageRootDir(continentID string) string {
	return filepath.Join(ds.TerrainAssetsRoot(), "continents", NormalizeContinentID(continentID))
}

func continentAssetSubDir(kind string) string {
	switch kind {
	case AssetKindModel:
		return "models"
	case AssetKindTexture:
		return "materials"
	default:
		return "data"
	}
}

func assetSlugFromRow(row terrain_domain.Asset) string {
	if _, _, slug, ok := ParseContinentAssetID(row.Id); ok {
		return slug
	}
	if strings.HasPrefix(row.Id, DynamicModelPresetPrefix) {
		return strings.TrimPrefix(row.Id, DynamicModelPresetPrefix)
	}
	if strings.HasPrefix(row.Id, DynamicTextureMaterialPrefix) {
		return strings.TrimPrefix(row.Id, DynamicTextureMaterialPrefix)
	}
	return row.Id
}

func assetStoragePathsForRow(row terrain_domain.Asset) (absDir, relDir string) {
	if row.Scope == AssetScopeContinent && row.OwnerContinentId != "" {
		cid := NormalizeContinentID(row.OwnerContinentId)
		sub := continentAssetSubDir(row.Kind)
		relDir = fmt.Sprintf("continents/%s/%s", cid, sub)
		absDir = filepath.Join(ds.TerrainAssetsRoot(), "continents", cid, sub)
		return absDir, relDir
	}
	slug := assetSlugFromRow(row)
	relDir = fmt.Sprintf("%s/%s", row.Kind, slug)
	absDir = assetStorageDir(row.Kind, slug)
	return absDir, relDir
}

func assetFileName(slug string, revision int64, contentHash, ext string) string {
	shortHash := contentHash
	if len(shortHash) > 16 {
		shortHash = shortHash[:16]
	}
	return fmt.Sprintf("%s-r%d-%s.%s", slug, revision, shortHash, ext)
}

// BuildAssetETag 构造动态资产 HTTP 强缓存 ETag。
func BuildAssetETag(id string, revision int64, contentHash string) string {
	return fmt.Sprintf(`"terrain-asset-%s-r%d-%s"`, id, revision, contentHash)
}

// BuildAssetFileURL 返回前端按资产 ID 与可选变体（lod=1|2 / format=ktx2）拉取二进制文件的公开地址。
func BuildAssetFileURL(id, contentHash string) string {
	return BuildAssetVariantURL(id, contentHash, "", "")
}

// BuildAssetVariantURL 构造带变体参数的动态资产下载地址。
func BuildAssetVariantURL(id, contentHash, lod, format string) string {
	params := make([]string, 0, 3)
	if lod != "" {
		params = append(params, "lod="+lod)
	}
	if format != "" {
		params = append(params, "format="+format)
	}
	if contentHash != "" {
		params = append(params, "v="+contentHash)
	}
	if len(params) == 0 {
		return fmt.Sprintf("/api/v1/terrain-assets/%s/file", id)
	}
	return fmt.Sprintf("/api/v1/terrain-assets/%s/file?%s", id, strings.Join(params, "&"))
}

func mapAssetResponse(row terrain_domain.Asset) AssetResponse {
	updatedAt := row.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = row.CreatedAt.UTC()
	}
	optimizeStatus := row.OptimizeStatus
	if optimizeStatus == "" {
		optimizeStatus = AssetOptimizeStatusPending
	}
	scope := row.Scope
	if scope == "" {
		scope = AssetScopeShared
	}
	visibility := row.Visibility
	if visibility == "" {
		visibility = AssetVisibilityPublic
	}
	origin := row.Origin
	if origin == "" {
		origin = AssetOriginUser
	}
	res := AssetResponse{
		Id:               row.Id,
		Scope:            scope,
		OwnerContinentId: row.OwnerContinentId,
		Visibility:       visibility,
		Origin:           origin,
		PackId:           row.PackId,
		Kind:             row.Kind,
		Name:             row.Name,
		Category:         row.Category,
		AuthorId:         row.AuthorId,
		Status:           row.Status,
		OptimizeStatus:   optimizeStatus,
		OptimizeError:    row.OptimizeError,
		Format:           row.Format,
		MimeType:         row.MimeType,
		ContentHash:      row.ContentHash,
		FileUrl:          BuildAssetFileURL(row.Id, row.ContentHash),
		FileBytes:        row.FileBytes,
		Revision:         row.Revision,
		TriangleCount:    row.TriangleCount,
		Lod1Triangles:    row.Lod1Triangles,
		Lod2Triangles:    row.Lod2Triangles,
		VertexCount:      row.VertexCount,
		TextureWidth:     row.TextureWidth,
		TextureHeight:    row.TextureHeight,
		Repeat:           row.Repeat,
		Roughness:        row.Roughness,
		BaseColorHex:     row.BaseColorHex,
		UpdatedAt:        updatedAt.Format(time.RFC3339Nano),
	}
	if row.Lod1FilePath != "" {
		res.Lod1Url = BuildAssetVariantURL(row.Id, row.ContentHash, "1", "")
	}
	if row.Lod2FilePath != "" {
		res.Lod2Url = BuildAssetVariantURL(row.Id, row.ContentHash, "2", "")
	}
	if row.Ktx2FilePath != "" {
		res.Ktx2Url = BuildAssetVariantURL(row.Id, row.ContentHash, "", "ktx2")
	}
	if row.NormalFilePath != "" {
		res.NormalUrl = BuildAssetVariantURL(row.Id, row.ContentHash, "", "normal")
		res.NormalFormat = strings.TrimPrefix(strings.ToLower(filepath.Ext(row.NormalFilePath)), ".")
	}
	if row.DataFilePath != "" {
		res.DataUrl = BuildAssetVariantURL(row.Id, row.ContentHash, "", "data")
	}
	if strings.TrimSpace(row.MetaJson) != "" {
		var metaObj struct {
			RoughnessStorage string `json:"roughnessStorage"`
		}
		if json.Unmarshal([]byte(row.MetaJson), &metaObj) == nil && metaObj.RoughnessStorage != "" {
			res.RoughnessStorage = metaObj.RoughnessStorage
		}
	}
	if row.BoundsJson != "" {
		var bounds [6]float64
		if json.Unmarshal([]byte(row.BoundsJson), &bounds) == nil {
			res.Bounds = &bounds
		}
	}
	if row.CollisionJson != "" {
		var collision AssetCollisionDescriptor
		if json.Unmarshal([]byte(row.CollisionJson), &collision) == nil && collision.Kind != "" {
			res.Collision = &collision
		}
	}
	return res
}

// ListAssets 公开分页检索已就绪动态地形资产目录（无需登录，便于访客渲染含动态资产的星球）。
func ListAssets(query AssetListQuery) (*AssetListResponse, error) {
	if domain.Db == nil {
		return nil, fmt.Errorf("terrain asset db not initialized")
	}
	page := query.Page
	if page < 1 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = defaultAssetPageSize
	}
	if pageSize > maxAssetPageSize {
		pageSize = maxAssetPageSize
	}

	db := domain.Db.Model(&terrain_domain.Asset{}).Where("status = ?", AssetStatusReady)
	if kind := strings.TrimSpace(query.Kind); kind != "" {
		if kind != AssetKindModel && kind != AssetKindTexture && kind != AssetKindData {
			return nil, bizerr.Parameter("资产类型筛选无效")
		}
		db = db.Where("kind = ?", kind)
	}
	if scope := strings.ToLower(strings.TrimSpace(query.Scope)); scope != "" {
		if scope != AssetScopeShared && scope != AssetScopeContinent {
			return nil, bizerr.Parameter("资产作用域筛选无效")
		}
		db = db.Where("scope = ?", scope)
	}
	ownerCID := NormalizeContinentID(query.OwnerContinentId)
	if ownerCID != "" {
		if !IsValidContinentID(ownerCID) {
			return nil, bizerr.Parameter("大陆标识筛选无效")
		}
		db = db.Where("owner_continent_id = ?", ownerCID)
	}
	if cat := strings.TrimSpace(query.Category); cat != "" {
		db = db.Where("category = ?", cat)
	}
	if kw := strings.TrimSpace(query.Keyword); kw != "" {
		like := "%" + kw + "%"
		db = db.Where("name LIKE ? OR id LIKE ?", like, like)
	}
	if len(query.Ids) > 0 {
		cleanIds := make([]string, 0, len(query.Ids))
		for _, id := range query.Ids {
			trimmed := NormalizeAnyDynamicAssetID(id)
			if IsAnyDynamicTerrainAssetID(trimmed) {
				cleanIds = append(cleanIds, trimmed)
			}
			if len(cleanIds) >= maxAssetPageSize {
				break
			}
		}
		if len(cleanIds) == 0 {
			return &AssetListResponse{
				Version:  1,
				Assets:   []AssetResponse{},
				Total:    0,
				Page:     page,
				PageSize: pageSize,
			}, nil
		}
		db = db.Where("id IN ?", cleanIds)
	} else if ownerCID == "" {
		// 公开目录检索仅暴露公用可见资产，大陆私有资产绝不污染全局市场。
		if query.CallerUserID != 0 {
			db = db.Where("visibility = ? OR author_id = ?", AssetVisibilityPublic, query.CallerUserID)
		} else {
			db = db.Where("visibility = ?", AssetVisibilityPublic)
		}
	}

	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, err
	}
	var rows []terrain_domain.Asset
	if err := db.Order("updated_at DESC, id ASC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Find(&rows).Error; err != nil {
		return nil, err
	}

	assets := make([]AssetResponse, 0, len(rows))
	for _, row := range rows {
		if !IsAssetReadableByCaller(row, query.CallerUserID) {
			continue
		}
		assets = append(assets, mapAssetResponse(row))
	}
	if len(query.Ids) > 0 || ownerCID != "" {
		total = int64(len(assets))
	}
	return &AssetListResponse{
		Version:  1,
		Assets:   assets,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	}, nil
}

// GetAsset 公开读取单个动态地形资产元数据（兼容无登录访客）。
func GetAsset(id string) (*AssetResponse, error) {
	return GetAssetForCaller(id, 0)
}

// GetAssetForCaller 按调用者权限读取单个动态或大陆私有资产元数据。
func GetAssetForCaller(id string, callerUserID uint64) (*AssetResponse, error) {
	normalized := NormalizeAnyDynamicAssetID(id)
	if !IsAnyDynamicTerrainAssetID(normalized) {
		return nil, bizerr.Parameter("资产编号无效")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("terrain asset db not initialized")
	}
	var row terrain_domain.Asset
	err := domain.Db.Where("id = ? AND status = ?", normalized, AssetStatusReady).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.NotFound("动态地形资产不存在")
	}
	if err != nil {
		return nil, err
	}
	if !IsAssetReadableByCaller(row, callerUserID) {
		return nil, bizerr.Forbidden("该大陆私有资产未公开")
	}
	res := mapAssetResponse(row)
	return &res, nil
}

// ResolveAssetFileAccess 解析并校验公开动态资产文件直出凭据（支持 ?lod=1|2 与 ?format=ktx2 变体回退）。
func ResolveAssetFileAccess(id, requestedVersion string) (*AssetFileAccess, error) {
	return ResolveAssetVariantFileAccess(id, requestedVersion, "", "")
}

// ResolveAssetVariantFileAccess 解析指定 LOD 档位或格式变体的直出凭据（免登录访客入口）。
func ResolveAssetVariantFileAccess(id, requestedVersion, lod, format string) (*AssetFileAccess, error) {
	return ResolveAssetVariantFileAccessForCaller(id, requestedVersion, lod, format, 0)
}

// ResolveAssetVariantFileAccessForCaller 解析指定变体文件的直出凭据，并对大陆私有资产执行引用/归属鉴权。
func ResolveAssetVariantFileAccessForCaller(id, requestedVersion, lod, format string, callerUserID uint64) (*AssetFileAccess, error) {
	normalized := NormalizeAnyDynamicAssetID(id)
	if !IsAnyDynamicTerrainAssetID(normalized) {
		return nil, bizerr.Parameter("资产编号无效")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("terrain asset db not initialized")
	}
	var row terrain_domain.Asset
	err := domain.Db.Where("id = ? AND status = ?", normalized, AssetStatusReady).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.NotFound("动态地形资产不存在")
	}
	if err != nil {
		return nil, err
	}
	if !IsAssetReadableByCaller(row, callerUserID) {
		return nil, bizerr.Forbidden("该大陆私有资产未公开")
	}
	return resolveAssetFileAccessFromRow(row, requestedVersion, lod, format)
}

func resolveAssetFileAccessFromRow(row terrain_domain.Asset, requestedVersion, lod, format string) (*AssetFileAccess, error) {
	selectedPath := row.FilePath
	mimeType := row.MimeType
	variantTag := "base"
	fmtLower := strings.ToLower(strings.TrimSpace(format))

	if row.Kind == AssetKindModel {
		switch strings.TrimSpace(lod) {
		case "1":
			if row.Lod1FilePath != "" {
				selectedPath = row.Lod1FilePath
				variantTag = "lod1"
			}
		case "2":
			if row.Lod2FilePath != "" {
				selectedPath = row.Lod2FilePath
				variantTag = "lod2"
			}
		}
	} else if row.Kind == AssetKindTexture {
		switch fmtLower {
		case "ktx2":
			if row.Ktx2FilePath != "" {
				selectedPath = row.Ktx2FilePath
				mimeType = "image/ktx2"
				variantTag = "ktx2"
			}
		case "normal":
			if row.NormalFilePath != "" {
				selectedPath = row.NormalFilePath
				mimeType = detectContinentFileMimeType(row.NormalFilePath)
				variantTag = "normal"
			}
		}
	}
	if fmtLower == "data" && row.DataFilePath != "" {
		selectedPath = row.DataFilePath
		mimeType = detectContinentFileMimeType(row.DataFilePath)
		variantTag = "data"
	}

	relPath := strings.TrimLeft(filepath.ToSlash(selectedPath), "/")
	if relPath == "" || strings.Contains(relPath, "..") {
		return nil, bizerr.NotFound("动态资产文件缺失")
	}
	fullPath := filepath.Join(ds.TerrainAssetsRoot(), filepath.FromSlash(relPath))
	if !snapshot.Exists(fullPath) {
		// 衍生变体磁盘文件异常时自动回退主文件，保证渲染永不中断。
		if selectedPath != row.FilePath {
			fallbackRel := strings.TrimLeft(filepath.ToSlash(row.FilePath), "/")
			fallbackFull := filepath.Join(ds.TerrainAssetsRoot(), filepath.FromSlash(fallbackRel))
			if fallbackRel != "" && !strings.Contains(fallbackRel, "..") && snapshot.Exists(fallbackFull) {
				relPath = fallbackRel
				fullPath = fallbackFull
				mimeType = row.MimeType
				variantTag = "base"
			} else {
				return nil, bizerr.NotFound("动态资产文件尚未就绪")
			}
		} else {
			return nil, bizerr.NotFound("动态资产文件尚未就绪")
		}
	}
	etag := fmt.Sprintf(`"terrain-asset-%s-%s-r%d-%s"`, row.Id, variantTag, row.Revision, row.ContentHash)
	cacheControl := "public, max-age=60"
	if requestedVersion != "" && requestedVersion == row.ContentHash {
		cacheControl = "public, max-age=31536000, immutable"
	}
	return &AssetFileAccess{
		AssetId:      row.Id,
		ContentHash:  row.ContentHash,
		MimeType:     mimeType,
		ETag:         etag,
		CacheControl: cacheControl,
		RelURLPath:   relPath,
		FullPath:     fullPath,
	}, nil
}

// ReadAssetFileFallback 在非 Nginx 反代环境下直接读取已校验的磁盘二进制资产。
func ReadAssetFileFallback(fullPath string) ([]byte, error) {
	return os.ReadFile(fullPath)
}

// SaveAsset 校验并原子入库动态模型（GLB）或贴图（KTX2/WebP/PNG/JPEG），更新时即时清理旧文件并刷新白名单缓存。
func SaveAsset(req SaveAssetRequest, user *security.JwtUser) (*AssetResponse, error) {
	if user == nil || user.Id == 0 {
		return nil, bizerr.Unauthorized()
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("terrain asset db not initialized")
	}
	kind := strings.TrimSpace(req.Kind)
	fullID, slug, scope, ownerContinentID, err := NormalizeScopedAssetID(req.Id, kind, req.Scope, req.OwnerContinentId)
	if err != nil {
		return nil, err
	}
	if scope == AssetScopeContinent && ownerContinentID == FairytaleContinentID {
		return nil, bizerr.Forbidden("官方童话大陆（fairytale）资产受保护，不可通过普通上传接口覆写")
	}
	visibility := strings.ToLower(strings.TrimSpace(req.Visibility))
	if visibility == "" {
		if scope == AssetScopeContinent {
			visibility = AssetVisibilityPrivate
		} else {
			visibility = AssetVisibilityPublic
		}
	} else if visibility != AssetVisibilityPublic && visibility != AssetVisibilityPrivate {
		return nil, bizerr.Parameter("资产可见性无效（仅支持 public 或 private）")
	}
	packID := strings.TrimSpace(req.PackId)
	if len(packID) > 64 {
		return nil, bizerr.Parameter("packId 长度无效")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 128 {
		return nil, bizerr.Parameter("资产名称长度无效（1~128 字符）")
	}
	category := strings.TrimSpace(req.Category)
	if utf8.RuneCountInString(category) > 64 {
		return nil, bizerr.Parameter("资产分类长度无效")
	}
	roughness := 0.86
	if req.Roughness != nil {
		if math.IsNaN(*req.Roughness) || math.IsInf(*req.Roughness, 0) || *req.Roughness < 0 || *req.Roughness > 1 {
			return nil, bizerr.Parameter("粗糙度必须在 0~1 之间")
		}
		roughness = *req.Roughness
	}
	baseColorHex := strings.TrimSpace(req.BaseColorHex)
	if baseColorHex == "" {
		baseColorHex = "#9ba89d"
	} else if !validTerrainHexColor.MatchString(baseColorHex) {
		return nil, bizerr.Parameter("底色必须为 #RRGGBB 十六进制色值")
	}
	repeat := true
	if req.Repeat != nil {
		repeat = *req.Repeat
	}

	roughnessStorage := strings.ToLower(strings.TrimSpace(req.RoughnessStorage))
	if roughnessStorage != "" && roughnessStorage != "separate" && roughnessStorage != "packed-normal-alpha" {
		return nil, bizerr.Parameter("roughnessStorage 仅支持 separate 或 packed-normal-alpha")
	}
	metaMap := map[string]any{}
	if trimmedMeta := strings.TrimSpace(req.MetaJson); trimmedMeta != "" {
		if len(trimmedMeta) > MaxTerrainAssetMetaBytes {
			return nil, bizerr.Parameter("metaJson 体积超过 64KB 上限")
		}
		if err := json.Unmarshal([]byte(trimmedMeta), &metaMap); err != nil {
			return nil, bizerr.Parameter("metaJson 必须为合法 JSON 对象")
		}
	}
	if roughnessStorage != "" {
		metaMap["roughnessStorage"] = roughnessStorage
	}
	metaJson := ""
	if len(metaMap) > 0 {
		encodedMeta, merr := json.Marshal(metaMap)
		if merr != nil {
			return nil, bizerr.Parameter("metaJson 序列化失败")
		}
		metaJson = string(encodedMeta)
	}

	var (
		format        string
		mimeType      string
		triangleCount int
		vertexCount   int
		texWidth      int
		texHeight     int
		boundsJson    string
		collisionJson string
		normalFormat  string
	)
	switch kind {
	case AssetKindModel:
		insp, verr := ValidateGLBAsset(req.RawBytes, req.SupportSurface)
		if verr != nil {
			return nil, verr
		}
		format = "glb"
		mimeType = "model/gltf-binary"
		triangleCount = insp.TriangleCount
		vertexCount = insp.VertexCount
		if insp.HasBounds {
			b, _ := json.Marshal(insp.Bounds)
			boundsJson = string(b)
		}
		c, _ := json.Marshal(insp.Collision)
		collisionJson = string(c)
	case AssetKindTexture:
		insp, verr := ValidateTextureAsset(req.RawBytes)
		if verr != nil {
			return nil, verr
		}
		format = insp.Format
		mimeType = insp.MimeType
		texWidth = insp.Width
		texHeight = insp.Height
		if len(req.NormalRawBytes) > 0 {
			normalInsp, nerr := ValidateTextureAsset(req.NormalRawBytes)
			if nerr != nil {
				return nil, bizerr.Parameter("法线贴图校验失败: " + nerr.Error())
			}
			normalFormat = normalInsp.Format
		}
	case AssetKindData:
		if len(req.RawBytes) == 0 {
			return nil, bizerr.Parameter("数据资产文件不能为空")
		}
		if len(req.RawBytes) > MaxTerrainDataAssetBytes {
			return nil, bizerr.Parameter("数据资产文件超过 2MB 上限")
		}
		trimmedData := strings.TrimSpace(string(req.RawBytes))
		if (strings.HasPrefix(trimmedData, "{") || strings.HasPrefix(trimmedData, "[")) && json.Valid(req.RawBytes) {
			format = "json"
			mimeType = "application/json; charset=utf-8"
		} else {
			format = "bin"
			mimeType = "application/octet-stream"
		}
	default:
		return nil, bizerr.Parameter("资产类型无效（仅支持 model、texture 或 data）")
	}

	sum := sha256.Sum256(req.RawBytes)
	contentHash := hex.EncodeToString(sum[:])
	now := time.Now()
	initialOptStatus := AssetOptimizeStatusPending
	if kind == AssetKindData {
		initialOptStatus = AssetOptimizeStatusSkipped
	}

	var saved terrain_domain.Asset
	err = domain.Db.Transaction(func(tx *gorm.DB) error {
		var existing terrain_domain.Asset
		findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", fullID).
			First(&existing).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			revision := int64(1)
			fileName := assetFileName(slug, revision, contentHash, format)
			draftRow := terrain_domain.Asset{
				Id:               fullID,
				Scope:            scope,
				OwnerContinentId: ownerContinentID,
				Kind:             kind,
			}
			dir, relDir := assetStoragePathsForRow(draftRow)
			relPath := relDir + "/" + fileName
			if _, werr := snapshot.WriteRawBinaryAtomic(dir, fileName, req.RawBytes); werr != nil {
				return fmt.Errorf("write terrain asset file: %w", werr)
			}
			normalRelPath := ""
			if len(req.NormalRawBytes) > 0 && normalFormat != "" {
				normalName := assetVariantFileName(slug, revision, contentHash, "normal."+normalFormat)
				if _, nwerr := snapshot.WriteRawBinaryAtomic(dir, normalName, req.NormalRawBytes); nwerr != nil {
					return fmt.Errorf("write terrain normal asset file: %w", nwerr)
				}
				normalRelPath = relDir + "/" + normalName
			}
			saved = terrain_domain.Asset{
				Id:               fullID,
				Scope:            scope,
				OwnerContinentId: ownerContinentID,
				Visibility:       visibility,
				Origin:           AssetOriginUser,
				PackId:           packID,
				Kind:             kind,
				Name:             name,
				Category:         category,
				AuthorId:         user.Id,
				Status:           AssetStatusReady,
				OptimizeStatus:   initialOptStatus,
				Format:           format,
				MimeType:         mimeType,
				ContentHash:      contentHash,
				FilePath:         relPath,
				NormalFilePath:   normalRelPath,
				MetaJson:         metaJson,
				FileBytes:        len(req.RawBytes),
				Revision:         revision,
				TriangleCount:    triangleCount,
				VertexCount:      vertexCount,
				TextureWidth:     texWidth,
				TextureHeight:    texHeight,
				BoundsJson:       boundsJson,
				CollisionJson:    collisionJson,
				Repeat:           repeat,
				Roughness:        roughness,
				BaseColorHex:     baseColorHex,
				CreatInfo:        domain.CreatInfo{CreatedBy: user.Id, CreatedAt: now},
				UpdateInfo:       domain.UpdateInfo{UpdatedBy: user.Id, UpdatedAt: now},
			}
			return tx.Create(&saved).Error
		}
		if findErr != nil {
			return findErr
		}
		if existing.Origin == AssetOriginOfficial {
			return bizerr.Forbidden("官方大陆资产受保护，不可通过普通上传接口覆写")
		}
		if existing.AuthorId != user.Id {
			return bizerr.Forbidden("仅资产原作者可更新该动态资产")
		}
		if existing.Kind != kind {
			return bizerr.Parameter("不可修改已有资产的类型")
		}
		revision := existing.Revision + 1
		fileName := assetFileName(slug, revision, contentHash, format)
		dir, relDir := assetStoragePathsForRow(existing)
		relPath := relDir + "/" + fileName
		if _, werr := snapshot.WriteRawBinaryAtomic(dir, fileName, req.RawBytes); werr != nil {
			return fmt.Errorf("write terrain asset file: %w", werr)
		}
		keepFiles := map[string]struct{}{fileName: {}}
		normalRelPath := ""
		if len(req.NormalRawBytes) > 0 && normalFormat != "" {
			normalName := assetVariantFileName(slug, revision, contentHash, "normal."+normalFormat)
			if _, nwerr := snapshot.WriteRawBinaryAtomic(dir, normalName, req.NormalRawBytes); nwerr != nil {
				return fmt.Errorf("write terrain normal asset file: %w", nwerr)
			}
			normalRelPath = relDir + "/" + normalName
			keepFiles[normalName] = struct{}{}
		}
		snapshot.PruneOldFilesKeepSet(dir, slug+"-r", "", keepFiles, snapshot.DefaultPruneGrace, snapshot.DefaultMaxKeep)

		existing.Name = name
		existing.Category = category
		existing.Visibility = visibility
		existing.PackId = packID
		existing.Status = AssetStatusReady
		existing.OptimizeStatus = initialOptStatus
		existing.OptimizeError = ""
		existing.Lod1FilePath = ""
		existing.Lod2FilePath = ""
		existing.Ktx2FilePath = ""
		existing.NormalFilePath = normalRelPath
		existing.MetaJson = metaJson
		existing.Lod1Triangles = 0
		existing.Lod2Triangles = 0
		existing.Format = format
		existing.MimeType = mimeType
		existing.ContentHash = contentHash
		existing.FilePath = relPath
		existing.FileBytes = len(req.RawBytes)
		existing.Revision = revision
		existing.TriangleCount = triangleCount
		existing.VertexCount = vertexCount
		existing.TextureWidth = texWidth
		existing.TextureHeight = texHeight
		existing.BoundsJson = boundsJson
		existing.CollisionJson = collisionJson
		existing.Repeat = repeat
		existing.Roughness = roughness
		existing.BaseColorHex = baseColorHex
		existing.UpdatedBy = user.Id
		existing.UpdatedAt = now
		if err := tx.Save(&existing).Error; err != nil {
			return err
		}
		saved = existing
		return nil
	})
	if err != nil {
		return nil, err
	}

	InvalidateDynamicAssetCache(fullID)
	// 模型与贴图入队后台异步减面（gltfpack LOD0/1/2）与 KTX2 转码任务，不阻塞当前上传响应。
	if kind == AssetKindModel || kind == AssetKindTexture {
		_ = enqueueTerrainAssetOptimizeTask(saved)
	}
	res := mapAssetResponse(saved)
	return &res, nil
}

// PromoteAssetToShared 零拷贝将大陆私有资产晋升为公用公开资产（不搬迁物理文件、原大陆引用 URL 保持有效）。
func PromoteAssetToShared(id string, user *security.JwtUser) (*AssetResponse, error) {
	if user == nil || user.Id == 0 {
		return nil, bizerr.Unauthorized()
	}
	normalized := NormalizeAnyDynamicAssetID(id)
	if !IsAnyDynamicTerrainAssetID(normalized) {
		return nil, bizerr.Parameter("资产编号无效")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("terrain asset db not initialized")
	}
	var updated terrain_domain.Asset
	err := domain.Db.Transaction(func(tx *gorm.DB) error {
		var existing terrain_domain.Asset
		if ferr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", normalized).First(&existing).Error; ferr != nil {
			if errors.Is(ferr, gorm.ErrRecordNotFound) {
				return bizerr.NotFound("动态地形资产不存在")
			}
			return ferr
		}
		if existing.Origin == AssetOriginOfficial || existing.AuthorId != user.Id {
			return bizerr.Forbidden("仅资产原作者可将该私有资产晋升为公用")
		}
		existing.Scope = AssetScopeShared
		existing.Visibility = AssetVisibilityPublic
		existing.UpdatedAt = time.Now()
		existing.UpdatedBy = user.Id
		if err := tx.Save(&existing).Error; err != nil {
			return err
		}
		updated = existing
		return nil
	})
	if err != nil {
		return nil, err
	}
	InvalidateDynamicAssetCache(normalized)
	res := mapAssetResponse(updated)
	return &res, nil
}

// DeleteAsset 由资产作者删除动态资产：若仍被其他星球或模板引用则拒绝硬删，否则即时清理文件与缓存。
func DeleteAsset(id string, user *security.JwtUser) error {
	if user == nil || user.Id == 0 {
		return bizerr.Unauthorized()
	}
	normalized := NormalizeAnyDynamicAssetID(id)
	if !IsAnyDynamicTerrainAssetID(normalized) {
		return bizerr.Parameter("资产编号无效")
	}
	if domain.Db == nil {
		return fmt.Errorf("terrain asset db not initialized")
	}
	var deletedPaths []string
	var removeSharedDir string
	err := domain.Db.Transaction(func(tx *gorm.DB) error {
		var existing terrain_domain.Asset
		findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", normalized).
			First(&existing).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return bizerr.NotFound("动态地形资产不存在")
		}
		if findErr != nil {
			return findErr
		}
		if existing.Origin == AssetOriginOfficial {
			return bizerr.Forbidden("官方大陆资产受保护，不可删除")
		}
		if existing.AuthorId != user.Id {
			return bizerr.Forbidden("仅资产原作者可删除该动态资产")
		}
		var refCount int64
		if err := tx.Model(&terrain_domain.AssetRef{}).Where("asset_id = ?", existing.Id).Count(&refCount).Error; err != nil {
			return err
		}
		if refCount > 0 {
			return bizerr.Conflict("该资产仍被已发布星球或大陆引用，无法直接删除")
		}
		if existing.Scope == AssetScopeContinent {
			for _, rel := range []string{existing.FilePath, existing.Lod1FilePath, existing.Lod2FilePath, existing.Ktx2FilePath, existing.NormalFilePath, existing.DataFilePath} {
				cleaned := strings.TrimLeft(filepath.ToSlash(strings.TrimSpace(rel)), "/")
				if cleaned != "" && !strings.Contains(cleaned, "..") {
					deletedPaths = append(deletedPaths, filepath.Join(ds.TerrainAssetsRoot(), filepath.FromSlash(cleaned)))
				}
			}
		} else {
			slug := assetSlugFromRow(existing)
			if existing.Kind != "" && slug != "" {
				removeSharedDir = assetStorageDir(existing.Kind, slug)
			}
		}
		return tx.Delete(&existing).Error
	})
	if err != nil {
		return err
	}
	for _, full := range deletedPaths {
		_ = os.Remove(full)
	}
	if removeSharedDir != "" {
		_ = os.RemoveAll(removeSharedDir)
	}
	InvalidateDynamicAssetCache(normalized)
	return nil
}
