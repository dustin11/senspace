package terrain

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"senspace/domain"
	planet_surface "senspace/domain/planet/surface"
	terrain_domain "senspace/domain/planet/terrain"
)

const (
	// DynamicModelPresetPrefix 为动态模型预设标识前缀，避免与内置目录冲突。
	DynamicModelPresetPrefix = "dyn-model:"
	// DynamicTextureMaterialPrefix 为动态地表/物件贴图材质标识前缀。
	DynamicTextureMaterialPrefix = "dyn-tex:"

	AssetKindModel   = "model"
	AssetKindTexture = "texture"

	AssetStatusReady    = "ready"
	AssetStatusDisabled = "disabled"

	dynamicWhitelistCacheTTL = 30 * time.Second
)

var terrainAssetSlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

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
	if domain.Db == nil {
		return false
	}
	var count int64
	err := domain.Db.Model(&terrain_domain.Asset{}).
		Where("id = ? AND kind = ? AND status = ?", id, kind, AssetStatusReady).
		Count(&count).Error
	return err == nil && count > 0
}

func isDynamicAssetReady(id, kind string) bool {
	now := time.Now()
	dynamicWhitelistMu.RLock()
	cached, ok := dynamicWhitelistCache[id]
	dynamicWhitelistMu.RUnlock()
	if ok && now.Before(cached.expiresAt) {
		return cached.valid
	}
	valid := dynamicAssetExistsLookup(id, kind)
	dynamicWhitelistMu.Lock()
	dynamicWhitelistCache[id] = cachedAssetValidity{
		valid:     valid,
		expiresAt: now.Add(dynamicWhitelistCacheTTL),
	}
	dynamicWhitelistMu.Unlock()
	return valid
}

// IsAllowedObjectPresetID 校验物件预设：先查内置静态目录（零数据库开销），再按需校验 pla_terrain_asset 动态模型。
func IsAllowedObjectPresetID(id string) bool {
	if _, exists := terrainObjectPresetIds[id]; exists {
		return true
	}
	if !IsDynamicModelPresetID(id) {
		return false
	}
	return isDynamicAssetReady(id, AssetKindModel)
}

// normalizeSurfaceMaterialID 将历史材质标识归一化为当前规范 ID，保证旧存档平滑升级。
func normalizeSurfaceMaterialID(id string) string {
	return planet_surface.NormalizeMaterialID(id)
}

// IsAllowedSurfaceMaterialID 校验地表／物件材质：先查内置静态目录，再按需校验 pla_terrain_asset 动态贴图。
func IsAllowedSurfaceMaterialID(id string) bool {
	if planet_surface.IsMaterialID(id) {
		return true
	}
	if !IsDynamicTextureMaterialID(id) {
		return false
	}
	return isDynamicAssetReady(id, AssetKindTexture)
}
