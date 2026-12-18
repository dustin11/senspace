package terrain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"senspace/domain"
	"senspace/domain/ds"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/bizerr"
	"senspace/service/planet/snapshot"
)

const ContinentManifestSchemaVersion = 1

// ContinentInteractionAnchor 描述大陆模型上的通用局部交互挂点（如抚摸/点击锚点），免硬编码模型 ID。
type ContinentInteractionAnchor struct {
	LocalPosition [3]float64 `json:"localPosition"`
}

// ContinentKitItemManifest 描述多节点 Kit GLB 内单个逻辑部件的局部安装原点、尺寸、三档偏移与声明式渲染元数据。
type ContinentKitItemManifest struct {
	LegacyId               string                                `json:"legacyId,omitempty"`
	Parts                  []string                              `json:"parts,omitempty"`
	Origin                 [3]float64                            `json:"origin"`
	Size                   [3]float64                            `json:"size"`
	LodOffsets             [][3]float64                          `json:"lodOffsets"`
	LodHashes              [3]string                             `json:"lodHashes"`
	DataKey                string                                `json:"dataKey,omitempty"`
	DisableBatching        bool                                  `json:"disableBatching,omitempty"`
	CustomShader           string                                `json:"customShader,omitempty"`
	WindFoliage            bool                                  `json:"windFoliage,omitempty"`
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
	Id                 string   `json:"id"`
	LegacyTextureSet   string   `json:"legacyTextureSet,omitempty"`
	LegacyAssetDir     string   `json:"legacyAssetDir,omitempty"`
	Name               string   `json:"name,omitempty"`
	Format             string   `json:"format"`
	ContentHash        string   `json:"contentHash,omitempty"`
	BaseColorUrl       string   `json:"baseColorUrl"`
	Ktx2Url            string   `json:"ktx2Url,omitempty"`
	NormalUrl          string   `json:"normalUrl,omitempty"`
	NormalFormat       string   `json:"normalFormat,omitempty"`
	Repeat             bool     `json:"repeat"`
	Roughness          float64  `json:"roughness"`
	RoughnessStorage   string   `json:"roughnessStorage,omitempty"`
	BaseColorHex       string   `json:"baseColorHex,omitempty"`
	ShaderEffect       string   `json:"shaderEffect,omitempty"`
	PolygonOffsetUnits *float64 `json:"polygonOffsetUnits,omitempty"`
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
	Label string                           `json:"label"`
	Items []ContinentPaletteItemManifest   `json:"items"`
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
	ContinentId   string                        `json:"continentId"`
	Name          string                        `json:"name"`
	Revision      int64                         `json:"revision"`
	ContentHash   string                        `json:"contentHash,omitempty"`
	WorldTemplate *ContinentWorldTemplateMeta   `json:"worldTemplate,omitempty"`
	TemplateUrl   string                        `json:"templateUrl,omitempty"`
}

// ContinentAssetManifest 为单个大陆空间的自包含私有资产总清单（官方与用户自建大陆统一采用此协议）。
type ContinentAssetManifest struct {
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
}

// BuildContinentFileURL 返回大陆私有空间内静态资产文件的公开访问 URL（后端鉴权后由 Nginx X-Accel-Redirect 零拷贝直出）。
func BuildContinentFileURL(continentID, relFile, hash string) string {
	cid := NormalizeContinentID(continentID)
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
	case ".bin":
		return "application/octet-stream"
	default:
		return "application/octet-stream"
	}
}

func isAllowedContinentFileExt(relPath string) bool {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".glb", ".ktx2", ".png", ".webp", ".jpg", ".jpeg", ".json", ".bin":
		return true
	default:
		return false
	}
}

func readDiskContinentManifest(continentID string) (*ContinentAssetManifest, error) {
	cid := NormalizeContinentID(continentID)
	manifestPath := filepath.Join(continentStorageRootDir(cid), "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	var m ContinentAssetManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse continent manifest %s: %w", cid, err)
	}
	m.ContinentId = cid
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
			mat.NormalUrl = resolveURL(mat.NormalUrl, mat.ContentHash)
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
	cid := NormalizeContinentID(rawContinentID)
	if !IsValidContinentID(cid) {
		return nil, "", bizerr.Parameter("大陆标识无效")
	}

	manifest := &ContinentAssetManifest{
		SchemaVersion: ContinentManifestSchemaVersion,
		ContinentId:   cid,
		Origin:        AssetOriginUser,
		Revision:      1,
		Packs:         map[string]ContinentKitPackManifest{},
		Models:        map[string]ContinentSingleModelManifest{},
		Materials:     map[string]ContinentMaterialManifest{},
		Data:          map[string]ContinentDataManifest{},
	}

	hasSource := false
	if diskManifest, err := readDiskContinentManifest(cid); err == nil && diskManifest != nil {
		// 磁盘大陆包访问权限校验：官方大陆或已发布大陆公开可读；非官方且未发布时需作者本人。
		if diskManifest.Origin != AssetOriginOfficial && !isContinentPubliclyReadable(cid, callerUserID) {
			return nil, "", bizerr.Forbidden("该大陆私有资产包未公开")
		}
		*manifest = *diskManifest
		hasSource = true
	}

	if domain.Db != nil {
		var rows []terrain_domain.Asset
		if err := domain.Db.Where("scope = ? AND owner_continent_id = ? AND status = ?",
			AssetScopeContinent, cid, AssetStatusReady).
			Order("id ASC").
			Find(&rows).Error; err != nil {
			return nil, "", err
		}
		var maxRev int64 = manifest.Revision
		var latestTime time.Time
		for _, row := range rows {
			if !IsAssetReadableByCaller(row, callerUserID) {
				continue
			}
			hasSource = true
			if row.Origin == AssetOriginOfficial {
				manifest.Origin = AssetOriginOfficial
			}
			if row.Revision > maxRev {
				maxRev = row.Revision
			}
			if row.UpdatedAt.After(latestTime) {
				latestTime = row.UpdatedAt
			}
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
						LegacyTextureSet string `json:"legacyTextureSet"`
						LegacyAssetDir   string `json:"legacyAssetDir"`
						RoughnessStorage string `json:"roughnessStorage"`
					}
					if json.Unmarshal([]byte(row.MetaJson), &extra) == nil {
						mat.LegacyTextureSet = extra.LegacyTextureSet
						mat.LegacyAssetDir = extra.LegacyAssetDir
						mat.RoughnessStorage = extra.RoughnessStorage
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
		manifest.Revision = maxRev
		if !latestTime.IsZero() {
			manifest.UpdatedAt = latestTime.UTC().Format(time.RFC3339Nano)
		}
	}

	if !hasSource {
		return nil, "", bizerr.NotFound("大陆资产空间不存在或尚未发布")
	}

	if manifest.UpdatedAt == "" {
		manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	// 计算确定性摘要用作 ETag（排除 ContentHash 自身避免循环）。
	manifest.ContentHash = ""
	rawBytes, _ := json.Marshal(manifest)
	sum := sha256.Sum256(rawBytes)
	manifest.ContentHash = hex.EncodeToString(sum[:16])
	etag := fmt.Sprintf(`"continent-manifest-%s-r%d-%s"`, cid, manifest.Revision, manifest.ContentHash)
	return manifest, etag, nil
}

// IsOfficialContinent 判断指定大陆空间是否归属官方保护资产（由磁盘清单或数据库 origin 字段决定，不按具体大陆 ID 特判）。
func IsOfficialContinent(continentID string) bool {
	cid := NormalizeContinentID(continentID)
	if !IsValidContinentID(cid) {
		return false
	}
	if diskManifest, err := readDiskContinentManifest(cid); err == nil && diskManifest != nil && diskManifest.Origin == AssetOriginOfficial {
		return true
	}
	if domain.Db != nil {
		var count int64
		if err := domain.Db.Model(&terrain_domain.Asset{}).
			Where("scope = ? AND owner_continent_id = ? AND origin = ? AND status = ?",
				AssetScopeContinent, cid, AssetOriginOfficial, AssetStatusReady).
			Count(&count).Error; err == nil && count > 0 {
			return true
		}
	}
	return false
}

// ListOfficialContinents 动态扫描全部官方大陆清单摘要（支持任意数量官方大陆零代码热插拔）。
func ListOfficialContinents() ([]OfficialContinentSummary, error) {
	continentsRoot := filepath.Join(ds.TerrainAssetsRoot(), "continents")
	entries, err := os.ReadDir(continentsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return []OfficialContinentSummary{}, nil
		}
		return nil, err
	}
	results := make([]OfficialContinentSummary, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		cid := NormalizeContinentID(entry.Name())
		if !IsValidContinentID(cid) {
			continue
		}
		diskManifest, derr := readDiskContinentManifest(cid)
		if derr != nil || diskManifest == nil || diskManifest.Origin != AssetOriginOfficial {
			continue
		}
		name := strings.TrimSpace(diskManifest.Name)
		if name == "" {
			name = cid
		}
		summary := OfficialContinentSummary{
			ContinentId:   cid,
			Name:          name,
			Revision:      diskManifest.Revision,
			ContentHash:   diskManifest.ContentHash,
			WorldTemplate: diskManifest.WorldTemplate,
		}
		if diskManifest.WorldTemplate != nil {
			key := strings.TrimSpace(diskManifest.WorldTemplate.PackageDataKey)
			if key == "" {
				key = "world-template"
			}
			if dataItem, ok := diskManifest.Data[key]; ok {
				summary.TemplateUrl = dataItem.Url
			}
		}
		results = append(results, summary)
	}
	return results, nil
}

// ListContinentClaimedLegacyIDs 汇总磁盘上所有大陆清单声明占用的历史旧 ID（用于将大陆私有资产从公共 AI 目录中隔离）。
func ListContinentClaimedLegacyIDs() map[string]struct{} {
	claimed := map[string]struct{}{}
	continentsRoot := filepath.Join(ds.TerrainAssetsRoot(), "continents")
	entries, err := os.ReadDir(continentsRoot)
	if err != nil {
		return claimed
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		cid := NormalizeContinentID(entry.Name())
		if !IsValidContinentID(cid) {
			continue
		}
		m, derr := readDiskContinentManifest(cid)
		if derr != nil || m == nil {
			continue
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
	return claimed
}

func isContinentPubliclyReadable(continentID string, callerUserID uint64) bool {
	cid := NormalizeContinentID(continentID)
	if diskManifest, err := readDiskContinentManifest(cid); err == nil && diskManifest != nil && diskManifest.Origin == AssetOriginOfficial {
		return true
	}
	if domain.Db == nil {
		return false
	}
	// 1. 存在该大陆的已发布模板。
	var pubTpl int64
	if err := domain.Db.Model(&terrain_domain.Template{}).
		Where("(id = ? OR theme_id = ?) AND status = ?", cid, cid, TemplateStatusPublished).
		Count(&pubTpl).Error; err == nil && pubTpl > 0 {
		return true
	}
	// 2. 存在该大陆归属的官方资产、公开资产或已被引用的资产。
	var rows []terrain_domain.Asset
	if err := domain.Db.Where("scope = ? AND owner_continent_id = ? AND status = ?",
		AssetScopeContinent, cid, AssetStatusReady).
		Limit(32).Find(&rows).Error; err == nil {
		for _, r := range rows {
			if IsAssetReadableByCaller(r, callerUserID) {
				return true
			}
		}
	}
	return false
}

// ResolveContinentFileAccess 校验并解析大陆私有空间目录内静态文件的安全分发凭据（经 Nginx X-Accel-Redirect 直出）。
func ResolveContinentFileAccess(rawContinentID, rawRelPath, requestedVersion string, callerUserID uint64) (*AssetFileAccess, error) {
	cid := NormalizeContinentID(rawContinentID)
	if !IsValidContinentID(cid) {
		return nil, bizerr.Parameter("大陆标识无效")
	}
	cleaned := strings.TrimLeft(filepath.ToSlash(filepath.Clean("/"+strings.TrimSpace(rawRelPath))), "/")
	if cleaned == "" || cleaned == "." || strings.Contains(cleaned, "..") || strings.HasSuffix(cleaned, ".tmp") {
		return nil, bizerr.Parameter("大陆资产路径无效")
	}
	if !isAllowedContinentFileExt(cleaned) {
		return nil, bizerr.Parameter("不允许访问的大陆资产文件类型")
	}

	rootDir := continentStorageRootDir(cid)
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

	// 权限校验：官方包（含磁盘 manifest.origin == official）或已发布/有引用/作者本人放行。
	allowed := false
	if diskManifest, derr := readDiskContinentManifest(cid); derr == nil && diskManifest != nil && diskManifest.Origin == AssetOriginOfficial {
		allowed = true
	}
	if !allowed {
		allowed = isContinentPubliclyReadable(cid, callerUserID)
	}
	if !allowed {
		return nil, bizerr.Forbidden("该大陆私有资产未公开")
	}

	info, err := os.Stat(absTarget)
	if err != nil || info.IsDir() {
		return nil, bizerr.NotFound("大陆私有资产文件不存在")
	}
	relURLPath := fmt.Sprintf("continents/%s/%s", cid, cleaned)
	etag := fmt.Sprintf(`"continent-file-%s-%x-%x"`, cid, info.Size(), info.ModTime().UnixNano())
	if requestedVersion != "" {
		etag = fmt.Sprintf(`"continent-file-%s-%s"`, cid, requestedVersion)
	}
	cacheControl := "public, max-age=300"
	if requestedVersion != "" {
		cacheControl = "public, max-age=31536000, immutable"
	}
	return &AssetFileAccess{
		AssetId:      cid + ":" + cleaned,
		ContentHash:  requestedVersion,
		MimeType:     detectContinentFileMimeType(cleaned),
		ETag:         etag,
		CacheControl: cacheControl,
		RelURLPath:   relURLPath,
		FullPath:     absTarget,
	}, nil
}
