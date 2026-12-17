// Package surface 定义星球表面可持久化的公共语义。
package surface

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
)

// 地表纹理白名单由前端 TerrainTextureCatalog.data.json 自动同步生成。
//
//go:embed material_catalog.json
var surfaceMaterialCatalogJSON []byte

var (
	materialIDs       = map[string]struct{}{}
	sortedMaterialIDs []string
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
}

// ListMaterialIDs 返回已排序的全部内置地表材质白名单副本。
func ListMaterialIDs() []string {
	out := make([]string, len(sortedMaterialIDs))
	copy(out, sortedMaterialIDs)
	return out
}

// legacyMaterialIDAliases 将已更名的旧材质标识自动归一化为规范标识，确保旧存档平滑迁移。
var legacyMaterialIDAliases = map[string]string{
	"yellow-pebble": "yellow-stone",
}

// NormalizeMaterialID 把历史材质标识映射为规范标识；其余标识原样返回。
func NormalizeMaterialID(id string) string {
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
