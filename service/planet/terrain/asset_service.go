package terrain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"senspace/domain/planet/assetkey"
	"strconv"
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
	// Id 可传纯 slug（如 desert-tent）、公用 ID（g:dm:desert-tent）或大陆私有 ID（c1001:m:oasis-arch）。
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
	AssetId        string
	ContentHash    string
	MimeType       string
	ETag           string
	CacheControl   string
	InternalPrefix string // 物理根对应的 Nginx internal 前缀
	RelURLPath     string
	FullPath       string
}

// NormalizeDynamicAssetID 将输入 ID 规范化为带标准前缀的 g:dm:<slug> / g:dt:<slug>，并返回纯 slug。
func NormalizeDynamicAssetID(rawID, kind string) (fullID, slug string, err error) {
	trimmed := NormalizeAnyDynamicAssetID(rawID)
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

// NormalizeScopedAssetID 解析并规范化公用动态资产（g:dm、g:dt）或大陆私有资产（cN:m、t、p、d）。
func NormalizeScopedAssetID(rawID, kind, rawScope, rawContinentID string) (fullID, slug, scope, continentID string, err error) {
	trimmed := NormalizeAnyDynamicAssetID(rawID)
	scope = strings.ToLower(strings.TrimSpace(rawScope))
	continentID = strings.TrimSpace(rawContinentID)
	if scope != "" && scope != AssetScopeShared && scope != AssetScopeContinent {
		return "", "", "", "", bizerr.Parameter("资产作用域无效")
	}
	if scope == AssetScopeShared && continentID != "" {
		return "", "", "", "", bizerr.Parameter("公用资产不能指定大陆编号")
	}
	if kind != AssetKindModel && kind != AssetKindTexture && kind != AssetKindData {
		return "", "", "", "", bizerr.Parameter("资产类型无效")
	}

	if parsedCID, parsedType, parsedSlug, ok := ParseContinentAssetID(trimmed); ok {
		if scope == AssetScopeShared {
			return "", "", "", "", bizerr.Parameter("公用资产不能使用大陆编号")
		}
		validDataSubKind := parsedType == "data" || parsedType == "sound" || parsedType == "animation" ||
			parsedType == "preview" || parsedType == "collision" || parsedType == "environment"
		if (kind == AssetKindModel && parsedType != "model" && parsedType != "pack") ||
			(kind == AssetKindTexture && parsedType != "tex") ||
			(kind == AssetKindData && !validDataSubKind) {
			return "", "", "", "", bizerr.Parameter("资产编号前缀与资产类型不匹配")
		}
		if continentID != "" && continentID != parsedCID {
			return "", "", "", "", bizerr.Parameter("资产编号中的大陆标识与 ownerContinentId 不一致")
		}
		return BuildContinentAssetID(parsedCID, parsedType, parsedSlug), parsedSlug, AssetScopeContinent, parsedCID, nil
	}

	if scope == AssetScopeContinent || continentID != "" {
		if strings.Contains(trimmed, ":") {
			return "", "", "", "", bizerr.Parameter("资产编号与大陆作用域不一致")
		}
		if !IsValidContinentID(continentID) {
			return "", "", "", "", bizerr.Parameter("大陆编号须为有效的纯数字编号")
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

// 物理根只由原始归属决定，晋升为共享资产后也不迁移文件。
func resolveAssetStorageRoot(ownerContinentID uint64) (string, string) {
	if ownerContinentID != 0 {
		return ds.TerrainContinentsRoot(), "/_internal/terrain-continents/"
	}
	return ds.TerrainAssetsRoot(), "/_internal/terrain-assets/"
}

func continentStorageRootDir(id uint64) string {
	return filepath.Join(ds.TerrainContinentsRoot(), strconv.FormatUint(id, 10))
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
	row.Id = assetkey.Canonical(row.Id)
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
	if row.OwnerContinentId != 0 {
		sub := continentAssetSubDir(row.Kind)
		return filepath.Join(continentStorageRootDir(row.OwnerContinentId), sub), fmt.Sprintf("%d/%s", row.OwnerContinentId, sub)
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
	return fmt.Sprintf(`"terrain-asset-%s-r%d-%s"`, assetkey.Canonical(id), revision, contentHash)
}

// BuildAssetFileURL 返回前端按资产 ID 与可选变体（lod=1|2 / format=ktx2）拉取二进制文件的公开地址。
func BuildAssetFileURL(id, contentHash string) string {
	return BuildAssetVariantURL(id, contentHash, "", "")
}

// BuildAssetVariantURL 构造带变体参数的动态资产下载地址。
func BuildAssetVariantURL(id, contentHash, lod, format string) string {
	id = assetkey.Canonical(id)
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
		Id:               assetkey.Canonical(row.Id),
		Scope:            scope,
		OwnerContinentId: optionalContinentID(row.OwnerContinentId),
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
	ownerCID := query.OwnerContinentId
	var ownerContinentID uint64
	if ownerCID != "" {
		var perr error
		ownerContinentID, perr = ParseContinentID(ownerCID)
		if perr != nil {
			return nil, bizerr.Parameter("大陆标识筛选无效")
		}
		db = db.Where("owner_continent_id = ?", ownerContinentID)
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
		var rows []terrain_domain.Asset
		if err := db.Where("id IN ?", assetkey.ReadIDs(cleanIds...)).
			Order("updated_at DESC, id ASC").
			Find(&rows).Error; err != nil {
			return nil, err
		}
		// 按大陆去重校验读权限，避免 N+1 查询，并先过滤后分页确保总数和页内条数准确。
		continentReadable := map[uint64]bool{}
		filtered := make([]AssetResponse, 0, len(rows))
		for _, row := range rows {
			if row.Scope == AssetScopeContinent {
				readable, seen := continentReadable[row.OwnerContinentId]
				if !seen {
					_, rerr := readableContinent(row.OwnerContinentId, query.CallerUserID)
					readable = rerr == nil
					continentReadable[row.OwnerContinentId] = readable
				}
				if !readable {
					continue
				}
			} else if !IsAssetReadableByCaller(row, query.CallerUserID) {
				continue
			}
			filtered = append(filtered, mapAssetResponse(row))
		}
		total := int64(len(filtered))
		start := (page - 1) * pageSize
		if start >= len(filtered) {
			filtered = []AssetResponse{}
		} else {
			end := start + pageSize
			if end > len(filtered) {
				end = len(filtered)
			}
			filtered = filtered[start:end]
		}
		return &AssetListResponse{
			Version:  1,
			Assets:   filtered,
			Total:    total,
			Page:     page,
			PageSize: pageSize,
		}, nil
	}

	if ownerContinentID != 0 {
		// 指定大陆筛选时单次校验该大陆读权限，将权限过滤下推至 SQL，杜绝分页后过滤导致空页/总数失真及 N+1。
		if _, rerr := readableContinent(ownerContinentID, query.CallerUserID); rerr != nil {
			if query.CallerUserID != 0 {
				db = db.Where("scope = ? AND (visibility = ? OR author_id = ?)", AssetScopeShared, AssetVisibilityPublic, query.CallerUserID)
			} else {
				db = db.Where("scope = ? AND visibility = ?", AssetScopeShared, AssetVisibilityPublic)
			}
		} else if query.CallerUserID != 0 {
			db = db.Where("scope = ? OR visibility = ? OR author_id = ?", AssetScopeContinent, AssetVisibilityPublic, query.CallerUserID)
		} else {
			db = db.Where("scope = ? OR visibility = ?", AssetScopeContinent, AssetVisibilityPublic)
		}
	} else {
		// 公开目录检索仅暴露公用可见资产，大陆私有资产绝不污染全局市场（作者本人仅查未删除大陆的自有资产）。
		if query.CallerUserID != 0 {
			db = db.Where("(scope = ? AND visibility = ?) OR (author_id = ? AND (scope = ? OR owner_continent_id IN (SELECT id FROM pla_terrain_continent WHERE status <> 'deleted')))",
				AssetScopeShared, AssetVisibilityPublic, query.CallerUserID, AssetScopeShared)
		} else {
			db = db.Where("scope = ? AND visibility = ?", AssetScopeShared, AssetVisibilityPublic)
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
		assets = append(assets, mapAssetResponse(row))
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
	err := domain.Db.Where("id IN ? AND status = ?", assetkey.ReadIDs(normalized), AssetStatusReady).First(&row).Error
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
	err := domain.Db.Where("id IN ? AND status = ?", assetkey.ReadIDs(normalized), AssetStatusReady).First(&row).Error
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
	root, prefix := resolveAssetStorageRoot(row.OwnerContinentId)
	fullPath := filepath.Join(root, filepath.FromSlash(relPath))
	if !snapshot.Exists(fullPath) {
		// 衍生变体磁盘文件异常时自动回退主文件，保证渲染永不中断。
		if selectedPath != row.FilePath {
			fallbackRel := strings.TrimLeft(filepath.ToSlash(row.FilePath), "/")
			fallbackFull := filepath.Join(root, filepath.FromSlash(fallbackRel))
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
	if row.Scope == AssetScopeContinent || row.Visibility == AssetVisibilityPrivate {
		cacheControl = "private, no-store"
	}
	return &AssetFileAccess{
		InternalPrefix: prefix,
		AssetId:        row.Id,
		ContentHash:    row.ContentHash,
		MimeType:       mimeType,
		ETag:           etag,
		CacheControl:   cacheControl,
		RelURLPath:     relPath,
		FullPath:       fullPath,
	}, nil
}

// detectDataAssetFormat 按资产键子类型与文件头魔数校验大陆辅助数据格式（JSON、二进制、MP3 音频、预览图或动物骨骼 GLB）。
func detectDataAssetFormat(raw []byte, fullID string) (string, string, error) {
	_, assetType, _, _ := ParseContinentAssetID(fullID)
	switch assetType {
	case "sound":
		// MP3 支持 ID3v2 头或 MPEG 音频帧同步字（0xFF 0xE0..0xFF）。
		isID3 := len(raw) >= 3 && raw[0] == 'I' && raw[1] == 'D' && raw[2] == '3'
		isMPEG := len(raw) >= 2 && raw[0] == 0xFF && (raw[1]&0xE0) == 0xE0
		if !isID3 && !isMPEG {
			return "", "", bizerr.Parameter("音频资产须为有效 MP3 文件")
		}
		return "mp3", "audio/mpeg", nil
	case "preview":
		insp, err := ValidateTextureAsset(raw)
		if err != nil {
			return "", "", bizerr.Parameter("预览图资产校验失败: " + err.Error())
		}
		return insp.Format, insp.MimeType, nil
	case "animation":
		if _, err := ValidateGLBAsset(raw, false); err != nil {
			return "", "", bizerr.Parameter("骨骼动画资产须为有效 GLB 文件: " + err.Error())
		}
		return "glb", "model/gltf-binary", nil
	case "collision", "environment":
		if !json.Valid(raw) {
			return "", "", bizerr.Parameter("碰撞或环境数据包须为合法 JSON")
		}
		return "json", "application/json; charset=utf-8", nil
	default:
		trimmed := strings.TrimSpace(string(raw))
		if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid(raw) {
			return "json", "application/json; charset=utf-8", nil
		}
		if len(raw) >= 12 && string(raw[:4]) == "glTF" {
			return "glb", "model/gltf-binary", nil
		}
		if insp, err := ValidateTextureAsset(raw); err == nil {
			return insp.Format, insp.MimeType, nil
		}
		if (len(raw) >= 3 && raw[0] == 'I' && raw[1] == 'D' && raw[2] == '3') ||
			(len(raw) >= 2 && raw[0] == 0xFF && (raw[1]&0xE0) == 0xE0) {
			return "mp3", "audio/mpeg", nil
		}
		return "bin", "application/octet-stream", nil
	}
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
	fullID, slug, scope, ownerID, err := NormalizeScopedAssetID(req.Id, kind, req.Scope, req.OwnerContinentId)
	if err != nil {
		return nil, err
	}
	var ownerContinentID uint64
	if scope == AssetScopeContinent {
		ownerContinentID, err = ParseContinentID(ownerID)
		if err != nil {
			return nil, err
		}
		if IsOfficialContinent(ownerID) {
			return nil, bizerr.Forbidden("官方大陆资产受保护")
		}
	}
	explicitVisibility := strings.ToLower(strings.TrimSpace(req.Visibility))
	visibility := explicitVisibility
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
		format, mimeType, err = detectDataAssetFormat(req.RawBytes, fullID)
		if err != nil {
			return nil, err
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

	errAssetRevisionRetry := errors.New("terrain asset revision changed during pre-write")
	var saved terrain_domain.Asset
	target := terrain_domain.Asset{Id: fullID, Kind: kind, OwnerContinentId: ownerContinentID}
	dir, relDir := assetStoragePathsForRow(target)

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		// 1. 事务外先做轻量权限与预期修订预检，拦截越权请求后再将大文件落盘，避免持数据库行锁期间做大文件 I/O。
		if ownerContinentID != 0 {
			var preContinent terrain_domain.Continent
			cerr := domain.Db.Select("id, author_id, origin, status").Where("id = ? AND status <> 'deleted'", ownerContinentID).Take(&preContinent).Error
			if errors.Is(cerr, gorm.ErrRecordNotFound) {
				return nil, bizerr.NotFound("大陆不存在")
			}
			if cerr != nil {
				return nil, cerr
			}
			if preContinent.Origin == AssetOriginOfficial || preContinent.AuthorId != user.Id {
				return nil, bizerr.Forbidden("仅大陆作者可修改")
			}
			if preContinent.Status == "archived" {
				return nil, bizerr.Forbidden("已归档大陆不可新增或修改资产")
			}
		}
		expectedRev := int64(1)
		var preExisting terrain_domain.Asset
		preErr := domain.Db.Select("id, scope, visibility, origin, author_id, kind, revision").Where("id IN ?", assetkey.ReadIDs(fullID)).First(&preExisting).Error
		if preErr == nil {
			if preExisting.Origin == AssetOriginOfficial {
				return nil, bizerr.Forbidden("官方大陆资产受保护，不可通过普通上传接口覆写")
			}
			if preExisting.AuthorId != user.Id {
				return nil, bizerr.Forbidden("仅资产原作者可更新该动态资产")
			}
			if preExisting.Kind != kind {
				return nil, bizerr.Parameter("不可修改已有资产的类型")
			}
			if preExisting.Scope == AssetScopeShared && explicitVisibility == AssetVisibilityPrivate {
				return nil, bizerr.Conflict("已晋升为公用的资产不可设为私有")
			}
			expectedRev = preExisting.Revision + 1
		} else if !errors.Is(preErr, gorm.ErrRecordNotFound) {
			return nil, preErr
		}

		// 2. 事务外原子落盘目标版本文件与可选法线文件。
		var written assetWrites
		fileName := assetFileName(slug, expectedRev, contentHash, format)
		relPath := relDir + "/" + fileName
		if werr := written.write(dir, fileName, req.RawBytes); werr != nil {
			return nil, finishAssetWrite(target, written, fmt.Errorf("write terrain asset file: %w", werr))
		}
		normalRelPath := ""
		if len(req.NormalRawBytes) > 0 && normalFormat != "" {
			normalName := assetVariantFileName(slug, expectedRev, contentHash, "normal."+normalFormat)
			if nwerr := written.write(dir, normalName, req.NormalRawBytes); nwerr != nil {
				return nil, finishAssetWrite(target, written, fmt.Errorf("write terrain normal asset file: %w", nwerr))
			}
			normalRelPath = relDir + "/" + normalName
		}

		// 3. 在严格全局锁序（pla_planet -> pla_terrain_continent -> pla_terrain_asset）内校验配额并提交元数据。
		txErr := domain.Db.Transaction(func(tx *gorm.DB) error {
			if ownerContinentID != 0 {
				if _, err := AssertContinentWriteAccess(tx, ownerContinentID, user.Id); err != nil {
					return err
				}
			}
			if ownerContinentID != 0 && kind == AssetKindModel {
				// 模型与 Kit 共用 models 目录，同名时无法区分版本文件。
				var count int64
				if err := tx.Model(&terrain_domain.Asset{}).Where("id IN ? AND id NOT IN ?", assetkey.ReadIDs(BuildContinentAssetID(ownerID, "model", slug), BuildContinentAssetID(ownerID, "pack", slug)), assetkey.ReadIDs(fullID)).Count(&count).Error; err != nil {
					return err
				}
				if count > 0 {
					return bizerr.Conflict("同一大陆的模型和模型包不能使用相同名称")
				}
			}
			var existing terrain_domain.Asset
			findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id IN ?", assetkey.ReadIDs(fullID)).
				First(&existing).Error
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				if expectedRev != 1 {
					return errAssetRevisionRetry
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
					Revision:         expectedRev,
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
				if err := changeContinentUsage(tx, existing, saved); err != nil {
					return err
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
			if existing.Revision+1 != expectedRev {
				return errAssetRevisionRetry
			}
			effectiveVisibility := visibility
			if existing.Scope == AssetScopeShared {
				if explicitVisibility == AssetVisibilityPrivate {
					return bizerr.Conflict("已晋升为公用的资产不可设为私有")
				}
				if explicitVisibility == "" {
					// 已晋升公用的大陆资产再次更新时，未显式传 visibility 须维持原公用可见性，不得退回 private。
					effectiveVisibility = existing.Visibility
				}
			}
			before := existing
			existing.Name = name
			existing.Category = category
			existing.Visibility = effectiveVisibility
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
			existing.Revision = expectedRev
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
			if err := changeContinentUsage(tx, before, existing); err != nil {
				return err
			}
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			saved = existing
			return nil
		})
		if errors.Is(txErr, errAssetRevisionRetry) {
			_ = reconcileAssetFiles(target, written)
			lastErr = bizerr.Conflict("动态资产正在并发更新，请稍后重试")
			continue
		}
		if err = finishAssetWrite(target, written, txErr); err != nil {
			return nil, err
		}
		lastErr = nil
		break
	}
	if lastErr != nil {
		return nil, lastErr
	}
	if ownerContinentID != 0 {
		InvalidateContinentReferenceCache(ownerContinentID)
	}
	// 模型与贴图入队后台异步减面（gltfpack LOD0/1/2）与 KTX2 转码任务，不阻塞当前上传响应。
	if kind == AssetKindModel || kind == AssetKindTexture {
		if err := enqueueTerrainAssetOptimizeTask(saved); err != nil {
			// 原件已经提交，客户端可继续使用并看到优化失败的原因。
			saved.OptimizeStatus = AssetOptimizeStatusFailed
			saved.OptimizeError = "优化任务入队失败，已保留原件"
			statusErr := markAssetOptimizeStatus(saved, saved.OptimizeStatus, saved.OptimizeError)
			log.Printf("地形资产 %s 优化任务入队失败: %v", saved.Id, errors.Join(err, statusErr))
		}
	}
	res := mapAssetResponse(saved)
	return &res, nil
}

// PromoteAssetToShared 零拷贝将大陆私有资产晋升为公用公开资产（不搬迁物理文件、原大陆引用 URL 保持有效）。
// 严格遵循 pla_planet -> pla_terrain_continent -> pla_terrain_asset 锁序。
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
	var pre terrain_domain.Asset
	if err := domain.Db.Select("id, owner_continent_id, origin, author_id").Where("id IN ?", assetkey.ReadIDs(normalized)).First(&pre).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, bizerr.NotFound("动态地形资产不存在")
		}
		return nil, err
	}
	if pre.Origin == AssetOriginOfficial || pre.AuthorId != user.Id {
		return nil, bizerr.Forbidden("仅资产原作者可将该私有资产晋升为公用")
	}
	var updated terrain_domain.Asset
	err := domain.Db.Transaction(func(tx *gorm.DB) error {
		if pre.OwnerContinentId != 0 {
			if _, err := AssertContinentWriteAccess(tx, pre.OwnerContinentId, user.Id); err != nil {
				return err
			}
		}
		var existing terrain_domain.Asset
		if ferr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id IN ?", assetkey.ReadIDs(normalized)).First(&existing).Error; ferr != nil {
			if errors.Is(ferr, gorm.ErrRecordNotFound) {
				return bizerr.NotFound("动态地形资产不存在")
			}
			return ferr
		}
		if existing.Origin == AssetOriginOfficial || existing.AuthorId != user.Id {
			return bizerr.Forbidden("仅资产原作者可将该私有资产晋升为公用")
		}
		if existing.Scope == AssetScopeShared && existing.Visibility == AssetVisibilityPublic {
			updated = existing
			return nil
		}
		if existing.OwnerContinentId != 0 {
			if err := changeContinentUsage(tx, existing, existing); err != nil {
				return err
			}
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
	if updated.OwnerContinentId != 0 {
		InvalidateContinentReferenceCache(updated.OwnerContinentId)
	}
	res := mapAssetResponse(updated)
	return &res, nil
}

// DeleteAsset 由资产作者删除动态资产：若仍被其他星球或模板引用则拒绝硬删，否则即时清理文件与缓存。
// 严格遵循 pla_planet -> pla_terrain_continent -> pla_terrain_asset 锁序；允许从已归档大陆删除无引用资产以解除残留依赖。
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
	var pre terrain_domain.Asset
	if err := domain.Db.Select("id, owner_continent_id, origin, author_id").Where("id IN ?", assetkey.ReadIDs(normalized)).First(&pre).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return bizerr.NotFound("动态地形资产不存在")
		}
		return err
	}
	if pre.Origin == AssetOriginOfficial {
		return bizerr.Forbidden("官方大陆资产受保护，不可删除")
	}
	if pre.AuthorId != user.Id {
		return bizerr.Forbidden("仅资产原作者可删除该动态资产")
	}
	var deleted terrain_domain.Asset
	err := domain.Db.Transaction(func(tx *gorm.DB) error {
		if pre.OwnerContinentId != 0 {
			if _, err := assertContinentOwnerAccess(tx, pre.OwnerContinentId, user.Id, true); err != nil {
				return err
			}
		}
		var existing terrain_domain.Asset
		findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id IN ?", assetkey.ReadIDs(normalized)).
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
		if existing.OwnerContinentId != 0 {
			if err := changeContinentUsage(tx, existing, terrain_domain.Asset{}); err != nil {
				return err
			}
		}
		deleted = existing
		return tx.Delete(&existing).Error
	})
	if err != nil {
		return err
	}
	InvalidateDynamicAssetCache(normalized)
	if deleted.OwnerContinentId != 0 {
		InvalidateContinentReferenceCache(deleted.OwnerContinentId)
	}
	return reconcileAssetFiles(deleted, nil)
}
