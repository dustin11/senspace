package terrain

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"senspace/domain"
	address_domain "senspace/domain/planet/address"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/app/security"
	"senspace/pkg/bizerr"
	address_service "senspace/service/planet/address"
	planet_service "senspace/service/planet/planet"
	road_service "senspace/service/planet/road"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const (
	// 当前支持的地形状态结构版本。
	currentSchemaVersion = 11
	// 单个地形状态允许的最大字节数（8 MiB）。
	maxStateBytes = 8 * 1024 * 1024
	// MaxSaveRequestBodyBytes 限制地形发布 HTTP 请求体上限，为外层信封预留 256 KiB。
	MaxSaveRequestBodyBytes = maxStateBytes + 256*1024
	// 单个星球允许的平台记录上限。
	maxPlatforms = 128
	// 单个星球允许的高度块总量（含平台高度场与山面笔刷）。
	maxTotalHeightChunks = 8192
	// 单个星球允许的道路山洞截面总量。
	maxTotalRoadTunnelSections = 32768
	// 单个大陆/平台允许的室外外壳物件记录上限（按 platformId 隔离，不含带 roomId 的室内件）。
	maxObjectsPerPlatform = 5000
	// 兼容旧内部命名：单大陆室外外壳物件上限。
	maxObjects = maxObjectsPerPlatform
	// 单个室内房间允许的物件记录上限（按组合体与 roomId 隔离，不挤占大陆室外外壳配额）。
	maxObjectsPerRoom = 512
	// 单个星球允许的物件记录总安全阀（防恶意构造大数组，日常受大陆外壳配额、房间配额与 8 MiB 状态体积约束）。
	maxTotalObjects = 20000
	// 单个星球允许的组合体记录上限。
	maxAssemblies = 512
	// 单个星球允许的预制体记录上限。
	maxPrefabs = 256
	// 单个组合体允许引用的物件上限。
	maxAssemblyMembers = 640
	// 完整组合可原样保存为预制体。
	maxPrefabParts = maxAssemblyMembers
	// 单星球紧凑植被批次和实例预算。
	maxVegetationPatches           = 2048
	maxVegetationInstancesPerPatch = 4096
	maxVegetationInstances         = 50000
	// 稀疏覆盖层和有效遮罩块预算。
	maxVegetationCoverageLayers = 512
	maxVegetationCoverageTiles  = 384
	// 公开读取触发旧数据惰性迁移时的最大 CAS 重试次数。
	maxGetPublishedMigrateRetries = 5
	// 发布合并时若遇并发写入的最大 CAS 重试次数。
	maxSavePublishedMergeRetries = 3
)

var errTerrainRevisionChanged = errors.New("terrain revision changed concurrently")

// 空地形状态的规范 JSON 表示。
var emptyState = json.RawMessage(`{"platforms":[],"objects":[],"assemblies":[],"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]}`)

const (
	// 地形记录 ID 的最大长度。
	maxRecordIdLength = 128
	// 位置和旋转分量的绝对值上限。
	maxTransformComponent = 1_000_000
	// 缩放分量的最大值。
	maxScaleComponent = 1_000
	// 物件变体种子的最大值。
	maxTerrainVariantSeed = 2_147_483_647
)

// 允许发布的地形物件预设（植物与模型包预设分别由 plant_catalog.go 与 model_catalog.go 自动注入）。
var terrainObjectPresetIds = map[string]struct{}{
	"shape-box": {}, "shape-wedge": {}, "shape-corner": {}, "shape-frustum": {}, "shape-prism": {}, "shape-pipe": {}, "shape-arc": {}, "shape-dome": {}, "shape-capsule": {}, "shape-extrude": {}, "shape-sweep": {}, "shape-lathe": {}, "shape-loft": {}, "shape-roof": {}, "shape-mesh": {},
	"moss-patch":          {}, // 保留已发布的旧地衣资源。
	"rock":                {},
	"rock-pillar":         {},
	"rock-slab":           {},
	"rock-ridge":          {},
	"rock-jointed-pillar": {},
	"pebble-rock":         {},
	"box":                 {},
	"sphere":              {},
	"cylinder":            {},
	"cone":                {},
	"wedge":               {},
	"frustum":             {},
	"octagonal-prism":     {},
	"torus":               {},
	"pyramid":             {},
	"arch":                {},
}

// 植物资源身份；仅木本资源可按枝叶规则承载贴附。
var terrainPlantPresetIds = map[string]struct{}{"moss-patch": {}}

// 覆盖分类无实体模型；植物分类由生成目录初始化。
var terrainVegetationCategoryPresetIds = map[string]map[string]struct{}{
	"moss-coverage": {}, "mud-coverage": {}, "sand-coverage": {}, "lichen-coverage": {}, "fallen-leaves-coverage": {},
	"moss-accent": {"moss-patch": {}},
}

// 允许发布的围栏模型。
var fenceModelIds = map[string]struct{}{
	"brick-curb":        {},
	"road-curb":         {},
	"highway-guardrail": {},
	"arrow-barrier":     {},
	"park-railing":      {},
	"timber-rail":       {},
	"brick-wall":        {},
}

// 服务端校验后的独立位置、旋转与缩放。
type terrainTransform struct {
	Position []float64 `json:"position"`
	Rotation []float64 `json:"rotation"`
	Scale    []float64 `json:"scale"`
}

// terrainFence 保存平台外边界围栏样式。
type terrainFence struct {
	ModelId    string `json:"modelId"`
	MaterialId string `json:"materialId"`
}

// 允许发布的平台记录。
type terrainValleyPlacement struct {
	Center []float64 `json:"center"`
	Scale  float64   `json:"scale"`
}

// terrainPlatformTheme 保存通用地块主题扩展配置。
type terrainPlatformTheme struct {
	Id               string                        `json:"id"`
	Placement        *terrainValleyPlacement       `json:"placement,omitempty"`
	Params           map[string]float64            `json:"params,omitempty"`
	Environment      *terrainPlatformEnvironment   `json:"environment,omitempty"`
	GroundPigment    *terrainPlatformGroundPigment `json:"groundPigment,omitempty"`
	WaterwaysDataKey string                        `json:"waterwaysDataKey,omitempty"`
	DefaultCamera    *terrainPlatformDefaultCamera `json:"defaultCamera,omitempty"`
}

type terrainPlatform struct {
	Theme         *terrainPlatformTheme `json:"theme,omitempty"`
	SurfaceBlend  *terrainSurfaceBlend  `json:"surfaceBlend,omitempty"`
	Id            string                `json:"id"`
	Kind          string                `json:"kind"`
	ContinentCode string                `json:"continentCode,omitempty"`
	ContinentName string                `json:"continentName,omitempty"`
	MaterialId    string                `json:"materialId"`
	Transform     terrainTransform      `json:"transform"`
	HeightField   terrainHeightField    `json:"heightField"`
	// 沿平台外边界闭环铺设的可选围栏。
	Fence *terrainFence `json:"fence,omitempty"`
	// 平台级通用 NPC 布置列表（仅引用全局外观 g:m:*）。
	NpcPlacements []terrainPlatformNpcPlacement `json:"npcPlacements,omitempty"`
	// 非破坏式山地定义。
	Mountains []terrainMountain `json:"mountains,omitempty"`
	// 正式道路通行截面，首载先恢复洞形，再由道路源校准。
	RoadTunnels []terrainRoadTunnel `json:"roadTunnels,omitempty"`
}

// terrainSurfaceAnchor 表示简单局部挂点或稳定 LOD0 三角形锚点。
type terrainSurfaceAnchor struct {
	Kind               string            `json:"kind"`
	HostObjectId       string            `json:"hostObjectId"`
	LocalTransform     *terrainTransform `json:"localTransform,omitempty"`
	TriangleIndex      *int              `json:"triangleIndex,omitempty"`
	Barycentric        []float64         `json:"barycentric,omitempty"`
	FallbackLocalPoint []float64         `json:"fallbackLocalPoint,omitempty"`
	TangentRotation    *float64          `json:"tangentRotation,omitempty"`
	NormalOffset       *float64          `json:"normalOffset,omitempty"`
}

// 允许发布的实例物件记录。
type terrainObject struct {
	Id                string                `json:"id"`
	Kind              string                `json:"kind"`
	PlatformId        string                `json:"platformId,omitempty"`
	RoomId            string                `json:"roomId,omitempty"`
	PresetId          string                `json:"presetId"`
	MaterialId        string                `json:"materialId,omitempty"`
	Transform         terrainTransform      `json:"transform"`
	VariantSeed       int64                 `json:"variantSeed"`
	SurfaceAttachment *terrainSurfaceAnchor `json:"surfaceAttachment,omitempty"`
	// 参数化形状源数据，随预制体一起保存。
	Shape *terrainShape `json:"shape,omitempty"`
	// 可选模型自带的道路接驳平台（随模型姿态变换）。
	RoadHub *terrainRoadHub `json:"roadHub,omitempty"`
}

// 室内升级只记录安装来源和原配陈设指纹，不把用户调整后的构件当作原配。
type terrainInteriorRevision struct {
	// 安装时的大陆建筑包版本。
	BundleHash string `json:"bundleHash"`
	// 原配陈设及其相对安装位的指纹。
	FixtureHash string `json:"fixtureHash"`
}

var (
	validInteriorBundleHash  = regexp.MustCompile(`^[0-9a-fA-F]{8,64}$`)
	validInteriorFixtureHash = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// terrainAssembly 保存一组物件的稳定编辑关系。
type terrainAssembly struct {
	Id        string               `json:"id"`
	Kind      string               `json:"kind"`
	Name      string               `json:"name"`
	Transform terrainTransform     `json:"transform"`
	MemberIds []string             `json:"memberIds"`
	Building  *terrainBuildingMeta `json:"building,omitempty"`
	RoadHubs  []terrainRoadHub     `json:"roadHubs,omitempty"`
	// 旧档和没有自动更新陈设的组合不带此字段。
	InteriorRevision *terrainInteriorRevision `json:"interiorRevision,omitempty"`
}

// terrainPrefabPart 保存相对预制体枢轴的一个部件。
type terrainPrefabPart struct {
	PresetId              string            `json:"presetId"`
	MaterialId            string            `json:"materialId,omitempty"`
	Transform             terrainTransform  `json:"transform"`
	VariantSeed           int64             `json:"variantSeed"`
	SurfaceHostPartIndex  *int              `json:"surfaceHostPartIndex,omitempty"`
	SurfaceLocalTransform *terrainTransform `json:"surfaceLocalTransform,omitempty"`
	// 参数化形状源数据，随预制体一起保存。
	Shape   *terrainShape   `json:"shape,omitempty"`
	RoomId  string          `json:"roomId,omitempty"`
	RoadHub *terrainRoadHub `json:"roadHub,omitempty"`
}

// terrainPrefabVegetationPatch 保存相对具体预制体宿主部件的网格锚点。
type terrainPrefabVegetationPatch struct {
	SurfaceHostPartIndex int                              `json:"surfaceHostPartIndex"`
	CategoryId           string                           `json:"categoryId"`
	PresetId             string                           `json:"presetId"`
	Seed                 int64                            `json:"seed"`
	Instances            []terrainVegetationPatchInstance `json:"instances"`
}

// terrainPrefabVegetationCoverage 保存预制体宿主上的三平面稀疏遮罩。
type terrainPrefabVegetationCoverage struct {
	SurfaceHostPartIndex int                             `json:"surfaceHostPartIndex"`
	CategoryId           string                          `json:"categoryId"`
	Seed                 int64                           `json:"seed"`
	Tiles                []terrainVegetationCoverageTile `json:"tiles"`
}

// terrainPrefab 保存当前星球内可重复放置的用户预制体。
type terrainPrefab struct {
	Id                       string                            `json:"id"`
	Kind                     string                            `json:"kind"`
	Name                     string                            `json:"name"`
	Parts                    []terrainPrefabPart               `json:"parts"`
	VegetationPatches        []terrainPrefabVegetationPatch    `json:"vegetationPatches"`
	VegetationCoverageLayers []terrainPrefabVegetationCoverage `json:"vegetationCoverageLayers"`
}

// 高度场中的稀疏压缩块。
type terrainHeightChunk struct {
	X        int    `json:"x"`
	Z        int    `json:"z"`
	Encoding string `json:"encoding"`
	Code     *int   `json:"code,omitempty"`
	Data     string `json:"data,omitempty"`
}

// 第一版固定参数的高度场。
type terrainHeightField struct {
	Version         int                  `json:"version"`
	Enabled         bool                 `json:"enabled"`
	BaseHeight      float64              `json:"baseHeight"`
	CellSize        float64              `json:"cellSize"`
	SamplesPerChunk int                  `json:"samplesPerChunk"`
	HeightUnit      float64              `json:"heightUnit"`
	ZeroCode        int                  `json:"zeroCode"`
	Chunks          []terrainHeightChunk `json:"chunks"`
	Lakes           []terrainLake        `json:"lakes,omitempty"`
	Rivers          []terrainRiver       `json:"rivers,omitempty"`
}

// terrainVegetationPatchSurface 绑定具体平台或实际命中的组合成员。
type terrainVegetationPatchSurface struct {
	Kind         string `json:"kind"`
	PlatformId   string `json:"platformId,omitempty"`
	HostObjectId string `json:"hostObjectId,omitempty"`
}

// terrainVegetationPatchInstance 是无需独立物件记录的紧凑实例。
type terrainVegetationPatchInstance struct {
	// 补丁内稳定编号，删除其它实例后保持身份。
	Key *int64 `json:"key,omitempty"`
	// 用户编辑后的姿态与可选仿射形变，未编辑实例继续使用原锚点。
	Transform *terrainTransform `json:"transform,omitempty"`
	Matrix    []float64         `json:"matrix,omitempty"`
	// 归属允许显式 null，区别于沿用原补丁宿主。
	PlatformId         json.RawMessage       `json:"platformId,omitempty"`
	SurfaceAttachment  *terrainSurfaceAnchor `json:"surfaceAttachment,omitempty"`
	Kind               string                `json:"kind"`
	LocalXZ            []float64             `json:"localXZ,omitempty"`
	TriangleIndex      *int                  `json:"triangleIndex,omitempty"`
	Barycentric        []float64             `json:"barycentric,omitempty"`
	FallbackLocalPoint []float64             `json:"fallbackLocalPoint,omitempty"`
	TangentRotation    float64               `json:"tangentRotation"`
	NormalOffset       float64               `json:"normalOffset"`
	Scale              []float64             `json:"scale"`
	VariantSeed        int64                 `json:"variantSeed"`
}

// terrainVegetationPatch 按宿主、分类和品种保存紧凑实例。
type terrainVegetationPatch struct {
	// 单调编号保留已删除身份，避免迟到的旧批次命中新植株。
	NextKey    *int64                           `json:"nextKey,omitempty"`
	Id         string                           `json:"id"`
	Kind       string                           `json:"kind"`
	PresetId   string                           `json:"presetId"`
	CategoryId string                           `json:"categoryId"`
	Seed       int64                            `json:"seed"`
	Surface    terrainVegetationPatchSurface    `json:"surface"`
	Instances  []terrainVegetationPatchInstance `json:"instances"`
}

// terrainVegetationCoverageTile 是固定容量 RGBA8 稀疏遮罩块。
type terrainVegetationCoverageTile struct {
	ProjectionAxis string `json:"projectionAxis"`
	// 网格投影朝向；缺省沿用正面。
	ProjectionFacing *int   `json:"projectionFacing,omitempty"`
	TileX            int    `json:"tileX"`
	TileY            int    `json:"tileY"`
	Resolution       int    `json:"resolution"`
	Encoding         string `json:"encoding"`
	Data             string `json:"data"`
}

// terrainVegetationCoverageLayer 保存一个宿主上的一种覆盖材质。
type terrainVegetationCoverageLayer struct {
	Id         string                          `json:"id"`
	Kind       string                          `json:"kind"`
	CategoryId string                          `json:"categoryId"`
	Surface    terrainVegetationPatchSurface   `json:"surface"`
	Seed       int64                           `json:"seed"`
	Projection string                          `json:"projection"`
	Tiles      []terrainVegetationCoverageTile `json:"tiles"`
}

// 当前地形完整发布载荷。
type terrainState struct {
	AddressCounters          *terrainAddressCounters          `json:"addressCounters,omitempty"`
	Platforms                []terrainPlatform                `json:"platforms"`
	Objects                  []terrainObject                  `json:"objects"`
	Assemblies               []terrainAssembly                `json:"assemblies"`
	Prefabs                  []terrainPrefab                  `json:"prefabs"`
	VegetationPatches        []terrainVegetationPatch         `json:"vegetationPatches"`
	VegetationCoverageLayers []terrainVegetationCoverageLayer `json:"vegetationCoverageLayers"`
}

// 公开读取一个星球当前发布的地形。
func GetPublished(planetId int) (*DocumentResponse, error) {
	if planetId <= 0 {
		return nil, bizerr.Parameter("planetId无效")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("planet terrain db not initialized")
	}
	for attempt := 0; attempt < maxGetPublishedMigrateRetries; attempt++ {
		var document terrain_domain.Document
		err := domain.Db.First(&document, "planet_id = ?", planetId).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			hash := sha256.Sum256(emptyState)
			return &DocumentResponse{
				SchemaVersion: currentSchemaVersion,
				Revision:      0,
				UpdatedAt:     time.Unix(0, 0).UTC().Format(time.RFC3339Nano),
				ContentHash:   hex.EncodeToString(hash[:]),
				State:         append(json.RawMessage(nil), emptyState...),
			}, nil
		}
		if err != nil {
			return nil, err
		}
		response := mapDocument(document)
		if response.SchemaVersion == document.SchemaVersion &&
			string(response.State) == document.StateJson {
			return ResponseWithObjects(response)
		}
		result := domain.Db.Model(&terrain_domain.Document{}).
			Where("planet_id = ? AND revision = ? AND content_hash = ?", planetId, document.Revision, document.ContentHash).
			UpdateColumns(map[string]interface{}{
				"schema_version": response.SchemaVersion,
				"state_json":     string(response.State),
				"content_hash":   response.ContentHash,
			})
		if result.Error != nil {
			return nil, fmt.Errorf("clean automatic terrain data: %w", result.Error)
		}
		if result.RowsAffected != 0 {
			return ResponseWithObjects(response)
		}
	}
	return nil, fmt.Errorf("load terrain document: concurrent update retry limit exceeded")
}

// 校验星球真实归属并以乐观锁保存地形；若提交修订落后于服务端且磁盘存在对应历史快照，自动完成三方合并后发布。
func SavePublished(
	planetId int,
	request SaveRequest,
	user *security.JwtUser,
) (*DocumentResponse, error) {
	if planetId <= 0 {
		return nil, bizerr.Parameter("planetId无效")
	}
	if user == nil || user.Id == 0 {
		return nil, bizerr.Unauthorized()
	}
	if request.ExpectedRevision < 0 {
		return nil, bizerr.Parameter("expectedRevision无效")
	}
	if !SupportsSchemaVersion(request.SchemaVersion) {
		return nil, bizerr.Parameter("不支持的地形结构版本")
	}
	if len(request.State) == 0 || len(request.State) > maxStateBytes {
		return nil, bizerr.Parameter("地形状态无效或过大")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("planet terrain db not initialized")
	}
	// 先校验星球归属再执行解压与全量结构校验，避免非主人账号消耗服务端资源。
	if err := planet_service.AssertOwner(domain.Db, planetId, user.Id); err != nil {
		return nil, err
	}
	var saved terrain_domain.Document
	var orphanAssetIDs []string
	for attempt := 0; attempt < maxSavePublishedMergeRetries; attempt++ {
		// 严格解码一次。合并和规范化会改动切片，只有并发冲突重试才重新读取原始请求。
		submitted, packed, err := decodeSubmittedTerrainState(request.State)
		if err != nil {
			return nil, err
		}
		var currentRow terrain_domain.Document
		hasExisting := true
		preErr := domain.Db.Select("planet_id", "revision", "schema_version", "content_hash", "state_json").
			First(&currentRow, "planet_id = ?", planetId).Error
		if errors.Is(preErr, gorm.ErrRecordNotFound) {
			hasExisting = false
		} else if preErr != nil {
			return nil, preErr
		}

		var candidate *terrainState
		if !hasExisting {
			if request.ExpectedRevision != 0 {
				return nil, bizerr.Conflict("地形版本已更新，请重新加载")
			}
			candidate = &submitted
		} else {
			if currentRow.SchemaVersion > currentSchemaVersion {
				return nil, bizerr.Conflict("已存地形格式较新，请更新服务端")
			}
			if request.ExpectedRevision == 0 || request.ExpectedRevision > currentRow.Revision {
				return nil, bizerr.Conflict("地形版本已更新，请重新加载")
			}
			if request.ExpectedRevision == currentRow.Revision {
				if request.SchemaVersion < currentSchemaVersion {
					currentState, err := decodeStoredTerrainState(json.RawMessage(currentRow.StateJson))
					if err != nil {
						return nil, fmt.Errorf("decode previous terrain: %w", err)
					}
					restoreV11Fields(&submitted, currentState)
				}
				candidate = &submitted
			} else {
				baseState, found, err := LoadPublishedSnapshotStateByRevision(planetId, request.ExpectedRevision)
				if err != nil {
					return nil, err
				}
				if !found {
					return nil, bizerr.Conflict("地形版本落后过多，未找到历史基准，请刷新页面同步最新版本")
				}
				currentState, err := decodeStoredTerrainState(json.RawMessage(currentRow.StateJson))
				if err != nil {
					return nil, fmt.Errorf("decode current terrain: %w", err)
				}
				merged := mergeTerrainStates(baseState, currentState, &submitted)
				if request.SchemaVersion < currentSchemaVersion {
					restoreV11Fields(merged, currentState)
				}
				candidate = merged
			}
		}

		normalizedState, expanded, err := prepareTerrainPublication(candidate, packed)
		if err != nil {
			return nil, err
		}
		spatialEntries := spatialAddressesFromState(candidate)
		referencedAssetIDs := ExtractReferencedAssetIDsFromTerrainJSON(expanded)
		var removedPlatformIds map[string]struct{}
		if hasExisting {
			removedPlatformIds, err = findRemovedPlatformIds(json.RawMessage(currentRow.StateJson), candidate.Platforms)
			if err != nil {
				return nil, fmt.Errorf("resolve removed terrain platforms: %w", err)
			}
		}
		hash := sha256.Sum256(normalizedState)
		txErr := domain.Db.Transaction(func(tx *gorm.DB) error {
			if err := planet_service.AssertOwner(tx, planetId, user.Id); err != nil {
				return err
			}

			if err := validateAssetReferences(tx, referencedAssetIDs, user.Id, false, strconv.Itoa(planetId), true, foreignTerrainAssets(candidate)); err != nil {
				return err
			}
			themeContinentSet := map[uint64]struct{}{}
			for _, platform := range candidate.Platforms {
				if platform.Theme == nil || !IsValidContinentID(platform.Theme.Id) {
					continue
				}
				id, err := ParseContinentID(platform.Theme.Id)
				if err != nil {
					return err
				}
				themeContinentSet[id] = struct{}{}
			}
			if len(themeContinentSet) > 0 {
				themeContinentIDs := make([]uint64, 0, len(themeContinentSet))
				for id := range themeContinentSet {
					themeContinentIDs = append(themeContinentIDs, id)
				}
				slices.Sort(themeContinentIDs)
				for _, id := range themeContinentIDs {
					if err := checkContinentReference(tx, id, user.Id, false, strconv.Itoa(planetId), true); err != nil {
						return err
					}
				}
			}

			var current terrain_domain.Document
			findErr := lockTerrainMetadata(tx, planetId, &current).Error
			writer := tx.Session(&gorm.Session{Logger: terrainWriteLogger{tx.Logger}})
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				if hasExisting || request.ExpectedRevision != 0 {
					return bizerr.Conflict("地形版本已更新，请重新加载")
				}
				now := time.Now().UTC()
				saved = terrain_domain.Document{
					PlanetId:      planetId,
					SchemaVersion: currentSchemaVersion,
					Revision:      1,
					StateJson:     string(normalizedState),
					ContentHash:   hex.EncodeToString(hash[:]),
					CreatInfo: domain.CreatInfo{
						CreatedAt: now,
						CreatedBy: user.Id,
					},
					UpdateInfo: domain.UpdateInfo{
						UpdatedAt: now,
						UpdatedBy: user.Id,
					},
				}
				if err := writer.Create(&saved).Error; err != nil {
					return err
				}
				if err := address_service.SyncDomainAddressesTx(
					tx,
					planetId,
					address_domain.SourceDomainTerrain,
					spatialEntries,
					user.Id,
				); err != nil {
					return err
				}
				var refErr error
				orphanAssetIDs, refErr = SyncAssetRefsForTarget(tx, AssetRefTypePlanet, strconv.Itoa(planetId), referencedAssetIDs)
				return refErr
			}
			if findErr != nil {
				return findErr
			}
			if !hasExisting || current.Revision != currentRow.Revision || current.ContentHash != currentRow.ContentHash {
				return errTerrainRevisionChanged
			}
			if current.SchemaVersion > currentSchemaVersion {
				return bizerr.Conflict("已存地形格式较新，请更新服务端")
			}
			current.SchemaVersion = currentSchemaVersion
			current.Revision++
			current.StateJson = string(normalizedState)
			current.ContentHash = hex.EncodeToString(hash[:])
			current.UpdatedAt = time.Now().UTC()
			current.UpdatedBy = user.Id
			if err := writer.Save(&current).Error; err != nil {
				return err
			}
			if err := road_service.RemovePlatformAnchorsTx(
				tx,
				planetId,
				removedPlatformIds,
				user.Id,
			); err != nil {
				return err
			}
			if err := address_service.SyncDomainAddressesTx(
				tx,
				planetId,
				address_domain.SourceDomainTerrain,
				spatialEntries,
				user.Id,
			); err != nil {
				return err
			}
			var refErr error
			orphanAssetIDs, refErr = SyncAssetRefsForTarget(tx, AssetRefTypePlanet, strconv.Itoa(planetId), referencedAssetIDs)
			if refErr != nil {
				return refErr
			}
			saved = current
			return nil
		})
		if errors.Is(txErr, errTerrainRevisionChanged) {
			continue
		}
		if txErr != nil {
			return nil, txErr
		}
		InvalidateContinentReferenceCache(0)
		EnqueueDelayedAssetGC(orphanAssetIDs, DefaultContinentAssetGCGrace)
		response, err := publishedTerrainResponse(saved, expanded, packed)
		if err != nil {
			return nil, err
		}
		// 发布成功后立即原子落盘预压缩快照并清理超限旧版本；快照写入失败不影响数据库发布成功，后续公开读取可自愈。
		_ = WritePublishedSnapshot(planetId, response)
		return response, nil
	}
	return nil, bizerr.Conflict("地形正在并发保存，请稍后重试")
}

// 锁内只复核版本和摘要，保留创建信息。大字段已在锁外读取，写入时会被完整替换。
func lockTerrainMetadata(tx *gorm.DB, planetId int, current *terrain_domain.Document) *gorm.DB {
	return tx.Omit("state_json").Clauses(clause.Locking{Strength: "UPDATE"}).
		First(current, "planet_id = ?", planetId)
}

// 仅地形大字段写入保留 SQL 占位符，避免把数 MB 的文档展开写入日志。耗时和错误照常上报。
type terrainWriteLogger struct{ logger.Interface }

func (terrainWriteLogger) ParamsFilter(_ context.Context, sql string, _ ...interface{}) (string, []interface{}) {
	return sql, nil
}

// 同一发布版本已有完整物件。只有映射时发生历史迁移才需要从新内容重新展开。
func publishedTerrainResponse(saved terrain_domain.Document, expanded json.RawMessage, packed bool) (*DocumentResponse, error) {
	response := mapDocument(saved)
	if !packed {
		return response, nil
	}
	if response.ContentHash != saved.ContentHash {
		return ResponseWithObjects(response)
	}
	response.State, _ = migrateRetiredTerrainBuildings(expanded)
	return response, nil
}

// findRemovedPlatformIds 旧文档只读平台标识，新平台直接来自已校验的发布态。
func findRemovedPlatformIds(
	currentState json.RawMessage,
	next []terrainPlatform,
) (map[string]struct{}, error) {
	var current struct {
		Platforms []struct {
			Id string `json:"id"`
		} `json:"platforms"`
	}
	if err := json.Unmarshal(currentState, &current); err != nil {
		return nil, err
	}
	nextIds := make(map[string]struct{}, len(next))
	for _, platform := range next {
		nextIds[platform.Id] = struct{}{}
	}
	removedIds := make(map[string]struct{})
	for _, platform := range current.Platforms {
		if _, exists := nextIds[platform.Id]; !exists {
			removedIds[platform.Id] = struct{}{}
		}
	}
	return removedIds, nil
}

// 校验完整结构、有限姿态、预设白名单与记录上限。
func validateState(state json.RawMessage) (json.RawMessage, error) {
	return validateStateWithBase(state, nil)
}

// decodeSubmittedTerrainState 严格解析客户端提交的地形状态并检测未知字段位置。
func decodeSubmittedTerrainState(state json.RawMessage) (terrainState, bool, error) {
	if len(state) == 0 || len(state) > maxStateBytes || !json.Valid(state) {
		return terrainState{}, false, bizerr.Parameter("地形状态无效或过大")
	}
	expanded, packed, expandErr := expandTerrainObjectBlock(state)
	if expandErr != nil {
		return terrainState{}, false, bizerr.Parameter("地形物件数据无效：" + expandErr.Error())
	}
	state = expanded
	var envelope terrainState
	decoder := json.NewDecoder(bytes.NewReader(state))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		message := fmt.Sprintf("地形状态结构无效：%v", err)
		if strings.HasPrefix(err.Error(), "json: unknown field ") {
			paths, pathErr := unknownTerrainStateFields(state)
			if pathErr != nil {
				return terrainState{}, false, bizerr.Parameter(fmt.Sprintf("地形状态结构无效：%v", pathErr))
			}
			if len(paths) > 0 {
				message += " · 未知字段位置：" + strings.Join(paths, "、")
			}
		}
		return terrainState{}, false, bizerr.Parameter(message)
	}
	if err := ensureJsonEnd(decoder); err != nil {
		return terrainState{}, false, bizerr.Parameter("地形状态必须是对象")
	}
	if envelope.Platforms == nil || envelope.Objects == nil {
		return terrainState{}, false, bizerr.Parameter("地形状态必须包含platforms和objects")
	}
	ensureTerrainStateSlices(&envelope)
	return envelope, packed, nil
}

// 先严格解析客户端数据，合并后再统一校验所有字段、引用与容量限制。
func validateStateWithBase(state json.RawMessage, base *terrainState) (json.RawMessage, error) {
	envelope, packed, err := decodeSubmittedTerrainState(state)
	if err != nil {
		return nil, err
	}
	if base != nil {
		restoreV11Fields(&envelope, base)
	}
	return validateDecodedTerrainState(&envelope, packed)
}

// 仅需要持久化结果的校验调用方。
func validateDecodedTerrainState(envelope *terrainState, packed bool) (json.RawMessage, error) {
	stored, _, err := prepareTerrainPublication(envelope, packed)
	return stored, err
}

// 发布只规范化一次。压缩版用于持久化和摘要，展开版用于接口和历史快照。
func prepareTerrainPublication(envelope *terrainState, packed bool) (stored, expanded json.RawMessage, err error) {
	expanded, err = normalizeTerrainState(envelope)
	if err != nil {
		return nil, nil, err
	}
	if packed {
		stored, err = packValidatedTerrainObjects(expanded)
		return stored, expanded, err
	}
	if len(expanded) > maxStateBytes {
		return nil, nil, bizerr.Parameter("地形状态过大")
	}
	return expanded, expanded, nil
}

// normalizeTerrainState 对已完成解析或三方合并的地形状态执行全量业务校验和规范化。
func normalizeTerrainState(envelope *terrainState) (json.RawMessage, error) {
	ensureTerrainStateSlices(envelope)
	if len(envelope.Platforms) > maxPlatforms {
		return nil, bizerr.Parameter("地形平面数量超过上限")
	}
	if len(envelope.Objects) > maxTotalObjects {
		return nil, bizerr.Parameter("地形物件总数超过安全上限")
	}
	if len(envelope.Assemblies) > maxAssemblies {
		return nil, bizerr.Parameter("地形组合体数量超过上限")
	}
	if len(envelope.Prefabs) > maxPrefabs {
		return nil, bizerr.Parameter("地形预制体数量超过上限")
	}
	if len(envelope.VegetationPatches) > maxVegetationPatches {
		return nil, bizerr.Parameter("植被批次数量超过上限")
	}
	if len(envelope.VegetationCoverageLayers) > maxVegetationCoverageLayers {
		return nil, bizerr.Parameter("植被覆盖层数量超过上限")
	}

	usedIds := make(map[string]struct{}, len(envelope.Platforms)+len(envelope.Objects)+len(envelope.Assemblies)+len(envelope.Prefabs)+len(envelope.VegetationPatches)+len(envelope.VegetationCoverageLayers))
	platformIds := make(map[string]struct{}, len(envelope.Platforms))
	objectIds := make(map[string]struct{}, len(envelope.Objects))
	objectRigById := make(map[string]*terrainShapeRig)
	shapeBudget := &terrainShapeBudget{}
	if err := validateSpatialAddressCounters(envelope.AddressCounters); err != nil {
		return nil, err
	}
	usedContinentCodes := make(map[string]struct{}, len(envelope.Platforms))
	totalHeightChunks := 0
	totalRoadTunnelSections := 0
	for platformIndex := range envelope.Platforms {
		platform := &envelope.Platforms[platformIndex]
		if platform.Kind != "platform" {
			return nil, bizerr.Parameter("地形平台kind无效")
		}
		if err := validateContinentAddress(platform, usedContinentCodes); err != nil {
			return nil, err
		}
		platform.MaterialId = normalizeSurfaceMaterialID(platform.MaterialId)
		if !IsAllowedSurfaceMaterialID(platform.MaterialId) {
			return nil, bizerr.Parameter("地形平台材质无效")
		}
		if err := validateTerrainRecordId(platform.Id, usedIds); err != nil {
			return nil, err
		}
		if !validTerrainTransform(platform.Transform) {
			return nil, bizerr.Parameter("地形平台变换无效")
		}
		if err := validateTerrainPlatformTheme(platform.Theme); err != nil {
			return nil, err
		}
		if err := validateTerrainSurfaceBlend(platform.SurfaceBlend); err != nil {
			return nil, err
		}
		totalHeightChunks += len(platform.HeightField.Chunks)
		if totalHeightChunks > maxTotalHeightChunks {
			return nil, bizerr.Parameter("地形高度块总数超过上限")
		}
		if err := validateTerrainHeightField(platform.HeightField); err != nil {
			return nil, err
		}
		for _, mountain := range platform.Mountains {
			if mountain.Brush != nil {
				totalHeightChunks += len(mountain.Brush.Chunks)
				if totalHeightChunks > maxTotalHeightChunks {
					return nil, bizerr.Parameter("地形高度块总数超过上限")
				}
			}
		}
		if err := validateTerrainMountains(platform.Mountains); err != nil {
			return nil, err
		}
		for i := range platform.HeightField.Lakes {
			platform.HeightField.Lakes[i].LegacyShoreRanges = nil
		}
		for i := range platform.Mountains {
			platform.Mountains[i].LegacyFootprintRanges = nil
		}
		for _, tunnel := range platform.RoadTunnels {
			totalRoadTunnelSections += len(tunnel.Sections)
			if totalRoadTunnelSections > maxTotalRoadTunnelSections {
				return nil, bizerr.Parameter("道路山洞截面总数超过上限")
			}
		}
		if err := validateTerrainRoadTunnels(platform.RoadTunnels); err != nil {
			return nil, err
		}
		if err := validateFence(platform.Fence); err != nil {
			return nil, err
		}
		if err := validateTerrainPlatformNpcPlacements(platform.NpcPlacements); err != nil {
			return nil, err
		}
		platformIds[platform.Id] = struct{}{}
	}
	for objectIndex := range envelope.Objects {
		object := &envelope.Objects[objectIndex]
		if object.Kind != "object" {
			return nil, bizerr.Parameter("地形物件kind无效")
		}
		object.PresetId = normalizeObjectPresetID(object.PresetId)
		if !IsAllowedObjectPresetID(object.PresetId) {
			return nil, bizerr.Parameter("地形物件预设无效")
		}
		if object.MaterialId != "" {
			object.MaterialId = normalizeSurfaceMaterialID(object.MaterialId)
			if !IsAllowedSurfaceMaterialID(object.MaterialId) {
				return nil, bizerr.Parameter("地形物件纹理无效")
			}
		}
		if object.VariantSeed < 0 || object.VariantSeed > maxTerrainVariantSeed {
			return nil, bizerr.Parameter("地形物件variantSeed无效")
		}
		if object.PlatformId != "" {
			if _, exists := platformIds[object.PlatformId]; !exists {
				return nil, bizerr.Parameter("地形物件所属平台无效")
			}
		}
		if object.RoomId != "" && (object.RoomId == "outside" || !roomIDPattern.MatchString(object.RoomId)) {
			return nil, bizerr.Parameter("地形物件所属房间名称无效")
		}
		if err := validateTerrainRecordId(object.Id, usedIds); err != nil {
			return nil, err
		}
		if !validTerrainTransform(object.Transform) {
			return nil, bizerr.Parameter("地形物件变换无效")
		}
		if err := validateTerrainShapeWithBudget(object.PresetId, object.Shape, shapeBudget); err != nil {
			return nil, err
		}
		if err := validateTerrainRoadHub(object.RoadHub); err != nil {
			return nil, err
		}
		if object.Shape != nil && object.Shape.Rig != nil {
			objectRigById[object.Id] = object.Shape.Rig
		}
		objectIds[object.Id] = struct{}{}
	}
	objectPresetById := make(map[string]string, len(envelope.Objects))
	for _, object := range envelope.Objects {
		objectPresetById[object.Id] = object.PresetId
	}
	vegetationInstances := 0
	for _, patch := range envelope.VegetationPatches {
		if err := validateTerrainVegetationPatch(patch, usedIds, platformIds, objectIds, objectPresetById); err != nil {
			return nil, err
		}
		vegetationInstances += len(patch.Instances)
		if vegetationInstances > maxVegetationInstances {
			return nil, bizerr.Parameter("植被实例总数超过上限")
		}
	}
	for _, object := range envelope.Objects {
		if err := validateTerrainSurfaceAnchor(object.Id, object.SurfaceAttachment, objectIds, objectPresetById); err != nil {
			return nil, err
		}
	}
	attachmentObjects := append([]terrainObject(nil), envelope.Objects...)
	for _, patch := range envelope.VegetationPatches {
		for index, instance := range patch.Instances {
			anchor := instance.SurfaceAttachment
			if instance.Transform == nil && patch.Surface.Kind == "object" {
				anchor = &terrainSurfaceAnchor{HostObjectId: patch.Surface.HostObjectId}
			}
			attachmentObjects = append(attachmentObjects, terrainObject{Id: fmt.Sprintf("%s#%d", patch.Id, terrainVegetationKey(instance, index)), SurfaceAttachment: anchor})
		}
	}
	if err := validateTerrainSurfaceAttachmentCycles(attachmentObjects); err != nil {
		return nil, err
	}
	groupedObjectIds := make(map[string]struct{})
	usedBuildingCodes := make(map[string]struct{}, len(envelope.Assemblies))
	usedRoomUids := make(map[string]struct{})
	for assemblyIndex := range envelope.Assemblies {
		assembly := &envelope.Assemblies[assemblyIndex]
		if assembly.Kind != "assembly" {
			return nil, bizerr.Parameter("地形组合体kind无效")
		}
		if err := validateTerrainRecordId(assembly.Id, usedIds); err != nil {
			return nil, err
		}
		if strings.TrimSpace(assembly.Name) == "" || utf8.RuneCountInString(assembly.Name) > 80 || hasDisallowedControlOrBidi(assembly.Name) {
			return nil, bizerr.Parameter("地形组合体名称无效")
		}
		if !validTerrainTransform(assembly.Transform) {
			return nil, bizerr.Parameter("地形组合体变换无效")
		}
		if version := assembly.InteriorRevision; version != nil &&
			(!validInteriorBundleHash.MatchString(version.BundleHash) || !validInteriorFixtureHash.MatchString(version.FixtureHash)) {
			return nil, bizerr.Parameter("地形组合体室内版本无效")
		}
		if len(assembly.MemberIds) < 2 || len(assembly.MemberIds) > maxAssemblyMembers {
			return nil, bizerr.Parameter("地形组合体成员数量无效")
		}
		assemblyMemberIds := make(map[string]struct{}, len(assembly.MemberIds))
		var assemblyRigs []*terrainShapeRig
		for _, memberId := range assembly.MemberIds {
			if _, exists := objectIds[memberId]; !exists {
				return nil, bizerr.Parameter("地形组合体成员不存在")
			}
			if _, exists := assemblyMemberIds[memberId]; exists {
				return nil, bizerr.Parameter("地形组合体成员重复")
			}
			if _, exists := groupedObjectIds[memberId]; exists {
				return nil, bizerr.Parameter("地形物件不能属于多个组合体")
			}
			assemblyMemberIds[memberId] = struct{}{}
			groupedObjectIds[memberId] = struct{}{}
			if rig := objectRigById[memberId]; rig != nil {
				assemblyRigs = append(assemblyRigs, rig)
			}
		}
		if err := validateShapeRigHierarchy(assemblyRigs); err != nil {
			return nil, err
		}
		if err := validateAssemblyBuilding(assembly.Name, assembly.Building, platformIds, usedBuildingCodes, usedRoomUids); err != nil {
			return nil, err
		}
		if err := validateTerrainRoadHubList(assembly.RoadHubs); err != nil {
			return nil, err
		}
	}
	if err := validateTerrainObjectBudgets(envelope.Objects, envelope.Assemblies); err != nil {
		return nil, err
	}
	totalPrefabVegetationPatches := 0
	totalPrefabVegetationInstances := 0
	totalPrefabCoverageLayers := 0
	totalPrefabCoverageTiles := 0
	for prefabIndex := range envelope.Prefabs {
		prefab := &envelope.Prefabs[prefabIndex]
		if prefab.Kind != "prefab" {
			return nil, bizerr.Parameter("地形预制体kind无效")
		}
		if err := validateTerrainRecordId(prefab.Id, usedIds); err != nil {
			return nil, err
		}
		if strings.TrimSpace(prefab.Name) == "" || utf8.RuneCountInString(prefab.Name) > 80 || hasDisallowedControlOrBidi(prefab.Name) {
			return nil, bizerr.Parameter("地形预制体名称无效")
		}
		if len(prefab.Parts) == 0 || len(prefab.Parts) > maxPrefabParts {
			return nil, bizerr.Parameter("地形预制体部件数量无效")
		}
		var prefabRigs []*terrainShapeRig
		for partIndex := range prefab.Parts {
			part := &prefab.Parts[partIndex]
			if err := validateTerrainPrefabPart(partIndex, part, len(prefab.Parts), prefab.Parts, shapeBudget); err != nil {
				return nil, err
			}
			if part.Shape != nil && part.Shape.Rig != nil {
				prefabRigs = append(prefabRigs, part.Shape.Rig)
			}
		}
		if err := validateTerrainPrefabPartCycles(prefab.Parts); err != nil {
			return nil, err
		}
		if err := validateShapeRigHierarchy(prefabRigs); err != nil {
			return nil, err
		}
		if prefab.VegetationPatches == nil {
			prefab.VegetationPatches = []terrainPrefabVegetationPatch{}
		}
		if prefab.VegetationCoverageLayers == nil {
			prefab.VegetationCoverageLayers = []terrainPrefabVegetationCoverage{}
		}
		totalPrefabVegetationPatches += len(prefab.VegetationPatches)
		totalPrefabCoverageLayers += len(prefab.VegetationCoverageLayers)
		if len(prefab.VegetationPatches) > maxVegetationPatches ||
			len(prefab.VegetationCoverageLayers) > maxVegetationCoverageLayers ||
			totalPrefabVegetationPatches > maxVegetationPatches ||
			totalPrefabCoverageLayers > maxVegetationCoverageLayers {
			return nil, bizerr.Parameter("地形预制体植被记录超过上限")
		}
		prefabInstanceCount := 0
		for _, patch := range prefab.VegetationPatches {
			if err := validateTerrainPrefabVegetationPatch(patch, prefab.Parts); err != nil {
				return nil, err
			}
			prefabInstanceCount += len(patch.Instances)
			totalPrefabVegetationInstances += len(patch.Instances)
			if prefabInstanceCount > maxVegetationInstances || totalPrefabVegetationInstances > maxVegetationInstances {
				return nil, bizerr.Parameter("地形预制体植被实例超过上限")
			}
		}
		prefabTileCount := 0
		for _, layer := range prefab.VegetationCoverageLayers {
			if err := validateTerrainPrefabVegetationCoverage(layer, prefab.Parts); err != nil {
				return nil, err
			}
			prefabTileCount += len(layer.Tiles)
			totalPrefabCoverageTiles += len(layer.Tiles)
			if prefabTileCount > maxVegetationCoverageTiles || totalPrefabCoverageTiles > maxVegetationCoverageTiles {
				return nil, bizerr.Parameter("地形预制体覆盖块超过上限")
			}
		}
	}
	coverageTiles := 0
	for _, layer := range envelope.VegetationCoverageLayers {
		if err := validateTerrainVegetationCoverageLayer(layer, usedIds, platformIds, objectIds, objectPresetById); err != nil {
			return nil, err
		}
		coverageTiles += len(layer.Tiles)
		if coverageTiles > maxVegetationCoverageTiles {
			return nil, bizerr.Parameter("植被覆盖块总数超过上限")
		}
	}
	normalized, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("marshal terrain state: %w", err)
	}
	return normalized, nil
}

// validateTerrainPrefabPart 校验预制体内部的可实例化部件。
func validateTerrainPrefabPart(partIndex int, part *terrainPrefabPart, partCount int, parts []terrainPrefabPart, budget *terrainShapeBudget) error {
	part.PresetId = normalizeObjectPresetID(part.PresetId)
	if !IsAllowedObjectPresetID(part.PresetId) {
		return bizerr.Parameter("地形预制体部件预设无效")
	}
	if part.MaterialId != "" {
		part.MaterialId = normalizeSurfaceMaterialID(part.MaterialId)
		if !IsAllowedSurfaceMaterialID(part.MaterialId) {
			return bizerr.Parameter("地形预制体部件纹理无效")
		}
	}
	if part.VariantSeed < 0 || part.VariantSeed > maxTerrainVariantSeed {
		return bizerr.Parameter("地形预制体部件variantSeed无效")
	}
	if !validTerrainTransform(part.Transform) {
		return bizerr.Parameter("地形预制体部件变换无效")
	}
	if err := validateTerrainShapeWithBudget(part.PresetId, part.Shape, budget); err != nil {
		return err
	}
	if err := validateTerrainRoadHub(part.RoadHub); err != nil {
		return err
	}
	if part.RoomId != "" && (part.RoomId == "outside" || !roomIDPattern.MatchString(part.RoomId)) {
		return bizerr.Parameter("地形预制体部件所属房间名称无效")
	}
	if (part.SurfaceHostPartIndex == nil) != (part.SurfaceLocalTransform == nil) {
		return bizerr.Parameter("地形预制体贴附字段不完整")
	}
	if part.SurfaceHostPartIndex != nil {
		if *part.SurfaceHostPartIndex < 0 || *part.SurfaceHostPartIndex >= partCount ||
			*part.SurfaceHostPartIndex >= len(parts) || *part.SurfaceHostPartIndex == partIndex {
			return bizerr.Parameter("地形预制体贴附宿主无效")
		}
		if _, isPlant := terrainPlantPresetIds[parts[*part.SurfaceHostPartIndex].PresetId]; isPlant && !validTerrainPlantAttachment(part.PresetId, parts[*part.SurfaceHostPartIndex].PresetId) {
			return bizerr.Parameter("植物不能承载预制体贴附")
		}
		if !validTerrainTransform(*part.SurfaceLocalTransform) {
			return bizerr.Parameter("地形预制体局部贴附变换无效")
		}
	}
	return nil
}

// validateTerrainPrefabPartCycles 防止预制体内部部件贴附形成环。
func validateTerrainPrefabPartCycles(parts []terrainPrefabPart) error {
	state := make([]uint8, len(parts))
	path := make([]int, 0, 16)
	for start := range parts {
		if state[start] == 2 || parts[start].SurfaceHostPartIndex == nil {
			continue
		}
		path = path[:0]
		for current := start; current >= 0; {
			if state[current] == 1 {
				return bizerr.Parameter("地形预制体贴附不能形成循环")
			}
			if state[current] == 2 {
				break
			}
			state[current] = 1
			path = append(path, current)
			if parts[current].SurfaceHostPartIndex == nil {
				break
			}
			current = *parts[current].SurfaceHostPartIndex
		}
		for _, index := range path {
			state[index] = 2
		}
	}
	return nil
}

// validateTerrainPrefabVegetationPatch 校验预制体内部的精确网格锚点。
func validateTerrainPrefabVegetationPatch(
	patch terrainPrefabVegetationPatch,
	parts []terrainPrefabPart,
) error {
	if patch.SurfaceHostPartIndex < 0 || patch.SurfaceHostPartIndex >= len(parts) {
		return bizerr.Parameter("地形预制体植被宿主无效")
	}
	if _, isPlant := terrainPlantPresetIds[parts[patch.SurfaceHostPartIndex].PresetId]; isPlant && !validTerrainCanopyHost(patch.CategoryId, parts[patch.SurfaceHostPartIndex].PresetId) {
		return bizerr.Parameter("植物不能承载预制体笔刷植被")
	}
	presets, exists := terrainVegetationCategoryPresetIds[patch.CategoryId]
	if !exists {
		return bizerr.Parameter("地形预制体植被分类无效")
	}
	if _, exists := presets[patch.PresetId]; !exists {
		return bizerr.Parameter("地形预制体植被品种不属于分类")
	}
	if patch.Seed < 0 || patch.Seed > maxTerrainVariantSeed ||
		len(patch.Instances) == 0 || len(patch.Instances) > maxVegetationInstancesPerPatch {
		return bizerr.Parameter("地形预制体植被种子或数量无效")
	}
	if err := validateTerrainVegetationKeys(patch.Instances); err != nil {
		return err
	}
	for _, instance := range patch.Instances {
		if err := validateTerrainVegetationEdit(instance); err != nil {
			return err
		}
		if instance.Kind != "mesh" || len(instance.LocalXZ) != 0 ||
			instance.TriangleIndex == nil || *instance.TriangleIndex < 0 ||
			*instance.TriangleIndex > 100_000_000 ||
			!validTerrainBarycentric(instance.Barycentric) ||
			!validTerrainVector(instance.FallbackLocalPoint, false, maxTransformComponent) ||
			!validFinite(instance.TangentRotation, maxTransformComponent) ||
			!validFinite(instance.NormalOffset, 1) ||
			!validTerrainVector(instance.Scale, true, maxScaleComponent) ||
			instance.VariantSeed < 0 || instance.VariantSeed > maxTerrainVariantSeed {
			return bizerr.Parameter("地形预制体网格植被实例无效")
		}
	}
	return nil
}

// validateTerrainPrefabVegetationCoverage 校验预制体内部三平面遮罩。
func validateTerrainPrefabVegetationCoverage(
	layer terrainPrefabVegetationCoverage,
	parts []terrainPrefabPart,
) error {
	if layer.SurfaceHostPartIndex < 0 || layer.SurfaceHostPartIndex >= len(parts) {
		return bizerr.Parameter("地形预制体覆盖宿主无效")
	}
	if _, isPlant := terrainPlantPresetIds[parts[layer.SurfaceHostPartIndex].PresetId]; isPlant {
		return bizerr.Parameter("植物不能承载预制体覆盖")
	}
	if !validTerrainCoverageCategory(layer.CategoryId) {
		return bizerr.Parameter("地形预制体覆盖分类无效")
	}
	if layer.Seed < 0 || layer.Seed > maxTerrainVariantSeed || len(layer.Tiles) == 0 {
		return bizerr.Parameter("地形预制体覆盖种子或块无效")
	}
	usedTiles := make(map[string]struct{}, len(layer.Tiles))
	for _, tile := range layer.Tiles {
		if tile.Encoding != "predict-rle-base64" ||
			(tile.ProjectionFacing != nil && *tile.ProjectionFacing != -1 && *tile.ProjectionFacing != 1) ||
			(tile.Resolution != 128 && tile.Resolution != 256) ||
			tile.TileX < -32768 || tile.TileX > 32768 || tile.TileY < -32768 || tile.TileY > 32768 ||
			(tile.ProjectionAxis != "xz" && tile.ProjectionAxis != "xy" && tile.ProjectionAxis != "yz") {
			return bizerr.Parameter("地形预制体覆盖块参数无效")
		}
		key := terrainCoverageTileKey(tile)
		if _, exists := usedTiles[key]; exists {
			return bizerr.Parameter("地形预制体覆盖块重复")
		}
		usedTiles[key] = struct{}{}
		hasCoverage, err := validateTerrainVegetationCoverageData(
			tile.Data,
			tile.Resolution*tile.Resolution*4,
		)
		if err != nil {
			return err
		}
		if !hasCoverage {
			return bizerr.Parameter("地形预制体覆盖块不能空白")
		}
	}
	return nil
}

// validateTerrainSurfaceAnchor 校验简单挂点或稳定三角形锚点。
func validateTerrainSurfaceAnchor(
	ownerId string,
	anchor *terrainSurfaceAnchor,
	objectIds map[string]struct{},
	objectPresetById map[string]string,
) error {
	if anchor == nil {
		return nil
	}
	if anchor.HostObjectId == ownerId {
		return bizerr.Parameter("地形贴附不能引用自身")
	}
	if _, exists := objectIds[anchor.HostObjectId]; !exists {
		return bizerr.Parameter("地形贴附宿主不存在")
	}
	if _, isPlant := terrainPlantPresetIds[objectPresetById[anchor.HostObjectId]]; isPlant && !validTerrainPlantAttachment(objectPresetById[ownerId], objectPresetById[anchor.HostObjectId]) {
		return bizerr.Parameter("植物不能承载植被")
	}
	switch anchor.Kind {
	case "simple":
		if anchor.LocalTransform == nil || !validTerrainTransform(*anchor.LocalTransform) ||
			anchor.TriangleIndex != nil || len(anchor.Barycentric) != 0 ||
			len(anchor.FallbackLocalPoint) != 0 || anchor.TangentRotation != nil ||
			anchor.NormalOffset != nil {
			return bizerr.Parameter("简单地形贴附无效")
		}
	case "mesh":
		if anchor.LocalTransform != nil || anchor.TriangleIndex == nil ||
			*anchor.TriangleIndex < 0 || *anchor.TriangleIndex > 100_000_000 ||
			!validTerrainBarycentric(anchor.Barycentric) ||
			!validTerrainVector(anchor.FallbackLocalPoint, false, maxTransformComponent) ||
			anchor.TangentRotation == nil || !validFinite(*anchor.TangentRotation, maxTransformComponent) ||
			anchor.NormalOffset == nil || !validFinite(*anchor.NormalOffset, 1) {
			return bizerr.Parameter("精确地形贴附无效")
		}
	default:
		return bizerr.Parameter("地形贴附类型无效")
	}
	return nil
}

// validateTerrainSurfaceAttachmentCycles 使用三色标记在线性时间内防止简单贴附和精确贴附形成环。
func validateTerrainSurfaceAttachmentCycles(objects []terrainObject) error {
	hostByChild := make(map[string]string)
	for _, object := range objects {
		if object.SurfaceAttachment != nil {
			hostByChild[object.Id] = object.SurfaceAttachment.HostObjectId
		}
	}
	state := make(map[string]uint8, len(hostByChild))
	path := make([]string, 0, 16)
	for childId := range hostByChild {
		if state[childId] == 2 {
			continue
		}
		path = path[:0]
		for current := childId; current != ""; current = hostByChild[current] {
			if state[current] == 1 {
				return bizerr.Parameter("地形贴附不能形成循环")
			}
			if state[current] == 2 {
				break
			}
			state[current] = 1
			path = append(path, current)
		}
		for _, node := range path {
			state[node] = 2
		}
	}
	return nil
}

// validateTerrainVegetationSurface 校验 patch/coverage 的稳定宿主引用。
func validateTerrainVegetationSurface(
	surface terrainVegetationPatchSurface,
	platformIds map[string]struct{},
	objectIds map[string]struct{},
	objectPresetById map[string]string,
	categoryID string,
	allowDetached bool,
) error {
	switch surface.Kind {
	case "terrain":
		if surface.HostObjectId != "" {
			return bizerr.Parameter("植被地形宿主字段无效")
		}
		if _, exists := platformIds[surface.PlatformId]; !exists && !allowDetached {
			return bizerr.Parameter("植被地形宿主不存在")
		}
	case "object":
		if surface.PlatformId != "" || surface.HostObjectId == "" {
			return bizerr.Parameter("植被物件宿主字段无效")
		}
		if _, exists := objectIds[surface.HostObjectId]; !exists && !allowDetached {
			return bizerr.Parameter("植被物件宿主不存在")
		}
		if _, isPlant := terrainPlantPresetIds[objectPresetById[surface.HostObjectId]]; isPlant && !validTerrainCanopyHost(categoryID, objectPresetById[surface.HostObjectId]) {
			return bizerr.Parameter("植物不能承载笔刷植被")
		}
	default:
		return bizerr.Parameter("植被宿主类型无效")
	}
	return nil
}

// terrainVegetationKey 不改写缺少编号的旧实例，编辑后再显式保存稳定编号。
func terrainVegetationKey(instance terrainVegetationPatchInstance, index int) int64 {
	if instance.Key != nil {
		return *instance.Key
	}
	return int64(index)
}

// validateTerrainVegetationKeys 校验稳定编号，旧实例沿用原始槽号且不扩张存档。
func validateTerrainVegetationKeys(instances []terrainVegetationPatchInstance) error {
	used := make(map[int64]struct{}, len(instances))
	for index := range instances {
		key := terrainVegetationKey(instances[index], index)
		if key < 0 || key > 9_007_199_254_740_991 {
			return bizerr.Parameter("植被实例编号无效")
		}
		if _, exists := used[key]; exists {
			return bizerr.Parameter("植被实例编号重复")
		}
		used[key] = struct{}{}
	}
	return nil
}

// validateTerrainVegetationEdit 校验自由编辑姿态和保留真实形变的可选矩阵。
func validateTerrainVegetationEdit(instance terrainVegetationPatchInstance) error {
	if instance.Transform == nil {
		if len(instance.Matrix) != 0 || len(instance.PlatformId) != 0 || instance.SurfaceAttachment != nil {
			return bizerr.Parameter("植被编辑字段缺少姿态")
		}
		return nil
	}
	if !validTerrainTransform(*instance.Transform) {
		return bizerr.Parameter("植被编辑姿态无效")
	}
	if len(instance.Matrix) == 0 {
		return nil
	}
	if len(instance.Matrix) != 16 || instance.Matrix[3] != 0 || instance.Matrix[7] != 0 || instance.Matrix[11] != 0 || instance.Matrix[15] != 1 {
		return bizerr.Parameter("植被仿射矩阵无效")
	}
	for _, value := range instance.Matrix {
		if !validFinite(value, maxTransformComponent) {
			return bizerr.Parameter("植被仿射矩阵超出范围")
		}
	}
	return nil
}

// validateTerrainVegetationPatch 校验分类归属、实例类型和容量。
func validateTerrainVegetationPatch(
	patch terrainVegetationPatch,
	usedIds map[string]struct{},
	platformIds map[string]struct{},
	objectIds map[string]struct{},
	objectPresetById map[string]string,
) error {
	if patch.Kind != "vegetation-patch" {
		return bizerr.Parameter("植被批次kind无效")
	}
	if err := validateTerrainRecordId(patch.Id, usedIds); err != nil {
		return err
	}
	presets, categoryExists := terrainVegetationCategoryPresetIds[patch.CategoryId]
	if !categoryExists {
		return bizerr.Parameter("植被批次分类无效")
	}
	if _, exists := presets[patch.PresetId]; !exists {
		return bizerr.Parameter("植被批次品种不属于分类")
	}
	if patch.Seed < 0 || patch.Seed > maxTerrainVariantSeed ||
		len(patch.Instances) == 0 || len(patch.Instances) > maxVegetationInstancesPerPatch {
		return bizerr.Parameter("植被批次种子或数量无效")
	}
	if patch.NextKey != nil && (*patch.NextKey < 0 || *patch.NextKey > 9_007_199_254_740_991) {
		return bizerr.Parameter("植被编号游标无效")
	}
	detached := true
	for _, instance := range patch.Instances {
		detached = detached && instance.Transform != nil
	}
	if err := validateTerrainVegetationSurface(patch.Surface, platformIds, objectIds, objectPresetById, patch.CategoryId, detached); err != nil {
		return err
	}
	expectedKind := "mesh"
	if patch.Surface.Kind == "terrain" {
		expectedKind = "terrain"
	}
	if err := validateTerrainVegetationKeys(patch.Instances); err != nil {
		return err
	}
	for index, instance := range patch.Instances {
		if patch.NextKey != nil && terrainVegetationKey(instance, index) >= *patch.NextKey {
			return bizerr.Parameter("植被编号游标未超过现有实例")
		}
		if err := validateTerrainVegetationEdit(instance); err != nil {
			return err
		}
		if trimmedPlatformId := bytes.TrimSpace(instance.PlatformId); len(trimmedPlatformId) > 0 && string(trimmedPlatformId) != "null" {
			var platformId string
			if err := json.Unmarshal(trimmedPlatformId, &platformId); err != nil {
				return bizerr.Parameter("植被实例平台无效")
			}
			if _, exists := platformIds[platformId]; !exists {
				return bizerr.Parameter("植被实例平台不存在")
			}
		}

		if instance.Kind != expectedKind ||
			!validFinite(instance.TangentRotation, maxTransformComponent) ||
			!validFinite(instance.NormalOffset, 1) ||
			!validTerrainVector(instance.Scale, true, maxScaleComponent) ||
			instance.VariantSeed < 0 || instance.VariantSeed > maxTerrainVariantSeed {
			return bizerr.Parameter("植被实例公共字段无效")
		}
		if expectedKind == "terrain" {
			if len(instance.LocalXZ) != 2 || !validFinite(instance.LocalXZ[0], maxTransformComponent) ||
				!validFinite(instance.LocalXZ[1], maxTransformComponent) || instance.TriangleIndex != nil ||
				len(instance.Barycentric) != 0 || len(instance.FallbackLocalPoint) != 0 {
				return bizerr.Parameter("地形植被实例无效")
			}
		} else if len(instance.LocalXZ) != 0 || instance.TriangleIndex == nil ||
			*instance.TriangleIndex < 0 || *instance.TriangleIndex > 100_000_000 ||
			!validTerrainBarycentric(instance.Barycentric) ||
			!validTerrainVector(instance.FallbackLocalPoint, false, maxTransformComponent) {
			return bizerr.Parameter("网格植被实例无效")
		}
		instanceId := fmt.Sprintf("%s#%d", patch.Id, terrainVegetationKey(instance, index))
		if _, exists := usedIds[instanceId]; exists {
			return bizerr.Parameter("植被实例身份重复")
		}
		usedIds[instanceId] = struct{}{}
		objectIds[instanceId] = struct{}{}
		objectPresetById[instanceId] = patch.PresetId
		if err := validateTerrainSurfaceAnchor(instanceId, instance.SurfaceAttachment, objectIds, objectPresetById); err != nil {
			return err
		}

	}
	return nil
}

// validateTerrainVegetationCoverageLayer 校验稀疏遮罩块和投影语义。
func validateTerrainVegetationCoverageLayer(
	layer terrainVegetationCoverageLayer,
	usedIds map[string]struct{},
	platformIds map[string]struct{},
	objectIds map[string]struct{},
	objectPresetById map[string]string,
) error {
	if layer.Kind != "vegetation-coverage" {
		return bizerr.Parameter("植被覆盖层kind无效")
	}
	if err := validateTerrainRecordId(layer.Id, usedIds); err != nil {
		return err
	}
	if !validTerrainCoverageCategory(layer.CategoryId) {
		return bizerr.Parameter("植被覆盖分类无效")
	}
	if layer.Seed < 0 || layer.Seed > maxTerrainVariantSeed || len(layer.Tiles) == 0 {
		return bizerr.Parameter("植被覆盖层种子或块数量无效")
	}
	if err := validateTerrainVegetationSurface(layer.Surface, platformIds, objectIds, objectPresetById, "", false); err != nil {
		return err
	}
	expectedProjection := "local-triplanar"
	if layer.Surface.Kind == "terrain" {
		expectedProjection = "terrain-xz"
	}
	if layer.Projection != expectedProjection {
		return bizerr.Parameter("植被覆盖投影无效")
	}
	usedTiles := make(map[string]struct{}, len(layer.Tiles))
	for _, tile := range layer.Tiles {
		if tile.Encoding != "predict-rle-base64" ||
			(tile.ProjectionFacing != nil && *tile.ProjectionFacing != -1 && *tile.ProjectionFacing != 1) ||
			(tile.Resolution != 128 && tile.Resolution != 256) ||
			tile.TileX < -32768 || tile.TileX > 32768 || tile.TileY < -32768 || tile.TileY > 32768 ||
			(tile.ProjectionAxis != "xz" && tile.ProjectionAxis != "xy" && tile.ProjectionAxis != "yz") ||
			(layer.Surface.Kind == "terrain" && tile.ProjectionAxis != "xz") {
			return bizerr.Parameter("植被覆盖块参数无效")
		}
		key := terrainCoverageTileKey(tile)
		if _, exists := usedTiles[key]; exists {
			return bizerr.Parameter("植被覆盖块坐标重复")
		}
		usedTiles[key] = struct{}{}
		hasCoverage, err := validateTerrainVegetationCoverageData(tile.Data, tile.Resolution*tile.Resolution*4)
		if err != nil {
			return err
		}
		if !hasCoverage {
			return bizerr.Parameter("植被覆盖块不能是空白块")
		}
	}
	return nil
}

// 覆盖分类与前端可保存的材质层保持一致。
func validTerrainCoverageCategory(categoryId string) bool {
	switch categoryId {
	case "moss-coverage", "mud-coverage", "sand-coverage", "lichen-coverage", "fallen-leaves-coverage":
		return true
	default:
		return false
	}
}

// 同一投影坐标的正反面是独立遮罩，缺省朝向与显式正面共用键。
func terrainCoverageTileKey(tile terrainVegetationCoverageTile) string {
	facing := 1
	if tile.ProjectionFacing != nil {
		facing = *tile.ProjectionFacing
	}
	return fmt.Sprintf("%s:%d:%d:%d", tile.ProjectionAxis, facing, tile.TileX, tile.TileY)
}

// validateTerrainVegetationCoverageData 严格解码固定长度字节 RLE，防止解码炸弹。
func validateTerrainVegetationCoverageData(data string, expectedBytes int) (bool, error) {
	if expectedBytes <= 0 || expectedBytes > 256*256*4 || len(data) == 0 {
		return false, bizerr.Parameter("植被覆盖遮罩大小无效")
	}
	encoded, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil {
		return false, bizerr.Parameter("植被覆盖遮罩Base64无效")
	}
	cursor := 0
	decoded := 0
	hasCoverage := false
	for cursor < len(encoded) && decoded < expectedBytes {
		run, nextCursor, ok := readTerrainVarUint(encoded, cursor)
		if !ok || run == 0 || run > uint64(expectedBytes-decoded) {
			return false, bizerr.Parameter("植被覆盖遮罩游程无效")
		}
		cursor = nextCursor
		if cursor >= len(encoded) {
			return false, bizerr.Parameter("植被覆盖遮罩像素缺失")
		}
		hasCoverage = hasCoverage || encoded[cursor] != 0
		cursor++
		decoded += int(run)
	}
	if cursor != len(encoded) || decoded != expectedBytes {
		return false, bizerr.Parameter("植被覆盖遮罩采样数量无效")
	}
	return hasCoverage, nil
}

// validTerrainBarycentric 校验三个有限重心权重且和接近一。
func validTerrainBarycentric(values []float64) bool {
	if len(values) != 3 {
		return false
	}
	sum := 0.0
	for _, value := range values {
		if !validFinite(value, 1.0001) || value < -0.0001 {
			return false
		}
		sum += value
	}
	return math.Abs(sum-1) <= 0.001
}

// validFinite 校验一个受限有限数。
func validFinite(value float64, maximum float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && math.Abs(value) <= maximum
}

// validateFence 校验可选围栏模型和纹理白名单。
func validateFence(fence *terrainFence) error {
	if fence == nil {
		return nil
	}
	if _, exists := fenceModelIds[fence.ModelId]; !exists {
		return bizerr.Parameter("地形围栏模型无效")
	}
	fence.MaterialId = normalizeSurfaceMaterialID(fence.MaterialId)
	if !IsAllowedSurfaceMaterialID(fence.MaterialId) {
		return bizerr.Parameter("地形围栏纹理无效")
	}
	return nil
}

// 允许持久化的高度场采样格距（0.5m 精细地块、1m 大陆及保留原始采样点的 1.1m 大陆）。
func isAllowedTerrainHeightCellSize(cellSize float64) bool {
	return cellSize == 0.5 || cellSize == 1.0 || cellSize == 1.1
}

// 校验固定高度场参数、块唯一性与压缩流完整性。
func validateTerrainHeightField(field terrainHeightField) error {
	if field.Version != 2 ||
		!isAllowedTerrainHeightCellSize(field.CellSize) ||
		field.SamplesPerChunk != 64 ||
		field.HeightUnit != 0.005 ||
		field.ZeroCode != 32768 ||
		math.IsNaN(field.BaseHeight) ||
		math.IsInf(field.BaseHeight, 0) ||
		math.Abs(field.BaseHeight) > maxTransformComponent ||
		len(field.Chunks) > 4096 {
		return bizerr.Parameter("地形高度场参数无效")
	}
	if field.Enabled != (len(field.Chunks) > 0) {
		return bizerr.Parameter("地形高度场启用状态无效")
	}
	if err := validateTerrainLakes(field.Lakes); err != nil {
		return err
	}
	if err := validateTerrainRivers(field.Rivers); err != nil {
		return err
	}
	usedKeys := make(map[string]struct{}, len(field.Chunks))
	for _, chunk := range field.Chunks {
		if chunk.X < -32768 || chunk.X > 32768 ||
			chunk.Z < -32768 || chunk.Z > 32768 {
			return bizerr.Parameter("地形高度块坐标无效")
		}
		key := fmt.Sprintf("%d:%d", chunk.X, chunk.Z)
		if _, exists := usedKeys[key]; exists {
			return bizerr.Parameter("地形高度块坐标重复")
		}
		usedKeys[key] = struct{}{}
		switch chunk.Encoding {
		case "constant":
			if chunk.Code == nil || *chunk.Code < 0 || *chunk.Code > 65535 || chunk.Data != "" {
				return bizerr.Parameter("地形常量高度块无效")
			}
			if *chunk.Code == field.ZeroCode {
				return bizerr.Parameter("地形高度块不能是空白基准块")
			}
		case "delta-rle-v1":
			if chunk.Code != nil || len(chunk.Data) == 0 || len(chunk.Data) > 65536 {
				return bizerr.Parameter("地形压缩高度块无效")
			}
			hasHeightChange, err := validateTerrainHeightChunkData(
				chunk.Data,
				field.SamplesPerChunk*field.SamplesPerChunk,
				field.ZeroCode,
			)
			if err != nil {
				return err
			}
			if !hasHeightChange {
				return bizerr.Parameter("地形高度块不能是空白基准块")
			}
		default:
			return bizerr.Parameter("地形高度块编码无效")
		}
	}
	return nil
}

// 解码差分游程并确认高度、样本数和尾部字节均有效。
func validateTerrainHeightChunkData(
	data string,
	expectedSamples int,
	zeroCode int,
) (bool, error) {
	bytes, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil {
		return false, bizerr.Parameter("地形高度块Base64无效")
	}
	cursor := 0
	samples := 0
	previous := 32768
	hasHeightChange := false
	for cursor < len(bytes) && samples < expectedSamples {
		runLength, nextCursor, ok := readTerrainVarUint(bytes, cursor)
		if !ok || runLength == 0 || runLength > uint64(expectedSamples-samples) {
			return false, bizerr.Parameter("地形高度块游程无效")
		}
		cursor = nextCursor
		encodedDelta, nextCursor, ok := readTerrainVarUint(bytes, cursor)
		if !ok {
			return false, bizerr.Parameter("地形高度块残差无效")
		}
		cursor = nextCursor
		delta := int64(encodedDelta >> 1)
		if encodedDelta&1 == 1 {
			delta = -delta - 1
		}
		if delta < -65535 || delta > 65535 {
			return false, bizerr.Parameter("地形高度块采样越界")
		}
		first := int64(previous) + delta
		last := int64(previous) + int64(runLength)*delta
		if first < 0 || first > 65535 || last < 0 || last > 65535 {
			return false, bizerr.Parameter("地形高度块采样越界")
		}
		if delta == 0 {
			hasHeightChange = hasHeightChange || previous != zeroCode
		} else if runLength > 1 || last != int64(zeroCode) {
			hasHeightChange = true
		}
		previous = int(last)
		samples += int(runLength)
	}
	if samples != expectedSamples || cursor != len(bytes) {
		return false, bizerr.Parameter("地形高度块采样数量无效")
	}
	return hasHeightChange, nil
}

// 从受限字节流读取一个最多五字节的无符号变长整数。
func readTerrainVarUint(data []byte, cursor int) (uint64, int, bool) {
	var result uint64
	for shift := 0; shift <= 28 && cursor < len(data); shift += 7 {
		value := data[cursor]
		cursor++
		result |= uint64(value&0x7f) << shift
		if value&0x80 == 0 {
			return result, cursor, true
		}
	}
	return 0, cursor, false
}

// 确认根对象后不存在第二段 JSON。
func ensureJsonEnd(decoder *json.Decoder) error {
	var extra interface{}
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err == nil {
		return errors.New("terrain state contains multiple JSON values")
	}
	return err
}

// hasDisallowedControlOrBidi 拒绝控制字符及 Unicode 双向覆盖/隔离格式字符。
func hasDisallowedControlOrBidi(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) || r == '\u061c' || r == '\u200e' || r == '\u200f' ||
			(r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			return true
		}
	}
	return false
}

// 校验跨平台和物件唯一的稳定记录 ID，禁止控制字符和内部复合分隔符 '#'。
func validateTerrainRecordId(id string, usedIds map[string]struct{}) error {
	if id == "" || strings.TrimSpace(id) != id || len(id) > maxRecordIdLength ||
		strings.ContainsRune(id, '#') || hasDisallowedControlOrBidi(id) {
		return bizerr.Parameter("地形记录id无效")
	}
	if _, exists := usedIds[id]; exists {
		return bizerr.Parameter("地形记录id重复")
	}
	usedIds[id] = struct{}{}
	return nil
}

// 校验位姿数值有限，且缩放分量均为正数。
func validTerrainTransform(transform terrainTransform) bool {
	if !validTerrainVector(transform.Position, false, maxTransformComponent) ||
		!validTerrainVector(transform.Rotation, false, maxTransformComponent) ||
		!validTerrainVector(transform.Scale, true, maxScaleComponent) {
		return false
	}
	return true
}

// 校验精确三分量向量。
func validTerrainVector(values []float64, positive bool, maximum float64) bool {
	if len(values) != 3 {
		return false
	}
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > maximum {
			return false
		}
		if positive && value <= 0 {
			return false
		}
	}
	return true
}

// 把领域模型映射为稳定 API 信封。
func mapDocument(document terrain_domain.Document) *DocumentResponse {
	updatedAt := document.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = document.CreatedAt.UTC()
	}
	state := json.RawMessage(document.StateJson)
	schemaVersion := document.SchemaVersion
	// V11 只新增可选字段。升级信封时不重建状态，以免丢失压缩物件、地址计数与原摘要。
	if schemaVersion == PreviousSchemaVersion {
		schemaVersion = currentSchemaVersion
	} else if schemaVersion < PreviousSchemaVersion {
		var legacy struct {
			Platforms                json.RawMessage `json:"platforms"`
			Objects                  json.RawMessage `json:"objects"`
			Assemblies               json.RawMessage `json:"assemblies"`
			Prefabs                  json.RawMessage `json:"prefabs"`
			VegetationPatches        json.RawMessage `json:"vegetationPatches"`
			VegetationCoverageLayers json.RawMessage `json:"vegetationCoverageLayers"`
		}
		if json.Unmarshal(state, &legacy) == nil {
			var platforms []map[string]interface{}
			if schemaVersion < 3 && json.Unmarshal(legacy.Platforms, &platforms) == nil {
				for _, platform := range platforms {
					platform["heightField"] = map[string]interface{}{
						"version":         2,
						"enabled":         false,
						"baseHeight":      0.006,
						"cellSize":        0.5,
						"samplesPerChunk": 64,
						"heightUnit":      0.005,
						"zeroCode":        32768,
						"chunks":          []interface{}{},
					}
				}
				legacy.Platforms, _ = json.Marshal(platforms)
			}
			if len(legacy.Assemblies) == 0 {
				legacy.Assemblies = json.RawMessage(`[]`)
			}
			if len(legacy.Prefabs) == 0 {
				legacy.Prefabs = json.RawMessage(`[]`)
			}
			if schemaVersion < 7 {
				var objects []map[string]interface{}
				if json.Unmarshal(legacy.Objects, &objects) == nil {
					for _, object := range objects {
						attachment, ok := object["surfaceAttachment"].(map[string]interface{})
						if ok {
							if _, hasKind := attachment["kind"]; !hasKind {
								attachment["kind"] = "simple"
							}
						}
					}
					legacy.Objects, _ = json.Marshal(objects)
				}
			}
			if len(legacy.VegetationPatches) == 0 {
				legacy.VegetationPatches = json.RawMessage(`[]`)
			}
			if len(legacy.VegetationCoverageLayers) == 0 {
				legacy.VegetationCoverageLayers = json.RawMessage(`[]`)
			}
			migrated, err := json.Marshal(map[string]json.RawMessage{
				"platforms":                legacy.Platforms,
				"objects":                  legacy.Objects,
				"assemblies":               legacy.Assemblies,
				"prefabs":                  legacy.Prefabs,
				"vegetationPatches":        legacy.VegetationPatches,
				"vegetationCoverageLayers": legacy.VegetationCoverageLayers,
			})
			if err == nil {
				state = migrated
				schemaVersion = currentSchemaVersion
				hash := sha256.Sum256(state)
				document.ContentHash = hex.EncodeToString(hash[:])
			}
		}
	}
	if schemaVersion == currentSchemaVersion {
		if migrated, changed := migrateRetiredTerrainBuildings(state); changed {
			state = migrated
			hash := sha256.Sum256(state)
			document.ContentHash = hex.EncodeToString(hash[:])
		}
	}
	return &DocumentResponse{
		SchemaVersion: schemaVersion,
		Revision:      document.Revision,
		UpdatedAt:     updatedAt.Format(time.RFC3339Nano),
		ContentHash:   document.ContentHash,
		State:         state,
	}
}
