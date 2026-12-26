package terrain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"senspace/domain"
	"senspace/domain/ds"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/app/security"
	"senspace/pkg/bizerr"
	road_service "senspace/service/planet/road"
	"senspace/service/planet/snapshot"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// TemplateSchemaVersion 当前地块模板包协议版本（与前端 TerrainTemplatePackage.schemaVersion 对齐）。
	TemplateSchemaVersion = 1
	// MaxTemplatePackageBytes 单个地块模板包 JSON 字节上限（8 MiB）。
	MaxTemplatePackageBytes = maxStateBytes
	// MaxSaveTemplateRequestBodyBytes 发布地块模板 HTTP 请求体上限。
	MaxSaveTemplateRequestBodyBytes = MaxTemplatePackageBytes + 256*1024

	TemplateLicenseViewOnly  = "view-only"
	TemplateLicenseUseOnly   = "use-only"
	TemplateLicenseRemixable = "remixable"

	TemplateStatusPublished   = "published"
	TemplateStatusUnpublished = "unpublished"

	defaultTemplatePageSize = 24
	maxTemplatePageSize     = 100
)

var terrainTemplateIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// TemplateListQuery 描述公开模板目录分页检索参数。
type TemplateListQuery struct {
	Category string
	Keyword  string
	Page     int
	PageSize int
}

// TemplateIndexEntry 兼容前端 P5 TerrainTemplateIndexEntry 并附带轻量化市场元数据。
type TemplateIndexEntry struct {
	Id                string     `json:"id"`
	Name              string     `json:"name"`
	Category          string     `json:"category,omitempty"`
	Description       string     `json:"description,omitempty"`
	ActionLabel       string     `json:"actionLabel,omitempty"`
	FocusLabel        string     `json:"focusLabel,omitempty"`
	ThumbnailUrl      string     `json:"thumbnailUrl,omitempty"`
	Extent            [3]float64 `json:"extent"`
	DefaultMaterialId string     `json:"defaultMaterialId"`
	PackageUrl        string     `json:"packageUrl"`
	ThemeId           string     `json:"themeId,omitempty"`
	License           string     `json:"license"`
	AuthorId          uint64     `json:"authorId"`
	OriginAuthorId    uint64     `json:"originAuthorId"`
	Revision          int64      `json:"revision"`
	ContentHash       string     `json:"contentHash"`
	PackageBytes      int        `json:"packageBytes"`
	UseCount          int64      `json:"useCount"`
	UpdatedAt         string     `json:"updatedAt"`
}

// TemplateIndexResponse 兼容前端 P5 TerrainTemplateIndex（{ version: 1, templates: [...] }）。
type TemplateIndexResponse struct {
	Version   int                  `json:"version"`
	Templates []TemplateIndexEntry `json:"templates"`
	Total     int64                `json:"total"`
	Page      int                  `json:"page"`
	PageSize  int                  `json:"pageSize"`
}

// TemplatePreviewResponse 为未登录访客可浏览的轻量预览详情（不含内部磁盘路径或完整包正文）。
type TemplatePreviewResponse struct {
	TemplateIndexEntry
	CanApply bool `json:"canApply"`
	CanRemix bool `json:"canRemix"`
}

// SaveTemplateRequest 为已登录创作者发布或更新地块模板的请求体。
type SaveTemplateRequest struct {
	Id               string          `json:"id"`
	Name             string          `json:"name"`
	Category         string          `json:"category,omitempty"`
	Description      string          `json:"description,omitempty"`
	ThumbnailUrl     string          `json:"thumbnailUrl,omitempty"`
	ActionLabel      string          `json:"actionLabel,omitempty"`
	FocusLabel       string          `json:"focusLabel,omitempty"`
	License          string          `json:"license,omitempty"`
	Status           string          `json:"status,omitempty"`
	SourceTemplateId string          `json:"sourceTemplateId,omitempty"`
	Package          json.RawMessage `json:"package"`
}

// TemplatePackageAccess 描述鉴权通过后的模板包分发凭据（内部路径绝不外泄）。
type TemplatePackageAccess struct {
	TemplateId   string
	AuthorId     uint64
	Revision     int64
	ContentHash  string
	ETag         string
	CacheControl string
	RelURLPath   string
	FullPath     string
}

type templatePackageEnvelope struct {
	SchemaVersion            int                           `json:"schemaVersion"`
	Id                       string                        `json:"id"`
	Name                     string                        `json:"name"`
	ActionLabel              string                        `json:"actionLabel,omitempty"`
	FocusLabel               string                        `json:"focusLabel,omitempty"`
	ThumbnailUrl             string                        `json:"thumbnailUrl,omitempty"`
	RequiredAssetPacks       []string                      `json:"requiredAssetPacks,omitempty"`
	DefaultCamera            *terrainPlatformDefaultCamera `json:"defaultCamera,omitempty"`
	Extent                   []float64                     `json:"extent"`
	Platform                 json.RawMessage               `json:"platform"`
	Objects                  json.RawMessage               `json:"objects"`
	Assemblies               json.RawMessage               `json:"assemblies"`
	VegetationPatches        json.RawMessage               `json:"vegetationPatches"`
	VegetationCoverageLayers json.RawMessage               `json:"vegetationCoverageLayers,omitempty"`
	Roads                    json.RawMessage               `json:"roads,omitempty"`
}

// ValidatedTemplatePackage 包含经完整地形与道路规则校验后的规范模板包与派生索引字段。
type ValidatedTemplatePackage struct {
	NormalizedJSON    []byte
	ContentHash       string
	Extent            [3]float64
	DefaultMaterialId string
	ThemeId           string
	Name              string
	ActionLabel       string
	FocusLabel        string
	ThumbnailUrl      string
}

// IsValidTemplateID 校验模板业务标识是否符合安全小写连字符格式。
func IsValidTemplateID(id string) bool {
	return terrainTemplateIDPattern.MatchString(id)
}

func isValidTemplateLicense(license string) bool {
	return license == TemplateLicenseViewOnly ||
		license == TemplateLicenseUseOnly ||
		license == TemplateLicenseRemixable
}

func isValidTemplateStatus(status string) bool {
	return status == TemplateStatusPublished || status == TemplateStatusUnpublished
}

func validateTemplateText(value string, maxRunes int, required bool, label string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if required && trimmed == "" {
		return "", bizerr.Parameter(label + "不能为空")
	}
	if utf8.RuneCountInString(trimmed) > maxRunes || hasDisallowedControlOrBidi(trimmed) {
		return "", bizerr.Parameter(label + "格式或长度无效")
	}
	return trimmed, nil
}

func validateTemplateURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 512 || hasDisallowedControlOrBidi(trimmed) {
		return "", bizerr.Parameter("缩略图地址格式无效")
	}
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		return trimmed, nil
	}
	if strings.HasPrefix(trimmed, "https://") || strings.HasPrefix(trimmed, "http://") {
		return trimmed, nil
	}
	return "", bizerr.Parameter("缩略图地址仅支持相对路径或 http(s) 链接")
}

// TemplatePackageFileName 生成模板包不可变预压缩文件名（绝不原地覆盖同名文件）。
func TemplatePackageFileName(schemaVersion int, revision int64, contentHash string) string {
	return fmt.Sprintf("v%d-r%d-%s.json.gz", schemaVersion, revision, contentHash)
}

// BuildTemplatePackageETag 构造模板包下载 ETag。
func BuildTemplatePackageETag(templateId string, revision int64, contentHash string) string {
	return fmt.Sprintf(`"tpl-%s-%d-%s"`, templateId, revision, contentHash)
}

func templateSnapshotDir(templateId string) string {
	return filepath.Join(ds.TerrainTemplatesRoot(), templateId)
}

// ValidateTemplatePackage 复用地形与道路全量规则校验地块模板包并输出规范化紧凑 JSON。
func ValidateTemplatePackage(expectedId string, raw json.RawMessage) (*ValidatedTemplatePackage, error) {
	if !IsValidTemplateID(expectedId) {
		return nil, bizerr.Parameter("模板 ID 仅允许小写字母开头与数字／连字符，长度 1~64")
	}
	if len(raw) == 0 || len(raw) > MaxTemplatePackageBytes {
		return nil, bizerr.Parameter(fmt.Sprintf("地块模板包为空或超过 %d MiB 上限", MaxTemplatePackageBytes/(1024*1024)))
	}

	var env templatePackageEnvelope
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&env); err != nil {
		return nil, bizerr.Parameter("地块模板包 JSON 结构无效")
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err == nil {
		return nil, bizerr.Parameter("地块模板包包含多余内容")
	}
	if env.SchemaVersion != TemplateSchemaVersion {
		return nil, bizerr.Parameter("不支持的地块模板协议版本")
	}
	if env.Id != expectedId {
		return nil, bizerr.Parameter("模板包内 id 与请求模板 ID 不一致")
	}
	pkgName, err := validateTemplateText(env.Name, 128, true, "模板名称")
	if err != nil {
		return nil, err
	}
	actionLabel, err := validateTemplateText(env.ActionLabel, 128, false, "构建文案")
	if err != nil {
		return nil, err
	}
	focusLabel, err := validateTemplateText(env.FocusLabel, 128, false, "聚焦文案")
	if err != nil {
		return nil, err
	}
	thumbURL, err := validateTemplateURL(env.ThumbnailUrl)
	if err != nil {
		return nil, err
	}
	if len(env.Extent) != 3 {
		return nil, bizerr.Parameter("模板占地尺寸必须是 3 维正数向量")
	}
	var extent [3]float64
	for i, v := range env.Extent {
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > maxScaleComponent {
			return nil, bizerr.Parameter("模板占地尺寸超出合法范围")
		}
		extent[i] = v
	}
	for _, packId := range env.RequiredAssetPacks {
		if !IsValidTemplateID(packId) {
			return nil, bizerr.Parameter("模板依赖资源包标识无效")
		}
	}
	if err := validateTerrainPlatformDefaultCamera(env.DefaultCamera); err != nil {
		return nil, err
	}

	// 将模板平台注入占位 id/kind/transform，复用现有地形全量 Schema 校验器防脏数据与越权预设。
	var platformObj map[string]json.RawMessage
	if err := json.Unmarshal(env.Platform, &platformObj); err != nil || len(platformObj) == 0 {
		return nil, bizerr.Parameter("模板平台配置无效")
	}
	if _, forbidden := platformObj["id"]; forbidden {
		return nil, bizerr.Parameter("模板平台字段不得内嵌 id")
	}
	if _, forbidden := platformObj["kind"]; forbidden {
		return nil, bizerr.Parameter("模板平台字段不得内嵌 kind")
	}
	if _, forbidden := platformObj["transform"]; forbidden {
		return nil, bizerr.Parameter("模板平台字段不得内嵌 transform")
	}
	probePlatform := make(map[string]json.RawMessage, len(platformObj)+3)
	for k, v := range platformObj {
		probePlatform[k] = v
	}
	probePlatform["id"] = json.RawMessage(`"$platform"`)
	probePlatform["kind"] = json.RawMessage(`"platform"`)
	transformBytes, err := json.Marshal(terrainTransform{
		Position: []float64{0, 0, 0},
		Rotation: []float64{0, 0, 0},
		Scale:    []float64{extent[0], extent[1], extent[2]},
	})
	if err != nil {
		return nil, err
	}
	probePlatform["transform"] = transformBytes
	probePlatformBytes, err := json.Marshal(probePlatform)
	if err != nil {
		return nil, err
	}

	objectsRaw := env.Objects
	if len(bytes.TrimSpace(objectsRaw)) == 0 {
		return nil, bizerr.Parameter("模板 objects 字段不能为空")
	}
	assembliesRaw := env.Assemblies
	if len(bytes.TrimSpace(assembliesRaw)) == 0 {
		return nil, bizerr.Parameter("模板 assemblies 字段不能为空")
	}
	patchesRaw := env.VegetationPatches
	if len(bytes.TrimSpace(patchesRaw)) == 0 {
		return nil, bizerr.Parameter("模板 vegetationPatches 字段不能为空")
	}
	coverageRaw := env.VegetationCoverageLayers
	if len(bytes.TrimSpace(coverageRaw)) == 0 || bytes.Equal(bytes.TrimSpace(coverageRaw), []byte("null")) {
		coverageRaw = json.RawMessage(`[]`)
	}

	probeStateBytes, err := json.Marshal(map[string]json.RawMessage{
		"platforms":                json.RawMessage("[" + string(probePlatformBytes) + "]"),
		"objects":                  objectsRaw,
		"assemblies":               assembliesRaw,
		"prefabs":                  json.RawMessage(`[]`),
		"vegetationPatches":        patchesRaw,
		"vegetationCoverageLayers": coverageRaw,
	})
	if err != nil {
		return nil, err
	}
	if _, err := validateState(probeStateBytes); err != nil {
		return nil, err
	}

	if trimmedRoads := bytes.TrimSpace(env.Roads); len(trimmedRoads) > 0 && !bytes.Equal(trimmedRoads, []byte("null")) {
		if _, err := road_service.ValidateState(trimmedRoads); err != nil {
			return nil, err
		}
	}

	var defaultMaterialId string
	if matRaw, ok := platformObj["materialId"]; ok {
		_ = json.Unmarshal(matRaw, &defaultMaterialId)
	}
	defaultMaterialId = normalizeSurfaceMaterialID(defaultMaterialId)
	if defaultMaterialId == "" {
		defaultMaterialId = "grass"
	}
	var themeId string
	if themeRaw, ok := platformObj["theme"]; ok {
		var themeStub struct {
			Id string `json:"id"`
		}
		if json.Unmarshal(themeRaw, &themeStub) == nil {
			themeId = themeStub.Id
		}
	}

	var compacted bytes.Buffer
	if err := json.Compact(&compacted, raw); err != nil {
		return nil, bizerr.Parameter("地块模板包 JSON 规范化失败")
	}
	normalized := compacted.Bytes()
	if len(normalized) > MaxTemplatePackageBytes {
		return nil, bizerr.Parameter(fmt.Sprintf("地块模板包超过 %d MiB 上限", MaxTemplatePackageBytes/(1024*1024)))
	}
	sum := sha256.Sum256(normalized)
	return &ValidatedTemplatePackage{
		NormalizedJSON:    normalized,
		ContentHash:       hex.EncodeToString(sum[:]),
		Extent:            extent,
		DefaultMaterialId: defaultMaterialId,
		ThemeId:           themeId,
		Name:              pkgName,
		ActionLabel:       actionLabel,
		FocusLabel:        focusLabel,
		ThumbnailUrl:      thumbURL,
	}, nil
}

func mapTemplateIndexEntry(row terrain_domain.Template) TemplateIndexEntry {
	var extent [3]float64
	if err := json.Unmarshal([]byte(row.ExtentJson), &extent); err != nil {
		extent = [3]float64{64, 1, 64}
	}
	updatedAt := row.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = row.CreatedAt.UTC()
	}
	return TemplateIndexEntry{
		Id:                row.Id,
		Name:              row.Name,
		Category:          row.Category,
		Description:       row.Description,
		ActionLabel:       row.ActionLabel,
		FocusLabel:        row.FocusLabel,
		ThumbnailUrl:      row.ThumbnailUrl,
		Extent:            extent,
		DefaultMaterialId: row.DefaultMaterialId,
		PackageUrl:        fmt.Sprintf("/api/v1/terrain-templates/%s/package?v=%s", row.Id, row.ContentHash),
		ThemeId:           row.ThemeId,
		License:           row.License,
		AuthorId:          row.AuthorId,
		OriginAuthorId:    row.OriginAuthorId,
		Revision:          row.Revision,
		ContentHash:       row.ContentHash,
		PackageBytes:      row.PackageBytes,
		UseCount:          row.UseCount,
		UpdatedAt:         updatedAt.Format(time.RFC3339Nano),
	}
}

// ListPublishedTemplates 公开查询已上架地块模板轻量元数据列表（支持分类与关键词检索）。
func ListPublishedTemplates(query TemplateListQuery) (*TemplateIndexResponse, error) {
	if domain.Db == nil {
		return nil, fmt.Errorf("planet terrain db not initialized")
	}
	page := query.Page
	if page < 1 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = defaultTemplatePageSize
	}
	if pageSize > maxTemplatePageSize {
		pageSize = maxTemplatePageSize
	}

	db := domain.Db.Model(&terrain_domain.Template{}).Where("status = ?", TemplateStatusPublished)
	if category := strings.TrimSpace(query.Category); category != "" {
		db = db.Where("category = ?", category)
	}
	if kw := strings.TrimSpace(query.Keyword); kw != "" {
		like := "%" + kw + "%"
		db = db.Where("name LIKE ? OR description LIKE ? OR id LIKE ?", like, like, like)
	}

	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, err
	}
	var rows []terrain_domain.Template
	if err := db.Order("use_count DESC, updated_at DESC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Find(&rows).Error; err != nil {
		return nil, err
	}

	entries := make([]TemplateIndexEntry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, mapTemplateIndexEntry(row))
	}
	return &TemplateIndexResponse{
		Version:   TemplateSchemaVersion,
		Templates: entries,
		Total:     total,
		Page:      page,
		PageSize:  pageSize,
	}, nil
}

// GetTemplatePreview 公开读取单个已上架模板的预览元数据（未登录可调用，不返回包正文）。
func GetTemplatePreview(id string) (*TemplatePreviewResponse, error) {
	if !IsValidTemplateID(id) {
		return nil, bizerr.Parameter("模板 ID 无效")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("planet terrain db not initialized")
	}
	var row terrain_domain.Template
	err := domain.Db.First(&row, "id = ? AND status = ?", id, TemplateStatusPublished).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.NotFound("地块模板不存在或未上架")
	}
	if err != nil {
		return nil, err
	}
	entry := mapTemplateIndexEntry(row)
	return &TemplatePreviewResponse{
		TemplateIndexEntry: entry,
		CanApply:           row.License != TemplateLicenseViewOnly,
		CanRemix:           row.License == TemplateLicenseRemixable,
	}, nil
}

// EvaluateTemplatePackageAccess 校验登录用户对模板包的下载授权并构造分发凭据。
func EvaluateTemplatePackageAccess(
	row terrain_domain.Template,
	requestedVersion string,
	user *security.JwtUser,
) (*TemplatePackageAccess, error) {
	if user == nil || user.Id == 0 {
		return nil, bizerr.Unauthorized()
	}
	isAuthor := row.AuthorId == user.Id
	if row.Status != TemplateStatusPublished && !isAuthor {
		return nil, bizerr.NotFound("地块模板不存在或未上架")
	}
	if row.License == TemplateLicenseViewOnly && !isAuthor {
		return nil, bizerr.Forbidden("该地块模板仅支持预览，未开放套用")
	}
	fileName := filepath.Base(strings.TrimSpace(row.PackageFile))
	if fileName == "" || fileName == "." || fileName == string(filepath.Separator) {
		return nil, bizerr.NotFound("地块模板包文件缺失")
	}
	fullPath := filepath.Join(templateSnapshotDir(row.Id), fileName)
	if !snapshot.Exists(fullPath) {
		return nil, bizerr.NotFound("地块模板包文件尚未就绪")
	}
	cacheControl := "private, no-cache"
	if strings.TrimSpace(requestedVersion) != "" && strings.TrimSpace(requestedVersion) == row.ContentHash {
		cacheControl = "private, max-age=31536000, immutable"
	}
	return &TemplatePackageAccess{
		TemplateId:   row.Id,
		AuthorId:     row.AuthorId,
		Revision:     row.Revision,
		ContentHash:  row.ContentHash,
		ETag:         BuildTemplatePackageETag(row.Id, row.Revision, row.ContentHash),
		CacheControl: cacheControl,
		RelURLPath:   row.Id + "/" + fileName,
		FullPath:     fullPath,
	}, nil
}

// ResolveTemplatePackageAccess 查询模板元数据并校验登录用户下载权限。
func ResolveTemplatePackageAccess(
	id string,
	requestedVersion string,
	user *security.JwtUser,
) (*TemplatePackageAccess, error) {
	if !IsValidTemplateID(id) {
		return nil, bizerr.Parameter("模板 ID 无效")
	}
	if user == nil || user.Id == 0 {
		return nil, bizerr.Unauthorized()
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("planet terrain db not initialized")
	}
	var row terrain_domain.Template
	err := domain.Db.First(&row, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.NotFound("地块模板不存在")
	}
	if err != nil {
		return nil, err
	}
	return EvaluateTemplatePackageAccess(row, requestedVersion, user)
}

// IncrementTemplateUseCount 轻量记录模板下载套用次数（忽略异常以免阻塞下载）。
func IncrementTemplateUseCount(id string) {
	if domain.Db == nil || !IsValidTemplateID(id) {
		return
	}
	_ = domain.Db.Model(&terrain_domain.Template{}).
		Where("id = ?", id).
		UpdateColumn("use_count", gorm.Expr("use_count + 1")).Error
}

// ReadTemplatePackageFallback 读取并解压预压缩模板包 API 信封，供非 Nginx 直连兜底。
func ReadTemplatePackageFallback(fullPath string) ([]byte, error) {
	return snapshot.ReadGzip(fullPath, int64(MaxTemplatePackageBytes+256*1024))
}

// SaveTemplate 由已登录创作者发布或更新地块模板：校验内容、原子落盘预压缩包、写入 MySQL 轻量索引并即时清理旧版。
func SaveTemplate(
	request SaveTemplateRequest,
	user *security.JwtUser,
) (*TemplatePreviewResponse, error) {
	if user == nil || user.Id == 0 {
		return nil, bizerr.Unauthorized()
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("planet terrain db not initialized")
	}
	id := strings.TrimSpace(request.Id)
	validated, err := ValidateTemplatePackage(id, request.Package)
	if err != nil {
		return nil, err
	}
	name, err := validateTemplateText(request.Name, 128, false, "模板名称")
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = validated.Name
	}
	category, err := validateTemplateText(request.Category, 64, false, "模板分类")
	if err != nil {
		return nil, err
	}
	description, err := validateTemplateText(request.Description, 512, false, "模板描述")
	if err != nil {
		return nil, err
	}
	thumbURL, err := validateTemplateURL(request.ThumbnailUrl)
	if err != nil {
		return nil, err
	}
	if thumbURL == "" {
		thumbURL = validated.ThumbnailUrl
	}
	actionLabel, err := validateTemplateText(request.ActionLabel, 128, false, "构建文案")
	if err != nil {
		return nil, err
	}
	if actionLabel == "" {
		actionLabel = validated.ActionLabel
	}
	focusLabel, err := validateTemplateText(request.FocusLabel, 128, false, "聚焦文案")
	if err != nil {
		return nil, err
	}
	if focusLabel == "" {
		focusLabel = validated.FocusLabel
	}
	license := strings.TrimSpace(request.License)
	if license == "" {
		license = TemplateLicenseUseOnly
	}
	if !isValidTemplateLicense(license) {
		return nil, bizerr.Parameter("模板授权级别无效（仅支持 view-only / use-only / remixable）")
	}
	status := strings.TrimSpace(request.Status)
	if status == "" {
		status = TemplateStatusPublished
	}
	if !isValidTemplateStatus(status) {
		return nil, bizerr.Parameter("模板上架状态无效")
	}
	sourceTemplateId := strings.TrimSpace(request.SourceTemplateId)
	if sourceTemplateId != "" && !IsValidTemplateID(sourceTemplateId) {
		return nil, bizerr.Parameter("来源模板 ID 无效")
	}

	extentBytes, err := json.Marshal(validated.Extent)
	if err != nil {
		return nil, err
	}

	dir := templateSnapshotDir(id)
	referencedAssetIDs := ExtractReferencedAssetIDsFromTerrainJSON(validated.NormalizedJSON)
	var continentID uint64
	if IsValidContinentID(validated.ThemeId) {
		continentID, err = ParseContinentID(validated.ThemeId)
		if err != nil {
			return nil, err
		}
	}
	var saved terrain_domain.Template
	var writtenFileName string
	var orphanAssetIDs []string

	requirePublic := status == TemplateStatusPublished
	err = domain.Db.Transaction(func(tx *gorm.DB) error {
		foreign := foreignAssets{}
		for _, ref := range referencedAssetIDs {
			foreign.check(optionalContinentID(continentID), ref)
		}
		if err := validateAssetReferences(tx, referencedAssetIDs, user.Id, true, id, requirePublic, foreign); err != nil {
			return err
		}
		if continentID != 0 {
			if err := checkContinentReference(tx, continentID, user.Id, true, id, requirePublic); err != nil {
				return err
			}
		}
		var existing terrain_domain.Template
		findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&existing, "id = ?", id).Error
		now := time.Now().UTC()

		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			originAuthorId := user.Id
			if sourceTemplateId != "" {
				var source terrain_domain.Template
				if srcErr := tx.First(&source, "id = ?", sourceTemplateId).Error; srcErr != nil {
					if errors.Is(srcErr, gorm.ErrRecordNotFound) {
						return bizerr.NotFound("二创来源模板不存在")
					}
					return srcErr
				}
				if source.License != TemplateLicenseRemixable && source.AuthorId != user.Id {
					return bizerr.Forbidden("来源模板未开放二创授权")
				}
				originAuthorId = source.OriginAuthorId
			}
			fileName := TemplatePackageFileName(TemplateSchemaVersion, 1, validated.ContentHash)
			if _, writeErr := snapshot.WriteAPIResponseGzipAtomic(dir, fileName, json.RawMessage(validated.NormalizedJSON)); writeErr != nil {
				return fmt.Errorf("write terrain template package: %w", writeErr)
			}
			writtenFileName = fileName

			saved = terrain_domain.Template{
				Id:                id,
				Name:              name,
				Category:          category,
				Description:       description,
				AuthorId:          user.Id,
				OriginAuthorId:    originAuthorId,
				ThumbnailUrl:      thumbURL,
				ExtentJson:        string(extentBytes),
				DefaultMaterialId: validated.DefaultMaterialId,
				ThemeId:           validated.ThemeId,
				ContinentId:       continentID,
				ActionLabel:       actionLabel,
				FocusLabel:        focusLabel,
				License:           license,
				Status:            status,
				Revision:          1,
				ContentHash:       validated.ContentHash,
				PackageFile:       fileName,
				PackageBytes:      len(validated.NormalizedJSON),
				CreatInfo: domain.CreatInfo{
					CreatedAt: now,
					CreatedBy: user.Id,
				},
				UpdateInfo: domain.UpdateInfo{
					UpdatedAt: now,
					UpdatedBy: user.Id,
				},
			}
			if err := tx.Create(&saved).Error; err != nil {
				return err
			}
			var refErr error
			orphanAssetIDs, refErr = SyncAssetRefsForTarget(tx, AssetRefTypeTemplate, saved.Id, referencedAssetIDs)
			return refErr
		}
		if findErr != nil {
			return findErr
		}
		if existing.AuthorId != user.Id {
			return bizerr.Forbidden("只有模板作者可以更新该地块模板")
		}
		nextRevision := existing.Revision + 1
		fileName := TemplatePackageFileName(TemplateSchemaVersion, nextRevision, validated.ContentHash)
		if _, writeErr := snapshot.WriteAPIResponseGzipAtomic(dir, fileName, json.RawMessage(validated.NormalizedJSON)); writeErr != nil {
			return fmt.Errorf("write terrain template package: %w", writeErr)
		}
		writtenFileName = fileName

		existing.Name = name
		existing.Category = category
		existing.Description = description
		existing.ThumbnailUrl = thumbURL
		existing.ExtentJson = string(extentBytes)
		existing.DefaultMaterialId = validated.DefaultMaterialId
		existing.ThemeId = validated.ThemeId
		existing.ContinentId = continentID
		existing.ActionLabel = actionLabel
		existing.FocusLabel = focusLabel
		existing.License = license
		existing.Status = status
		existing.Revision = nextRevision
		existing.ContentHash = validated.ContentHash
		existing.PackageFile = fileName
		existing.PackageBytes = len(validated.NormalizedJSON)
		existing.UpdatedAt = now
		existing.UpdatedBy = user.Id
		if err := tx.Save(&existing).Error; err != nil {
			return err
		}
		var refErr error
		orphanAssetIDs, refErr = SyncAssetRefsForTarget(tx, AssetRefTypeTemplate, existing.Id, referencedAssetIDs)
		if refErr != nil {
			return refErr
		}
		saved = existing
		return nil
	})
	if err != nil {
		if writtenFileName != "" {
			_ = os.Remove(filepath.Join(dir, writtenFileName))
		}
		return nil, err
	}

	// 事务提交成功后即时清理旧版本预压缩包，并对引用归零的非官方大陆私有资产入队延迟 GC。
	InvalidateContinentReferenceCache(0)
	snapshot.PruneOldFiles(dir, "v1-", saved.PackageFile, snapshot.DefaultPruneGrace, snapshot.DefaultMaxKeep)
	EnqueueDelayedAssetGC(orphanAssetIDs, DefaultContinentAssetGCGrace)

	entry := mapTemplateIndexEntry(saved)
	return &TemplatePreviewResponse{
		TemplateIndexEntry: entry,
		CanApply:           saved.License != TemplateLicenseViewOnly,
		CanRemix:           saved.License == TemplateLicenseRemixable,
	}, nil
}

// DeleteTemplate 由模板作者删除模板元数据及对应 internal 快照目录。
func DeleteTemplate(id string, user *security.JwtUser) error {
	if !IsValidTemplateID(id) {
		return bizerr.Parameter("模板 ID 无效")
	}
	if user == nil || user.Id == 0 {
		return bizerr.Unauthorized()
	}
	if domain.Db == nil {
		return fmt.Errorf("planet terrain db not initialized")
	}
	var orphanAssetIDs []string
	err := domain.Db.Transaction(func(tx *gorm.DB) error {
		var existing terrain_domain.Template
		findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&existing, "id = ?", id).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return bizerr.NotFound("地块模板不存在")
		}
		if findErr != nil {
			return findErr
		}
		if existing.AuthorId != user.Id {
			return bizerr.Forbidden("只有模板作者可以删除该地块模板")
		}
		if err := tx.Delete(&existing).Error; err != nil {
			return err
		}
		var refErr error
		orphanAssetIDs, refErr = SyncAssetRefsForTarget(tx, AssetRefTypeTemplate, id, nil)
		return refErr
	})
	if err != nil {
		return err
	}
	InvalidateContinentReferenceCache(0)
	_ = os.RemoveAll(templateSnapshotDir(id))
	EnqueueDelayedAssetGC(orphanAssetIDs, DefaultContinentAssetGCGrace)
	return nil
}
