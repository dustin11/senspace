package terrain

import (
	"encoding/json"
	"sort"
	"strings"

	"senspace/domain"
	planet_surface "senspace/domain/planet/surface"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/bizerr"
)

const aiTerrainCatalogSchemaVersion = 1

// AITerrainLimits 返回 AI 生成地形、模型与贴图必须严格遵守的服务端硬预算上限。
type AITerrainLimits struct {
	MaxStateBytes           int     `json:"maxStateBytes"`
	MaxPlatforms            int     `json:"maxPlatforms"`
	MaxTotalHeightChunks    int     `json:"maxTotalHeightChunks"`
	MaxObjects              int     `json:"maxObjects"`
	MaxObjectsPerPlatform   int     `json:"maxObjectsPerPlatform"`
	MaxObjectsPerRoom       int     `json:"maxObjectsPerRoom"`
	MaxTotalObjects         int     `json:"maxTotalObjects"`
	MaxAssemblies           int     `json:"maxAssemblies"`
	MaxAssemblyMembers      int     `json:"maxAssemblyMembers"`
	MaxPrefabs              int     `json:"maxPrefabs"`
	MaxPrefabParts          int     `json:"maxPrefabParts"`
	MaxVegetationPatches    int     `json:"maxVegetationPatches"`
	MaxVegetationInstances  int     `json:"maxVegetationInstances"`
	MaxModelAssetBytes      int     `json:"maxModelAssetBytes"`
	MaxModelTriangles       int     `json:"maxModelTriangles"`
	MaxModelVertices        int     `json:"maxModelVertices"`
	MaxModelExtentMeters    float64 `json:"maxModelExtentMeters"`
	MaxTextureAssetBytes    int     `json:"maxTextureAssetBytes"`
	MinTextureDimension     int     `json:"minTextureDimension"`
	MaxTextureDimension     int     `json:"maxTextureDimension"`
	MaxDataAssetBytes       int     `json:"maxDataAssetBytes"`
	MaxAssetMetaBytes       int     `json:"maxAssetMetaBytes"`
	DecimationThresholdTris int     `json:"decimationThresholdTriangles"`
}

// AICatalogAssetSummary 为面向 AI 提示词上下文裁剪后的紧凑动态资产摘要（降低 token 消耗）。
type AICatalogAssetSummary struct {
	Id            string      `json:"id"`
	Kind          string      `json:"kind"`
	Name          string      `json:"name"`
	Category      string      `json:"category,omitempty"`
	TriangleCount int         `json:"triangleCount,omitempty"`
	Bounds        *[6]float64 `json:"bounds,omitempty"`
	Roughness     *float64    `json:"roughness,omitempty"`
	BaseColorHex  string      `json:"baseColorHex,omitempty"`
	HasNormalMap  bool        `json:"hasNormalMap,omitempty"`
}

// AITerrainCatalogResponse 汇总 AI 零代码构建新大陆所需的全量复用目录、命名规则、硬限制与声明式能力。
type AITerrainCatalogResponse struct {
	SchemaVersion           int                     `json:"schemaVersion"`
	ContinentId             string                  `json:"continentId,omitempty"`
	ReusePriority           []string                `json:"reusePriority"`
	NamingConventions       map[string]string       `json:"namingConventions"`
	Limits                  AITerrainLimits         `json:"limits"`
	Primitives              []string                `json:"primitives"`
	ParametricShapes        []string                `json:"parametricShapes"`
	BuiltinMaterials        []string                `json:"builtinMaterials"`
	BuiltinRocks            []string                `json:"builtinRocks"`
	BuiltinPlants           []string                `json:"builtinPlants"`
	BuiltinFences           []string                `json:"builtinFences"`
	BuiltinCoverageLayers   []string                `json:"builtinCoverageLayers"`
	SharedDynamicModels     []AICatalogAssetSummary `json:"sharedDynamicModels"`
	SharedDynamicTextures   []AICatalogAssetSummary `json:"sharedDynamicTextures"`
	ContinentPrivateAssets  *ContinentAssetManifest `json:"continentPrivateAssets,omitempty"`
	DeclarativeCapabilities map[string]any          `json:"declarativeCapabilities"`
}

var coreReusablePrimitives = []string{
	"arch",
	"box",
	"cone",
	"cylinder",
	"frustum",
	"octagonal-prism",
	"pyramid",
	"sphere",
	"torus",
	"wedge",
}

var coreReusableRocks = []string{
	"pebble-rock",
	"rock",
	"rock-jointed-pillar",
	"rock-pillar",
	"rock-ridge",
	"rock-slab",
}

// GetAITerrainCatalog 面向 AI 生成工作流返回精简、权威的公用资产复用目录与指定大陆私有清单。
// 默认自动排除童话大陆专属（storybook-*）预设与材质，确保新大陆与官方大陆资产彻底隔离。
func GetAITerrainCatalog(rawContinentID string, callerUserID uint64) (*AITerrainCatalogResponse, error) {
	cid := rawContinentID
	if cid != "" && !IsValidContinentID(cid) {
		return nil, bizerr.Parameter("大陆编号须为有效的纯数字编号")
	}

	parametricShapes := make([]string, 0, 16)
	for id := range terrainObjectPresetIds {
		if strings.HasPrefix(id, "shape-") {
			parametricShapes = append(parametricShapes, id)
		}
	}
	sort.Strings(parametricShapes)

	claimedLegacyIDs, err := ListContinentClaimedLegacyIDs()
	if err != nil {
		return nil, err
	}

	builtinPlants := make([]string, 0, len(terrainPlantPresetIds))
	for id := range terrainPlantPresetIds {
		if _, ownedByContinent := claimedLegacyIDs[id]; ownedByContinent {
			continue
		}
		builtinPlants = append(builtinPlants, id)
	}
	sort.Strings(builtinPlants)

	builtinMaterials := make([]string, 0, 32)
	for _, id := range planet_surface.ListSharedMaterialIDs() {
		if _, ownedByContinent := claimedLegacyIDs[id]; ownedByContinent {
			continue
		}
		builtinMaterials = append(builtinMaterials, id)
	}

	builtinFences := make([]string, 0, len(fenceModelIds))
	for id := range fenceModelIds {
		builtinFences = append(builtinFences, id)
	}
	sort.Strings(builtinFences)

	builtinCoverageLayers := make([]string, 0, len(terrainVegetationCategoryPresetIds))
	for cat := range terrainVegetationCategoryPresetIds {
		if strings.HasSuffix(cat, "-coverage") {
			builtinCoverageLayers = append(builtinCoverageLayers, cat)
		}
	}
	sort.Strings(builtinCoverageLayers)

	sharedModels := make([]AICatalogAssetSummary, 0)
	sharedTextures := make([]AICatalogAssetSummary, 0)
	if domain.Db != nil {
		var rows []terrain_domain.Asset
		if err := domain.Db.
			Where("scope = ? AND visibility = ? AND status = ?",
				AssetScopeShared, AssetVisibilityPublic, AssetStatusReady).
			Order("kind ASC, category ASC, id ASC").
			Limit(200).
			Find(&rows).Error; err == nil {
			for _, row := range rows {
				summary := AICatalogAssetSummary{
					Id:       row.Id,
					Kind:     row.Kind,
					Name:     row.Name,
					Category: row.Category,
				}
				switch row.Kind {
				case AssetKindModel:
					summary.TriangleCount = row.TriangleCount
					if row.BoundsJson != "" {
						var b [6]float64
						if json.Unmarshal([]byte(row.BoundsJson), &b) == nil {
							summary.Bounds = &b
						}
					}
					sharedModels = append(sharedModels, summary)
				case AssetKindTexture:
					r := row.Roughness
					summary.Roughness = &r
					summary.BaseColorHex = row.BaseColorHex
					summary.HasNormalMap = row.NormalFilePath != ""
					sharedTextures = append(sharedTextures, summary)
				}
			}
		}
	}

	var continentPrivate *ContinentAssetManifest
	if cid != "" {
		manifest, _, err := GetContinentManifest(cid, callerUserID)
		if err != nil {
			return nil, err
		}
		continentPrivate = manifest
	}

	return &AITerrainCatalogResponse{
		SchemaVersion: aiTerrainCatalogSchemaVersion,
		ContinentId:   cid,
		ReusePriority: []string{
			"1_primitives_and_parametric_shapes_in_assemblies",
			"2_builtin_shared_materials_plants_rocks_fences",
			"3_community_shared_dynamic_assets",
			"4_existing_continent_private_assets",
			"5_generate_and_upload_new_continent_private_assets",
		},
		NamingConventions: map[string]string{
			"sharedModel":      DynamicModelPresetPrefix + "<slug>",
			"sharedTexture":    DynamicTextureMaterialPrefix + "<slug>",
			"continentExample": "continent:1001:model:oasis-arch",
			"continentModel":   "continent:<continentId>:model:<slug>",
			"continentTexture": "continent:<continentId>:tex:<slug>",
			"continentPack":    "continent:<continentId>:pack:<slug>",
			"continentData":    "continent:<continentId>:data:<slug>",
		},
		Limits: AITerrainLimits{
			MaxStateBytes:           maxStateBytes,
			MaxPlatforms:            maxPlatforms,
			MaxTotalHeightChunks:    maxTotalHeightChunks,
			MaxObjects:              maxObjectsPerPlatform,
			MaxObjectsPerPlatform:   maxObjectsPerPlatform,
			MaxObjectsPerRoom:       maxObjectsPerRoom,
			MaxTotalObjects:         maxTotalObjects,
			MaxAssemblies:           maxAssemblies,
			MaxAssemblyMembers:      maxAssemblyMembers,
			MaxPrefabs:              maxPrefabs,
			MaxPrefabParts:          maxPrefabParts,
			MaxVegetationPatches:    maxVegetationPatches,
			MaxVegetationInstances:  maxVegetationInstances,
			MaxModelAssetBytes:      MaxTerrainModelAssetBytes,
			MaxModelTriangles:       maxGLBTriangles,
			MaxModelVertices:        maxGLBVertices,
			MaxModelExtentMeters:    maxGLBExtentMeters,
			MaxTextureAssetBytes:    MaxTerrainTextureAssetBytes,
			MinTextureDimension:     minTextureDimension,
			MaxTextureDimension:     maxTextureDimension,
			MaxDataAssetBytes:       MaxTerrainDataAssetBytes,
			MaxAssetMetaBytes:       MaxTerrainAssetMetaBytes,
			DecimationThresholdTris: minTrianglesForDecimation,
		},
		Primitives:             append([]string(nil), coreReusablePrimitives...),
		ParametricShapes:       parametricShapes,
		BuiltinMaterials:       builtinMaterials,
		BuiltinRocks:           append([]string(nil), coreReusableRocks...),
		BuiltinPlants:          builtinPlants,
		BuiltinFences:          builtinFences,
		BuiltinCoverageLayers:  builtinCoverageLayers,
		SharedDynamicModels:    sharedModels,
		SharedDynamicTextures:  sharedTextures,
		ContinentPrivateAssets: continentPrivate,
		DeclarativeCapabilities: map[string]any{
			"zeroCodeContinent": true,
			"terrainSurface": map[string]any{
				"heightField":  true,
				"surfaceBlend": []string{"base", "steep", "highland", "lowland", "waterEdge", "shadeTint", "windRipple", "sparkle"},
				"lakes":        true,
				"rivers":       true,
				"mountains":    true,
			},
			"environment": map[string]any{
				"themeEnvironment": []string{"skyZenith", "skyHorizon", "sunHaze", "sunHazeStrength", "sunAzimuth", "fogColor", "fogDensity", "cloudDensity"},
				"defaultCamera":    []string{"eye", "target", "duration"},
			},
			"roads": map[string]any{
				"groundFollow": true,
				"elevated":     true,
				"tunnels":      true,
			},
			"assetPipeline": map[string]any{
				"registerEndpoint":    "POST /api/v1/terrain-continents",
				"uploadEndpoint":      "POST /api/v1/terrain-assets",
				"manifestEndpoint":    "GET /api/v1/terrain-continents/:id/manifest",
				"autoModelLods":       []string{"lod0_meshopt", "lod1_40pct", "lod2_18pct"},
				"autoTextureKtx2":     []string{"basecolor_srgb_uastc", "normal_linear_uastc"},
				"supportsNormalFile":  true,
				"supportsKitPackMeta": true,
				"supportsDataKind":    true,
			},
		},
	}, nil
}
