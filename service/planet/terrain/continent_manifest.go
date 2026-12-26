package terrain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"senspace/domain/planet/assetkey"
	"strconv"
	"strings"
	"sync"
	"time"

	"senspace/domain"
	"senspace/domain/planet/planet"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/bizerr"
	"senspace/service/planet/snapshot"
)

const ContinentManifestSchemaVersion = 1

// ContinentInteractionAnchor 描述大陆模型上的通用局部交互挂点（如抚摸/点击锚点），免硬编码模型 ID。
type ContinentInteractionAnchor struct {
	LocalPosition [3]float64 `json:"localPosition"`
}

// AnimalBinding 的 a 表示动物，bh 表示行为。RigKey、SoundKey 和 PathDataKey 均按驱动能力可选，指向本包 data 字典中的本地名。
type AnimalBinding struct {
	Id                     string            `json:"id"`
	BehaviorId             string            `json:"behaviorId"`
	Driver                 string            `json:"driver"`
	DisplayName            string            `json:"displayName,omitempty"`
	RigKey                 string            `json:"rigKey,omitempty"`
	SoundKey               string            `json:"soundKey,omitempty"`
	PathDataKey            string            `json:"pathDataKey,omitempty"`
	Pettable               *bool             `json:"pettable,omitempty"`
	ActivateDistance       *float64          `json:"activateDistance,omitempty"`
	DeactivateDistance     *float64          `json:"deactivateDistance,omitempty"`
	FullRateDistance       *float64          `json:"fullRateDistance,omitempty"`
	LegacyStorageKeyPrefix string            `json:"legacyStorageKeyPrefix,omitempty"`
	Habitat                map[string]string `json:"habitat,omitempty"`
}
type ModelDoorway struct {
	Suffix       string     `json:"suffix"`
	LocalPoint   [3]float64 `json:"localPoint"`
	LocalOutward [3]float64 `json:"localOutward"`
	LocalWidth   float64    `json:"localWidth"`
}

// ContinentKitItemManifest 描述多节点 Kit GLB 内单个逻辑部件的局部安装原点、尺寸、三档偏移与声明式渲染元数据。
type ContinentKitItemManifest struct {
	TextureSetId           string                                `json:"textureSetId,omitempty"`
	PartTextureSetIds      map[string]string                     `json:"partTextureSetIds,omitempty"`
	Doorways               []ModelDoorway                        `json:"doorways,omitempty"`
	DeckSides              int                                   `json:"deckSides,omitempty"`
	Animal                 *AnimalBinding                        `json:"animal,omitempty"`
	Id                     string                                `json:"id,omitempty"` // 规范模型编号
	MeshNodeName           string                                `json:"meshNodeName,omitempty"`
	LegacyId               string                                `json:"legacyId,omitempty"`
	Parts                  []string                              `json:"parts,omitempty"`
	Origin                 [3]float64                            `json:"origin"`
	Size                   [3]float64                            `json:"size"`
	LodOffsets             [][3]float64                          `json:"lodOffsets"`
	LodHashes              [3]string                             `json:"lodHashes"`
	DataKey                string                                `json:"dataKey,omitempty"`
	DisableBatching        bool                                  `json:"disableBatching,omitempty"`
	CustomShader           string                                `json:"customShader,omitempty"`
	CustomShaderParams     map[string]any                        `json:"customShaderParams,omitempty"`
	WindFoliage            bool                                  `json:"windFoliage,omitempty"`
	SmallDrivingClutter    bool                                  `json:"smallDrivingClutter,omitempty"`
	IndoorPlant            bool                                  `json:"indoorPlant,omitempty"`
	LodSwitchDistance      *float64                              `json:"lodSwitchDistance,omitempty"`
	FocusAsPlatformSurface bool                                  `json:"focusAsPlatformSurface,omitempty"`
	InteractionAnchors     map[string]ContinentInteractionAnchor `json:"interactionAnchors,omitempty"`
}

// ContinentKitPackManifest 描述大陆私有三档多节点 Kit GLB 资源包（官方与用户大陆共用同一结构）。
type ContinentKitPackManifest struct {
	PackId       string                              `json:"packId"`
	LegacyPackId string                              `json:"legacyPackId,omitempty"`
	Lods         [3]string                           `json:"lods"`
	LodHashes    [3]string                           `json:"lodHashes,omitempty"`
	Items        map[string]ContinentKitItemManifest `json:"items"`
}

// ContinentSingleModelManifest 描述大陆私有单文件模型（支持三档 LOD 自动减面 URL）。
type ContinentSingleModelManifest struct {
	Id            string                    `json:"id"`
	Name          string                    `json:"name"`
	Category      string                    `json:"category,omitempty"`
	Format        string                    `json:"format"`
	ContentHash   string                    `json:"contentHash"`
	FileUrl       string                    `json:"fileUrl"`
	Lod1Url       string                    `json:"lod1Url,omitempty"`
	Lod2Url       string                    `json:"lod2Url,omitempty"`
	TriangleCount int                       `json:"triangleCount,omitempty"`
	Lod1Triangles int                       `json:"lod1Triangles,omitempty"`
	Lod2Triangles int                       `json:"lod2Triangles,omitempty"`
	Bounds        *[6]float64               `json:"bounds,omitempty"`
	Collision     *AssetCollisionDescriptor `json:"collision,omitempty"`
}

// ContinentMaterialManifest 描述大陆私有 PBR 材质（支持 basecolor + 可选 normal/roughness 打包 KTX2 与声明式着色标记）。
type ContinentMaterialManifest struct {
	TileSize           float64   `json:"tileSize,omitempty"`
	AtlasSize          float64   `json:"atlasSize,omitempty"` // UV 原始画幅（像素）
	GlowRange          []float64 `json:"glowRange,omitempty"` // 归一化发光区间
	Id                 string    `json:"id"`
	LegacyTextureSet   string    `json:"legacyTextureSet,omitempty"`
	LegacyAssetDir     string    `json:"legacyAssetDir,omitempty"`
	Name               string    `json:"name,omitempty"`
	Format             string    `json:"format"`
	ContentHash        string    `json:"contentHash,omitempty"`
	BaseColorUrl       string    `json:"baseColorUrl"`
	Ktx2Url            string    `json:"ktx2Url,omitempty"`
	NormalUrl          string    `json:"normalUrl,omitempty"`
	NormalHash         string    `json:"normalHash,omitempty"` // 法线独立版本摘要
	NormalFormat       string    `json:"normalFormat,omitempty"`
	Repeat             bool      `json:"repeat"`
	Roughness          float64   `json:"roughness"`
	RoughnessStorage   string    `json:"roughnessStorage,omitempty"`
	BaseColorHex       string    `json:"baseColorHex,omitempty"`
	ShaderEffect       string    `json:"shaderEffect,omitempty"`
	PolygonOffsetUnits *float64  `json:"polygonOffsetUnits,omitempty"`
}

// ContinentDataManifest 描述大陆私有辅助二进制或 JSON 文件（如叶冠紧凑点云 .bin 与自定义碰撞数据）。
type ContinentDataManifest struct {
	Id             string `json:"id"`
	LegacyAssetKey string `json:"legacyAssetKey,omitempty"`
	Format         string `json:"format"`
	ContentHash    string `json:"contentHash,omitempty"`
	Url            string `json:"url"`
}

// ContinentPaletteItemManifest 描述大陆可投放建筑或建筑构件的通用菜单项（由前端动态读取，免硬编码）。
type ContinentPaletteItemManifest struct {
	Id           string `json:"id"`
	Label        string `json:"label"`
	Construction bool   `json:"construction,omitempty"`
	VariantSeed  *int   `json:"variantSeed,omitempty"`
}

// ContinentPaletteGroupManifest 描述大陆专属建造菜单分组（如“童话建筑”“建筑构件”）。
type ContinentPaletteGroupManifest struct {
	Label string                         `json:"label"`
	Items []ContinentPaletteItemManifest `json:"items"`
}

// ContinentWorldTemplateMeta 描述大陆可作为完整世界模板投放的摘要元数据（供前端动态发现，免硬编码官方模板列表）。
type ContinentWorldTemplateMeta struct {
	Label             string     `json:"label"`
	ActionLabel       string     `json:"actionLabel"`
	FocusLabel        string     `json:"focusLabel,omitempty"`
	Extent            [3]float64 `json:"extent"`
	DefaultMaterialId string     `json:"defaultMaterialId"`
	PackageDataKey    string     `json:"packageDataKey,omitempty"`
}

// OfficialContinentSummary 为官方大陆目录接口返回的轻量条目。
type OfficialContinentSummary struct {
	Code          string                      `json:"code,omitempty"` // 业务短码，不作为目录键
	ContinentId   string                      `json:"continentId"`
	Name          string                      `json:"name"`
	Revision      int64                       `json:"revision"`
	ContentHash   string                      `json:"contentHash,omitempty"`
	WorldTemplate *ContinentWorldTemplateMeta `json:"worldTemplate,omitempty"`
	TemplateUrl   string                      `json:"templateUrl,omitempty"`
}

// ContinentAssetManifest 为单个大陆空间的自包含私有资产总清单（官方与用户自建大陆统一采用此协议）。
// 局部字典中的资源用 cN:类型:局部名，N 为大陆编号。p 模型包、m 模型、t 纹理、b 建筑，
// a 动物、bh 行为，d 数据、e 环境、co 碰撞、an 动画、s 音频、pv 预览。
type ContinentAssetManifest struct {
	Code          string                                  `json:"code,omitempty"` // 业务短码
	SchemaVersion int                                     `json:"schemaVersion"`
	ContinentId   string                                  `json:"continentId"`
	Name          string                                  `json:"name,omitempty"`
	Aliases       []string                                `json:"aliases,omitempty"`
	Origin        string                                  `json:"origin"`
	Revision      int64                                   `json:"revision"`
	ContentHash   string                                  `json:"contentHash"`
	UpdatedAt     string                                  `json:"updatedAt"`
	WorldTemplate *ContinentWorldTemplateMeta             `json:"worldTemplate,omitempty"`
	Packs         map[string]ContinentKitPackManifest     `json:"packs"`
	Models        map[string]ContinentSingleModelManifest `json:"models"`
	Materials     map[string]ContinentMaterialManifest    `json:"materials"`
	Data          map[string]ContinentDataManifest        `json:"data"`
	PaletteGroups []ContinentPaletteGroupManifest         `json:"paletteGroups,omitempty"`
	SignNames     map[string]string                       `json:"signNames,omitempty"`
}

// BuildContinentFileURL 返回大陆私有空间内静态资产文件的公开访问 URL（后端鉴权后由 Nginx X-Accel-Redirect 零拷贝直出）。
func BuildContinentFileURL(continentID, relFile, hash string) string {
	cid := continentID
	cleaned := strings.TrimLeft(filepath.ToSlash(strings.TrimSpace(relFile)), "/")
	if hash != "" {
		return fmt.Sprintf("/api/v1/terrain-continents/%s/files/%s?v=%s", cid, cleaned, hash)
	}
	return fmt.Sprintf("/api/v1/terrain-continents/%s/files/%s", cid, cleaned)
}

func detectContinentFileMimeType(relPath string) string {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".glb":
		return "model/gltf-binary"
	case ".ktx2":
		return "image/ktx2"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".json":
		return "application/json; charset=utf-8"
	case ".mp3":
		return "audio/mpeg"
	case ".bin":
		return "application/octet-stream"
	default:
		return "application/octet-stream"
	}
}

func isAllowedContinentFileExt(relPath string) bool {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".glb", ".ktx2", ".png", ".webp", ".jpg", ".jpeg", ".json", ".bin", ".mp3":
		return true
	default:
		return false
	}
}

// 清单字典以本地名作索引，所有对外 ID 均携带作用域和类型，禁止覆盖别的大陆。
func normalizeManifestKeys(m *ContinentAssetManifest) error {
	cid := m.ContinentId
	seen := map[string]bool{}
	local := func(raw, kind string) string {
		if owner, k, slug, ok := ParseContinentAssetID(raw); ok {
			if owner != cid || kind != k {
				return ""
			}
			if kind != "pack" {
				return assetkey.Canonical(raw)
			}
			raw = slug
		}
		return BuildContinentAssetID(cid, kind, raw)
	}
	declare := func(id *string, kind, slug string) error {
		expected := BuildContinentAssetID(cid, kind, slug)
		if expected == "" || seen[expected] || (*id != "" && local(*id, kind) != expected) {
			return fmt.Errorf("大陆资源重复或归属不符 %q / %q", expected, *id)
		}
		*id = expected
		seen[expected] = true
		return nil
	}
	for key, p := range m.Packs {
		if p.PackId == "" {
			p.PackId = key
		}
		p.PackId = local(p.PackId, "pack")
		if p.PackId == "" || seen[p.PackId] {
			return fmt.Errorf("大陆模型包编号无效 %q", key)
		}
		seen[p.PackId] = true
		for slug, item := range p.Items {
			if err := declare(&item.Id, "model", slug); err != nil {
				return err
			}
			p.Items[slug] = item
		}
		m.Packs[key] = p
	}
	for slug, item := range m.Models {
		if err := declare(&item.Id, "model", slug); err != nil {
			return err
		}
		m.Models[slug] = item
	}
	for slug, item := range m.Materials {
		if err := declare(&item.Id, "tex", slug); err != nil {
			return err
		}
		m.Materials[slug] = item
	}
	for slug, item := range m.Data {
		_, kind, _, ok := ParseContinentAssetID(item.Id)
		if !ok {
			kind = "data"
		}
		switch kind {
		case "data", "sound", "environment", "collision", "preview", "animation", "behavior", "animal":
		default:
			return fmt.Errorf("辅助资源类型错误 %q", slug)
		}
		if err := declare(&item.Id, kind, slug); err != nil {
			return err
		}
		m.Data[slug] = item
	}
	for _, group := range m.PaletteGroups {
		for i, item := range group.Items {
			kind := "model"
			if item.Construction {
				kind = "building"
			}
			id := local(item.Id, kind)
			if id == "" || (!item.Construction && !seen[id]) {
				return fmt.Errorf("无效菜单项 %q", item.Id)
			}
			group.Items[i].Id = id
		}
	}
	return nil
}

func readDiskContinentManifest(id uint64) (*ContinentAssetManifest, error) {
	cid := strconv.FormatUint(id, 10)
	manifestPath := filepath.Join(continentStorageRootDir(id), "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	var m ContinentAssetManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse continent manifest %s: %w", cid, err)
	}
	if m.ContinentId != cid {
		return nil, fmt.Errorf("大陆 %s 磁盘清单编号不匹配", cid)
	}
	if m.SchemaVersion <= 0 {
		m.SchemaVersion = ContinentManifestSchemaVersion
	}
	if m.Packs == nil {
		m.Packs = map[string]ContinentKitPackManifest{}
	}
	if m.Models == nil {
		m.Models = map[string]ContinentSingleModelManifest{}
	}
	if m.Materials == nil {
		m.Materials = map[string]ContinentMaterialManifest{}
	}
	if m.Data == nil {
		m.Data = map[string]ContinentDataManifest{}
	}
	// 将清单中相对路径统一补全为可直接请求的 /api/v1/terrain-continents/:id/files/* URL。
	resolveURL := func(rawURL, hash string) string {
		trimmed := strings.TrimSpace(rawURL)
		if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
			return trimmed
		}
		return BuildContinentFileURL(cid, trimmed, hash)
	}
	for k, pack := range m.Packs {
		for idx := 0; idx < 3; idx++ {
			if pack.Lods[idx] != "" {
				pack.Lods[idx] = resolveURL(pack.Lods[idx], pack.LodHashes[idx])
			}
		}
		m.Packs[k] = pack
	}
	for k, model := range m.Models {
		model.FileUrl = resolveURL(model.FileUrl, model.ContentHash)
		if model.Lod1Url != "" {
			model.Lod1Url = resolveURL(model.Lod1Url, model.ContentHash)
		}
		if model.Lod2Url != "" {
			model.Lod2Url = resolveURL(model.Lod2Url, model.ContentHash)
		}
		m.Models[k] = model
	}
	for k, mat := range m.Materials {
		mat.BaseColorUrl = resolveURL(mat.BaseColorUrl, mat.ContentHash)
		if mat.Ktx2Url != "" {
			mat.Ktx2Url = resolveURL(mat.Ktx2Url, mat.ContentHash)
		}
		if mat.NormalUrl != "" {
			hash := mat.NormalHash
			if hash == "" {
				hash = mat.ContentHash
			}
			mat.NormalUrl = resolveURL(mat.NormalUrl, hash)
		}
		m.Materials[k] = mat
	}
	for k, dataItem := range m.Data {
		dataItem.Url = resolveURL(dataItem.Url, dataItem.ContentHash)
		m.Data[k] = dataItem
	}
	return &m, nil
}

// GetContinentManifest 汇总某大陆空间的私有资产清单（无缝融合离线打包清单与数据库动态注册资产，并按权限隔离）。
func GetContinentManifest(rawContinentID string, callerUserID uint64) (*ContinentAssetManifest, string, error) {
	cid := rawContinentID
	id, err := ParseContinentID(cid)
	if err != nil {
		return nil, "", err
	}
	row, err := readableContinent(id, callerUserID)
	if err != nil {
		return nil, "", err
	}
	manifest, err := readDiskContinentManifest(id)
	if err != nil {
		return nil, "", fmt.Errorf("读取大陆清单: %w", err)
	}
	diskName := manifest.Name
	manifest.Name, manifest.Origin, manifest.Revision = row.Name, row.Origin, row.Revision
	manifest.Code = ""
	if row.Code != nil {
		manifest.Code = *row.Code
	}
	if !row.UpdatedAt.IsZero() {
		manifest.UpdatedAt = row.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	dbRowCount := 0
	if domain.Db != nil {
		// 晋升为公用的资产仍保留 owner_continent_id，合并清单时不过滤 scope，避免从原大陆清单或 Kit 包中断链。
		var rows []terrain_domain.Asset
		if err := domain.Db.Where("owner_continent_id = ? AND status = ?",
			id, AssetStatusReady).
			Order("id ASC").
			Find(&rows).Error; err != nil {
			return nil, "", err
		}
		dbRowCount = len(rows)
		for _, row := range rows {
			slug := assetSlugFromRow(row)
			switch {
			case row.Kind == AssetKindModel && row.PackId != "":
				var packMeta struct {
					Items     map[string]ContinentKitItemManifest `json:"items"`
					LodHashes [3]string                           `json:"lodHashes"`
				}
				_ = json.Unmarshal([]byte(row.MetaJson), &packMeta)
				lods := [3]string{
					BuildAssetFileURL(row.Id, row.ContentHash),
					BuildAssetVariantURL(row.Id, row.ContentHash, "1", ""),
					BuildAssetVariantURL(row.Id, row.ContentHash, "2", ""),
				}
				manifest.Packs[row.PackId] = ContinentKitPackManifest{
					PackId:    row.PackId,
					Lods:      lods,
					LodHashes: packMeta.LodHashes,
					Items:     packMeta.Items,
				}
			case row.Kind == AssetKindModel:
				resp := mapAssetResponse(row)
				manifest.Models[slug] = ContinentSingleModelManifest{
					Id:            row.Id,
					Name:          row.Name,
					Category:      row.Category,
					Format:        row.Format,
					ContentHash:   row.ContentHash,
					FileUrl:       resp.FileUrl,
					Lod1Url:       resp.Lod1Url,
					Lod2Url:       resp.Lod2Url,
					TriangleCount: row.TriangleCount,
					Lod1Triangles: row.Lod1Triangles,
					Lod2Triangles: row.Lod2Triangles,
					Bounds:        resp.Bounds,
					Collision:     resp.Collision,
				}
			case row.Kind == AssetKindTexture:
				resp := mapAssetResponse(row)
				mat := ContinentMaterialManifest{
					Id:           row.Id,
					Name:         row.Name,
					Format:       row.Format,
					ContentHash:  row.ContentHash,
					BaseColorUrl: resp.FileUrl,
					Ktx2Url:      resp.Ktx2Url,
					NormalUrl:    resp.NormalUrl,
					NormalFormat: resp.NormalFormat,
					Repeat:       row.Repeat,
					Roughness:    row.Roughness,
					BaseColorHex: row.BaseColorHex,
				}
				if row.MetaJson != "" {
					var extra struct {
						LegacyTextureSet   string    `json:"legacyTextureSet"`
						LegacyAssetDir     string    `json:"legacyAssetDir"`
						RoughnessStorage   string    `json:"roughnessStorage"`
						TileSize           float64   `json:"tileSize"`
						AtlasSize          float64   `json:"atlasSize"`
						GlowRange          []float64 `json:"glowRange"`
						ShaderEffect       string    `json:"shaderEffect"`
						PolygonOffsetUnits *float64  `json:"polygonOffsetUnits"`
					}
					if json.Unmarshal([]byte(row.MetaJson), &extra) == nil {
						mat.LegacyTextureSet = extra.LegacyTextureSet
						mat.LegacyAssetDir = extra.LegacyAssetDir
						mat.RoughnessStorage = extra.RoughnessStorage
						mat.TileSize = extra.TileSize
						mat.AtlasSize = extra.AtlasSize
						mat.GlowRange = extra.GlowRange
						mat.ShaderEffect = extra.ShaderEffect
						mat.PolygonOffsetUnits = extra.PolygonOffsetUnits
					}
				}
				manifest.Materials[slug] = mat
			case row.Kind == AssetKindData:
				item := ContinentDataManifest{
					Id:          row.Id,
					Format:      row.Format,
					ContentHash: row.ContentHash,
					Url:         BuildAssetFileURL(row.Id, row.ContentHash),
				}
				if row.MetaJson != "" {
					var extra struct {
						LegacyAssetKey string `json:"legacyAssetKey"`
					}
					if json.Unmarshal([]byte(row.MetaJson), &extra) == nil {
						item.LegacyAssetKey = extra.LegacyAssetKey
					}
				}
				manifest.Data[slug] = item
			}
		}
	}
	if err := normalizeManifestKeys(manifest); err != nil {
		return nil, "", err
	}
	// 官方大陆无 DB 覆写且登记名称与磁盘包一致时，直接沿用主表 manifest_hash，确保与 /official 摘要完全一致。
	if row.Origin == AssetOriginOfficial && row.ManifestHash != "" && dbRowCount == 0 && row.Name == diskName {
		manifest.ContentHash = row.ManifestHash
	} else {
		// 计算确定性摘要用作 ETag（排除 ContentHash 自身避免循环）。
		manifest.ContentHash = ""
		rawBytes, err := json.Marshal(manifest)
		if err != nil {
			return nil, "", err
		}
		sum := sha256.Sum256(rawBytes)
		manifest.ContentHash = hex.EncodeToString(sum[:16])
	}
	etag := fmt.Sprintf(`"continent-manifest-%s-r%d-%s"`, cid, manifest.Revision, manifest.ContentHash)
	return manifest, etag, nil
}

// 官方号段及标记为官方的注册记录均不可通过普通接口改写。
func IsOfficialContinent(continentID string) bool {
	id, err := ParseContinentID(continentID)
	if err != nil {
		return false
	}
	if planet.IsOfficialID(id) {
		return true
	}
	row, err := lookupContinent(id)
	return err == nil && row.Origin == AssetOriginOfficial
}

// 官方摘要直接使用主表快照，不在请求时遍历磁盘或加载完整清单。
func ListOfficialContinents() ([]OfficialContinentSummary, error) {
	var rows []terrain_domain.Continent
	if err := domain.Db.Where("origin = ? AND status = ?", AssetOriginOfficial, "published").Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	results := make([]OfficialContinentSummary, 0, len(rows))
	for _, row := range rows {
		summary := OfficialContinentSummary{ContinentId: strconv.FormatUint(row.Id, 10), Name: row.Name, Revision: row.Revision, ContentHash: row.ManifestHash}
		if row.Code != nil {
			summary.Code = *row.Code
		}
		if row.WorldTemplateMetaJson != "" {
			var meta struct {
				ContinentWorldTemplateMeta
				TemplateUrl string `json:"templateUrl"`
			}
			if err := json.Unmarshal([]byte(row.WorldTemplateMetaJson), &meta); err != nil {
				return nil, err
			}
			summary.WorldTemplate = &meta.ContinentWorldTemplateMeta
			summary.TemplateUrl = meta.TemplateUrl
		}
		results = append(results, summary)
	}
	return results, nil
}

type cachedLegacyClaims struct {
	signature string
	ids       map[string]struct{}
}

type cachedFileDigest struct {
	size    int64
	modNano int64
	sha256  string
}

var (
	claimedLegacyMu    sync.RWMutex
	claimedLegacyCache cachedLegacyClaims

	continentFileDigestMu    sync.RWMutex
	continentFileDigestCache = map[string]cachedFileDigest{}
)

func cachedFileSHA256(fullPath string, info os.FileInfo) (string, error) {
	size := info.Size()
	modNano := info.ModTime().UnixNano()
	continentFileDigestMu.RLock()
	if entry, ok := continentFileDigestCache[fullPath]; ok && entry.size == size && entry.modNano == modNano {
		continentFileDigestMu.RUnlock()
		return entry.sha256, nil
	}
	continentFileDigestMu.RUnlock()

	f, err := os.Open(fullPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	digest := hex.EncodeToString(h.Sum(nil))

	continentFileDigestMu.Lock()
	if len(continentFileDigestCache) > 4096 {
		continentFileDigestCache = map[string]cachedFileDigest{}
	}
	continentFileDigestCache[fullPath] = cachedFileDigest{
		size:    size,
		modNano: modNano,
		sha256:  digest,
	}
	continentFileDigestMu.Unlock()
	return digest, nil
}

// 仅采集官方大陆清单声明的旧静态标识（带修订指纹缓存），防止官方专属旧资产进入 AI 公用目录，
// 同时避免用户大陆数量增长或单个目录缺损拖垮全站目录接口。
func ListContinentClaimedLegacyIDs() (map[string]struct{}, error) {
	claimed := map[string]struct{}{}
	if domain.Db == nil {
		return claimed, nil
	}
	var rows []terrain_domain.Continent
	if err := domain.Db.Select("id, revision, manifest_hash").
		Where("origin = ? AND status <> 'deleted'", AssetOriginOfficial).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	var sigBuilder strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&sigBuilder, "%d:%d:%s;", r.Id, r.Revision, r.ManifestHash)
	}
	signature := sigBuilder.String()
	claimedLegacyMu.RLock()
	if claimedLegacyCache.signature == signature && claimedLegacyCache.ids != nil {
		for k := range claimedLegacyCache.ids {
			claimed[k] = struct{}{}
		}
		claimedLegacyMu.RUnlock()
		return claimed, nil
	}
	claimedLegacyMu.RUnlock()

	for _, r := range rows {
		m, err := readDiskContinentManifest(r.Id)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				log.Printf("跳过缺失磁盘清单的官方大陆 %d: %v", r.Id, err)
				continue
			}
			return nil, err
		}
		for _, pack := range m.Packs {
			for _, item := range pack.Items {
				if item.LegacyId != "" {
					claimed[item.LegacyId] = struct{}{}
				}
			}
		}
		for _, mat := range m.Materials {
			if mat.LegacyTextureSet != "" {
				claimed[mat.LegacyTextureSet] = struct{}{}
			}
		}
	}
	cachedCopy := make(map[string]struct{}, len(claimed))
	for k := range claimed {
		cachedCopy[k] = struct{}{}
	}
	claimedLegacyMu.Lock()
	claimedLegacyCache = cachedLegacyClaims{signature: signature, ids: cachedCopy}
	claimedLegacyMu.Unlock()
	return claimed, nil
}

// ResolveContinentFileAccess 校验并解析大陆私有空间目录内静态文件的安全分发凭据（经 Nginx X-Accel-Redirect 直出）。
func ResolveContinentFileAccess(rawContinentID, rawRelPath, requestedVersion string, callerUserID uint64) (*AssetFileAccess, error) {
	cid := rawContinentID
	id, err := ParseContinentID(cid)
	if err != nil {
		return nil, err
	}
	row, err := readableContinent(id, callerUserID)
	if err != nil {
		return nil, err
	}
	cleaned := filepath.ToSlash(rawRelPath)
	if !filepath.IsLocal(cleaned) || filepath.ToSlash(filepath.Clean(cleaned)) != cleaned || strings.ContainsAny(cleaned, "\\?#%\r\n") || strings.Contains(cleaned, "..") {
		return nil, bizerr.Parameter("大陆资产路径无效")
	}
	if cleaned == "manifest.json" || strings.HasSuffix(cleaned, "/manifest.json") {
		return nil, bizerr.Parameter("请通过大陆清单接口读取 manifest")
	}
	if !isAllowedContinentFileExt(cleaned) {
		return nil, bizerr.Parameter("不允许访问的大陆资产文件类型")
	}

	rootDir := continentStorageRootDir(id)
	fullPath := filepath.Join(rootDir, filepath.FromSlash(cleaned))
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, bizerr.NotFound("大陆资产目录不可用")
	}
	absTarget, err := filepath.Abs(fullPath)
	if err != nil || !strings.HasPrefix(absTarget, absRoot+string(filepath.Separator)) {
		return nil, bizerr.Parameter("大陆资产路径越界")
	}
	if !snapshot.Exists(absTarget) {
		return nil, bizerr.NotFound("大陆私有资产文件不存在")
	}

	// 允许运行根目录或其上级挂载路径包含符号链接，同时严格禁止大陆目录内部存在符号链接逃逸。
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, bizerr.NotFound("大陆资产目录不可用")
	}
	resolvedTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil || resolvedTarget != filepath.Join(resolvedRoot, filepath.FromSlash(cleaned)) {
		return nil, bizerr.Parameter("大陆资产路径越界")
	}

	info, err := os.Stat(resolvedTarget)
	if err != nil || info.IsDir() {
		return nil, bizerr.NotFound("大陆私有资产文件不存在")
	}
	fullHash, err := cachedFileSHA256(resolvedTarget, info)
	if err != nil {
		return nil, fmt.Errorf("计算大陆资产摘要失败: %w", err)
	}
	shortHash := fullHash[:16]
	relURLPath := fmt.Sprintf("%s/%s", cid, cleaned)
	// ETag 始终基于磁盘真实文件摘要，绝不信任客户端查询参数 ?v=，防止伪造 304 或缓存投毒。
	etag := fmt.Sprintf(`"continent-file-%s-%s"`, cid, shortHash)
	trimmedVersion := strings.TrimSpace(requestedVersion)
	versionMatched := trimmedVersion != "" && (trimmedVersion == shortHash || trimmedVersion == fullHash)
	cacheControl := "public, max-age=300"
	if versionMatched {
		cacheControl = "public, max-age=31536000, immutable"
	}
	if !publicContinent(row) {
		cacheControl = "private, no-store"
	}
	_, prefix := resolveAssetStorageRoot(id)
	return &AssetFileAccess{
		InternalPrefix: prefix,
		AssetId:        cid + ":" + cleaned,
		ContentHash:    shortHash,
		MimeType:       detectContinentFileMimeType(cleaned),
		ETag:           etag,
		CacheControl:   cacheControl,
		RelURLPath:     relURLPath,
		FullPath:       resolvedTarget,
	}, nil
}
