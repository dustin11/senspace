// Package surface 定义星球表面可持久化的公共语义。
package surface

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

// 地表纹理白名单由前端 TerrainTextureCatalog.data.json 自动同步生成。
//
//go:embed material_catalog.json
var surfaceMaterialCatalogJSON []byte

var materialIDs = map[string]struct{}{}

func init() {
	var ids []string
	if err := json.Unmarshal(surfaceMaterialCatalogJSON, &ids); err != nil {
		panic(fmt.Errorf("地表纹理目录无法解码: %w", err))
	}
	for _, id := range ids {
		if id == "" {
			panic("地表纹理目录缺少材质标识")
		}
		materialIDs[id] = struct{}{}
	}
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
