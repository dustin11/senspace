package terrain

import (
	"encoding/json"
	"regexp"
	"senspace/domain/planet/assetkey"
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
	DynamicModelPresetPrefix = assetkey.SharedModelPrefix
	// DynamicTextureMaterialPrefix 为公用动态地表/物件贴图材质标识前缀。
	DynamicTextureMaterialPrefix = assetkey.SharedTexturePrefix
	// ContinentAssetPrefix 为大陆私有资产作用域前缀：c<continentId>:<类型简写>:<slug>。
	ContinentAssetPrefix = "c"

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

// 只接受规范十进制字符串。1000 是官方和自增号段间的保留值。
func IsValidContinentID(id string) bool {
	return assetkey.ValidID(id)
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

// BuildContinentAssetID 构造标准大陆私有资产标识（c<continentId>:<类型简写>:<slug>）。
func BuildContinentAssetID(continentID, assetType, slug string) string {
	return assetkey.Build("c"+continentID, assetType, strings.TrimSpace(slug))
}

// ParseContinentAssetID 只读兼容历史长键。
func ParseContinentAssetID(id string) (continentID, assetType, slug string, ok bool) {
	return assetkey.ParseContinent(id)
}

// IsContinentModelPresetID 判断是否为合法格式的大陆私有模型标识（c<id>:m:<slug>）。
func IsContinentModelPresetID(id string) bool {
	_, assetType, _, ok := ParseContinentAssetID(id)
	return ok && assetType == "model"
}

// IsContinentTextureMaterialID 判断是否为合法格式的大陆私有贴图标识（c<id>:t:<slug>）。
func IsContinentTextureMaterialID(id string) bool {
	_, assetType, _, ok := ParseContinentAssetID(id)
	return ok && assetType == "tex"
}

// IsContinentPackAssetID 判断是否为合法格式的大陆多节点 Kit 包标识（c<id>:p:<slug>）。
func IsContinentPackAssetID(id string) bool {
	_, assetType, _, ok := ParseContinentAssetID(id)
	return ok && assetType == "pack"
}

// IsContinentDataAssetID 判断是否为合法格式的大陆私有辅助数据标识（c<id>:d:<slug>）。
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
	return assetkey.Canonical(strings.TrimSpace(id))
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

// IsDynamicModelPresetID 判断是否为合法格式的动态模型预设标识（g:dm:<slug>）。
func IsDynamicModelPresetID(id string) bool {
	id = assetkey.Canonical(id)
	if !strings.HasPrefix(id, DynamicModelPresetPrefix) {
		return false
	}
	return terrainAssetSlugPattern.MatchString(strings.TrimPrefix(id, DynamicModelPresetPrefix))
}

// IsDynamicTextureMaterialID 判断是否为合法格式的动态贴图材质标识（g:dt:<slug>）。
func IsDynamicTextureMaterialID(id string) bool {
	id = assetkey.Canonical(id)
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
			Where("id IN ? AND kind = ? AND status = ?", assetkey.ReadIDs(normalized), kind, AssetStatusReady).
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
	// 兼容离线/官方导出至磁盘目录的大陆清单（如 1/manifest.json），允许规范 cN:* ID 直接通过校验。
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

// 迁移旧模型名后仍需按大陆清单验证，不将模型加入公用白名单。
func normalizeObjectPresetID(id string) string {
	if prefix, slug, ok := strings.Cut(id, "-"); ok && (prefix == "storybook" || prefix == "fairytale") {
		return "c1:m:" + slug
	}
	return assetkey.Canonical(id)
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
