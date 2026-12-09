package terrain

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

// 模型包预设白名单由前端 TerrainModelPackCatalog.data.json 自动同步生成，新增模型包无需手工双写。
//
//go:embed model_catalog.json
var terrainModelCatalogJSON []byte

func init() {
	var ids []string
	if err := json.Unmarshal(terrainModelCatalogJSON, &ids); err != nil {
		panic(fmt.Errorf("地形模型包目录无法解码: %w", err))
	}
	for _, id := range ids {
		if id == "" {
			panic("地形模型包目录缺少预设标识")
		}
		terrainObjectPresetIds[id] = struct{}{}
	}
}
