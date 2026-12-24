package terrain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"senspace/pkg/bizerr"
	"strconv"
	"strings"
	"sync"
	"time"

	"senspace/domain"
	planet_surface "senspace/domain/planet/surface"
	terrain_domain "senspace/domain/planet/terrain"
)

const (
	// DynamicModelPresetPrefix 为公用动态模型预设标识前缀，避免与内置目录冲突。
	DynamicModelPresetPrefix = "dyn-model:"
	// DynamicTextureMaterialPrefix 为公用动态地表/物件贴图材质标识前缀。
	DynamicTextureMaterialPrefix = "dyn-tex:"
	// ContinentAssetPrefix 为大陆私有资产作用域前缀：continent:<continentId>:(model|tex|pack|data):<slug>。
	ContinentAssetPrefix = "continent:"

	AssetKindModel   = "model"
	AssetKindTexture = "texture"
	AssetKindData    = "data"

	AssetScopeShared    = "shared"
	AssetScopeContinent = "continent"

	AssetVisibilityPublic  = "public"
	AssetVisibilityPrivate = "private"

	AssetOriginOfficial = "official"
	AssetOriginUser     = "user"

	AssetStatusReady    = "ready"
	AssetStatusDisabled = "disabled"

	dynamicWhitelistCacheTTL = 30 * time.Second
)

var terrainAssetSlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

var continentIDPattern = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)

// 只接受规范十进制字符串。1000 是官方和自增号段间的保留值。
func IsValidContinentID(id string) bool {
	return id != "1000" && continentIDPattern.MatchString(id)
}

// 在协议边界校验后再转为无符号主键，禁止别名、前导零和空白。
func ParseContinentID(id string) (uint64, error) {
	if !IsValidContinentID(id) {
		return 0, bizerr.Parameter("大陆编号无效")
	}
	return strconv.ParseUint(id, 10, 64)
}

func optionalContinentID(id uint64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatUint(id, 10)
}

// BuildContinentAssetID 构造标准大陆私有资产标识（continent:<continentId>:(model|tex|pack|data):<slug>）。
func BuildContinentAssetID(continentID, assetType, slug string) string {
	cid := continentID
	return fmt.Sprintf("%s%s:%s:%s", ContinentAssetPrefix, cid, assetType, strings.TrimSpace(slug))
}

// ParseContinentAssetID 解析大陆私有资产标识（continent:<continentId>:(model|tex|pack|data):<slug>）。
func ParseContinentAssetID(id string) (continentID, assetType, slug string, ok bool) {
	if !strings.HasPrefix(id, ContinentAssetPrefix) {
		return "", "", "", false
	}
	rest := strings.TrimPrefix(id, ContinentAssetPrefix)
	parts := strings.Split(rest, ":")
	if len(parts) != 3 {
		return "", "", "", false
	}
	cid := parts[0]
	assetType = parts[1]
	slug = parts[2]
	if !IsValidContinentID(cid) || !terrainAssetSlugPattern.MatchString(slug) {
		return "", "", "", false
	}
	switch assetType {
	case "model", "tex", "pack", "data":
		return cid, assetType, slug, true
	default:
		return "", "", "", false
	}
}

// IsContinentModelPresetID 判断是否为合法格式的大陆私有模型标识（continent:<id>:model:<slug>）。
func IsContinentModelPresetID(id string) bool {
	_, assetType, _, ok := ParseContinentAssetID(id)
	return ok && assetType == "model"
}

// IsContinentTextureMaterialID 判断是否为合法格式的大陆私有贴图标识（continent:<id>:tex:<slug>）。
func IsContinentTextureMaterialID(id string) bool {
	_, assetType, _, ok := ParseContinentAssetID(id)
	return ok && assetType == "tex"
}

// IsContinentPackAssetID 判断是否为合法格式的大陆多节点 Kit 包标识（continent:<id>:pack:<slug>）。
func IsContinentPackAssetID(id string) bool {
	_, assetType, _, ok := ParseContinentAssetID(id)
	return ok && assetType == "pack"
}

// IsContinentDataAssetID 判断是否为合法格式的大陆私有辅助数据标识（continent:<id>:data:<slug>）。
func IsContinentDataAssetID(id string) bool {
	_, assetType, _, ok := ParseContinentAssetID(id)
	return ok && assetType == "data"
}

// IsAnyDynamicTerrainAssetID 判断是否为任意合法动态或大陆私有资产 ID。
func IsAnyDynamicTerrainAssetID(id string) bool {
	if IsDynamicModelPresetID(id) || IsDynamicTextureMaterialID(id) {
		return true
	}
	_, _, _, ok := ParseContinentAssetID(id)
	return ok
}

// NormalizeAnyDynamicAssetID 规范化动态或大陆私有资产 ID。
func NormalizeAnyDynamicAssetID(id string) string {
	trimmed := strings.TrimSpace(id)
	if cid, assetType, slug, ok := ParseContinentAssetID(trimmed); ok {
		return BuildContinentAssetID(cid, assetType, slug)
	}
	return trimmed
}

type cachedAssetValidity struct {
	valid     bool
	expiresAt time.Time
}

var (
	dynamicWhitelistMu    sync.RWMutex
	dynamicWhitelistCache = map[string]cachedAssetValidity{}
	// dynamicAssetExistsLookup 允许单测在无 MySQL 环境下注入动态白名单数据源。
	dynamicAssetExistsLookup = lookupDynamicAssetReadyFromDB
)

// IsDynamicModelPresetID 判断是否为合法格式的动态模型预设标识（dyn-model:<slug>）。
func IsDynamicModelPresetID(id string) bool {
	if !strings.HasPrefix(id, DynamicModelPresetPrefix) {
		return false
	}
	return terrainAssetSlugPattern.MatchString(strings.TrimPrefix(id, DynamicModelPresetPrefix))
}

// IsDynamicTextureMaterialID 判断是否为合法格式的动态贴图材质标识（dyn-tex:<slug>）。
func IsDynamicTextureMaterialID(id string) bool {
	if !strings.HasPrefix(id, DynamicTextureMaterialPrefix) {
		return false
	}
	return terrainAssetSlugPattern.MatchString(strings.TrimPrefix(id, DynamicTextureMaterialPrefix))
}

// InvalidateDynamicAssetCache 在上传、更新或删除动态资产后立即使对应白名单缓存失效。
func InvalidateDynamicAssetCache(id string) {
	dynamicWhitelistMu.Lock()
	defer dynamicWhitelistMu.Unlock()
	if id == "" {
		dynamicWhitelistCache = map[string]cachedAssetValidity{}
		return
	}
	delete(dynamicWhitelistCache, id)
}

func lookupDynamicAssetReadyFromDB(id, kind string) bool {
	normalized := NormalizeAnyDynamicAssetID(id)
	if domain.Db != nil {
		var count int64
		err := domain.Db.Model(&terrain_domain.Asset{}).
			Where("id = ? AND kind = ? AND status = ?", normalized, kind, AssetStatusReady).
			Count(&count).Error
		if err == nil && count > 0 {
			return true
		}
		// 大陆私有模型支持打包在多节点 Kit 包（pack_id != ''）中：检查该大陆已就绪 Kit 包元数据是否声明了该 slug。
		// 晋升公用的 Kit 包仍保留 owner_continent_id，不能叠加 scope='continent' 过滤。
		if kind == AssetKindModel {
			if cid, assetType, slug, ok := ParseContinentAssetID(normalized); ok && assetType == "model" {
				if ownerID, perr := ParseContinentID(cid); perr == nil {
					var packs []terrain_domain.Asset
					if perr := domain.Db.
						Select("meta_json").
						Where("owner_continent_id = ? AND kind = ? AND pack_id <> '' AND status = ?",
							ownerID, AssetKindModel, AssetStatusReady).
						Find(&packs).Error; perr == nil {
						for _, p := range packs {
							if packMetaContainsItem(p.MetaJson, slug) {
								return true
							}
						}
					}
				}
			}
		}
	}
	// 兼容离线/官方导出至磁盘目录的大陆清单（如 1/manifest.json），允许规范 continent:<id>:* ID 直接通过校验。
	if cid, assetType, slug, ok := ParseContinentAssetID(normalized); ok {
		id, err := ParseContinentID(cid)
		if err != nil {
			return false
		}
		if _, err := lookupContinent(id); err != nil {
			return false
		}
		if diskManifest, derr := readDiskContinentManifest(id); derr == nil && diskManifest != nil {
			switch {
			case kind == AssetKindModel && assetType == "model":
				if _, exists := diskManifest.Models[slug]; exists {
					return true
				}
				for _, pack := range diskManifest.Packs {
					if _, exists := pack.Items[slug]; exists {
						return true
					}
				}
			case kind == AssetKindTexture && assetType == "tex":
				if _, exists := diskManifest.Materials[slug]; exists {
					return true
				}
			case kind == AssetKindData && assetType == "data":
				if _, exists := diskManifest.Data[slug]; exists {
					return true
				}
			}
		}
	}
	return false
}

func packMetaContainsItem(metaJson, slug string) bool {
	if strings.TrimSpace(metaJson) == "" || slug == "" {
		return false
	}
	var parsed struct {
		Items map[string]json.RawMessage `json:"items"`
	}
	if json.Unmarshal([]byte(metaJson), &parsed) != nil {
		return false
	}
	_, exists := parsed.Items[slug]
	return exists
}

func isDynamicAssetReady(id, kind string) bool {
	normalized := NormalizeAnyDynamicAssetID(id)
	now := time.Now()
	dynamicWhitelistMu.RLock()
	cached, ok := dynamicWhitelistCache[normalized]
	dynamicWhitelistMu.RUnlock()
	if ok && now.Before(cached.expiresAt) {
		return cached.valid
	}
	valid := dynamicAssetExistsLookup(normalized, kind)
	dynamicWhitelistMu.Lock()
	dynamicWhitelistCache[normalized] = cachedAssetValidity{
		valid:     valid,
		expiresAt: now.Add(dynamicWhitelistCacheTTL),
	}
	dynamicWhitelistMu.Unlock()
	return valid
}

// IsAllowedObjectPresetID 校验物件预设：先查内置静态目录（零数据库开销），再按需校验公用动态模型与大陆私有模型。
func IsAllowedObjectPresetID(id string) bool {
	if _, exists := terrainObjectPresetIds[id]; exists {
		return true
	}
	if !IsDynamicModelPresetID(id) && !IsContinentModelPresetID(id) {
		return false
	}
	return isDynamicAssetReady(id, AssetKindModel)
}

// normalizeSurfaceMaterialID 将历史材质标识归一化为当前规范 ID，保证旧存档平滑升级。
func normalizeSurfaceMaterialID(id string) string {
	normalized := NormalizeAnyDynamicAssetID(id)
	if IsContinentTextureMaterialID(normalized) || IsDynamicTextureMaterialID(normalized) {
		return normalized
	}
	return planet_surface.NormalizeMaterialID(normalized)
}

// IsAllowedSurfaceMaterialID 校验地表／物件材质：先查内置静态目录，再按需校验公用动态贴图与大陆私有贴图。
func IsAllowedSurfaceMaterialID(id string) bool {
	if planet_surface.IsMaterialID(id) {
		return true
	}
	if !IsDynamicTextureMaterialID(id) && !IsContinentTextureMaterialID(id) {
		return false
	}
	return isDynamicAssetReady(id, AssetKindTexture)
}
