// Package surface 定义星球表面可持久化的公共语义。
package surface

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"senspace/domain/planet/assetkey"
	"sort"
	"strings"
)

// 地表纹理白名单由前端 TerrainTextureCatalog.data.json 自动同步生成。
//
//go:embed material_catalog.json
var surfaceMaterialCatalogJSON []byte

//go:embed shared_material_catalog.json
var sharedSurfaceMaterialCatalogJSON []byte

var (
	materialIDs             = map[string]struct{}{}
	sortedMaterialIDs       []string
	sortedSharedMaterialIDs []string
)

func init() {
	var ids []string
	if err := json.Unmarshal(surfaceMaterialCatalogJSON, &ids); err != nil {
		panic(fmt.Errorf("地表纹理目录无法解码: %w", err))
	}
	for _, id := range ids {
		if id == "" {
			panic("地表纹理目录缺少材质标识")
		}
		if _, dup := materialIDs[id]; !dup {
			materialIDs[id] = struct{}{}
			sortedMaterialIDs = append(sortedMaterialIDs, id)
		}
	}
	sort.Strings(sortedMaterialIDs)

	var sharedIDs []string
	if err := json.Unmarshal(sharedSurfaceMaterialCatalogJSON, &sharedIDs); err != nil {
		panic(fmt.Errorf("公用地表纹理目录无法解码: %w", err))
	}
	seenShared := map[string]struct{}{}
	for _, id := range sharedIDs {
		if id == "" {
			continue
		}
		if _, dup := seenShared[id]; !dup {
			seenShared[id] = struct{}{}
			sortedSharedMaterialIDs = append(sortedSharedMaterialIDs, id)
		}
	}
	sort.Strings(sortedSharedMaterialIDs)
}

// ListMaterialIDs 返回已排序的全部内置地表材质白名单副本。
func ListMaterialIDs() []string {
	out := make([]string, len(sortedMaterialIDs))
	copy(out, sortedMaterialIDs)
	return out
}

// ListSharedMaterialIDs 返回剔除大陆私有遗留项后的纯公用地表材质列表（供新大陆与 AI 目录复用）。
func ListSharedMaterialIDs() []string {
	out := make([]string, len(sortedSharedMaterialIDs))
	copy(out, sortedSharedMaterialIDs)
	return out
}

// legacyMaterialIDAliases 将已更名的旧材质标识自动归一化为规范标识，确保旧存档平滑迁移。
var legacyMaterialIDAliases = map[string]string{
	"trail-fieldstone": "g:t:fieldstone",
	"yellow-pebble":    "yellow-stone",
}

// NormalizeMaterialID 把历史材质标识映射为规范标识；其余标识原样返回。
func NormalizeMaterialID(id string) string {
	id = assetkey.Canonical(id)
	if prefix, slug, ok := strings.Cut(id, "-"); ok && (prefix == "storybook" || prefix == "fairytale") {
		switch slug {
		case "limewash", "oakwood", "lightwood", "girl":
			return "g:t:" + slug
		case "linen", "shop-paint", "painted-panels", "clock-gallery", "earthenware", "clockwork", "glasshouse", "workshop":
			return "c1:t:" + slug
		}
	}
	if prefix, ok := strings.CutSuffix(id, "-pasture"); ok && (prefix == "ground-storybook" || prefix == "ground-fairytale") {
		return "c1:t:pasture"
	}
	if canonical, exists := legacyMaterialIDAliases[id]; exists {
		return canonical
	}
	return id
}

// IsMaterialID 判断纹理是否为地形和道路都允许持久化的表面纹理。
func IsMaterialID(id string) bool {
	_, exists := materialIDs[id]
	return exists
}

// 判断纹理是否允许用于地形和道路围栏。
func IsFenceMaterialID(id string) bool {
	return IsMaterialID(id)
}
