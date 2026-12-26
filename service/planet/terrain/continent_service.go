package terrain

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"senspace/domain"
	"senspace/domain/ds"
	"senspace/domain/planet/planet"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/app/security"
	"senspace/pkg/bizerr"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// 单星球配额包含归档大陆，避免反复归档绕过限制。
	maxPlanetContinents     = 10
	maxPlanetContinentBytes = 300 << 20

	continentRefCacheTTL = 15 * time.Second
)

type cachedContinentRef struct {
	referenced bool
	expiresAt  time.Time
}

var (
	continentRefCacheMu sync.RWMutex
	continentRefCache   = map[uint64]cachedContinentRef{}
)

// InvalidateContinentReferenceCache 在星球文档、模板、资产或大陆状态变更后及时清理归档引用缓存。
// id == 0 时清空全部缓存。
func InvalidateContinentReferenceCache(id uint64) {
	continentRefCacheMu.Lock()
	defer continentRefCacheMu.Unlock()
	if id == 0 {
		continentRefCache = map[uint64]cachedContinentRef{}
		return
	}
	delete(continentRefCache, id)
}

func hasContinentReferencesCached(id uint64) (bool, error) {
	now := time.Now()
	continentRefCacheMu.RLock()
	entry, ok := continentRefCache[id]
	continentRefCacheMu.RUnlock()
	if ok && now.Before(entry.expiresAt) {
		return entry.referenced, nil
	}
	referenced, err := hasContinentReferences(domain.Db, id)
	if err != nil {
		return false, err
	}
	continentRefCacheMu.Lock()
	if len(continentRefCache) > 4096 {
		continentRefCache = map[uint64]cachedContinentRef{}
	}
	continentRefCache[id] = cachedContinentRef{
		referenced: referenced,
		expiresAt:  now.Add(continentRefCacheTTL),
	}
	continentRefCacheMu.Unlock()
	return referenced, nil
}

// 注册时只接受展示名与来源，星球及作者取自登录身份。
type CreateContinentRequest struct {
	Name   string `json:"name"`   // 展示名
	Origin string `json:"origin"` // user 或 ai
}

// 部分更新不接受编号、归属或磁盘路径；支持同步声明世界模板摘要、菜单分组和地名译名，使在线/AI 大陆与官方包对等。
type UpdateContinentRequest struct {
	Name          *string                          `json:"name"`                    // 展示名
	Visibility    *string                          `json:"visibility"`              // private 或 public
	Status        *string                          `json:"status"`                  // draft、published 或 archived
	WorldTemplate *ContinentWorldTemplateMeta      `json:"worldTemplate,omitempty"` // 世界模板投放元数据
	PaletteGroups *[]ContinentPaletteGroupManifest `json:"paletteGroups,omitempty"` // 大陆建造菜单分组
	SignNames     *map[string]string               `json:"signNames,omitempty"`     // 地名英文译名表
}

func validContinentName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 128
}

// resolveUserActivePlanetID 以数据库 sys_user 与 pla_planet 双向登记为准，不信任可能过期的 JWT PlanetId。
func resolveUserActivePlanetID(db *gorm.DB, userID uint64) (uint64, error) {
	if db == nil {
		return 0, fmt.Errorf("大陆注册表未初始化")
	}
	if userID == 0 {
		return 0, bizerr.Unauthorized()
	}
	var row planet.Planet
	err := db.Select("pla_planet.id").
		Joins("JOIN sys_user u ON u.id = pla_planet.owner_user_id AND u.planet_id = pla_planet.id").
		Where("u.id = ? AND pla_planet.origin = 'user' AND pla_planet.status = 'active'", userID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, bizerr.Forbidden("需要有效的个人星球")
	}
	if err != nil {
		return 0, err
	}
	if !planet.IsUserID(row.Id) {
		return 0, bizerr.Forbidden("需要有效的个人星球")
	}
	return row.Id, nil
}

// lockOwnerPlanet 在全局锁序（pla_planet -> pla_terrain_continent -> pla_terrain_asset）首位锁定星球，
// 并核对 sys_user.planet_id 与 pla_planet.owner_user_id 双向一致。
func lockOwnerPlanet(tx *gorm.DB, id, userID uint64) error {
	if !planet.IsUserID(id) || userID == 0 {
		return bizerr.Forbidden("需要有效的个人星球")
	}
	var row planet.Planet
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND owner_user_id = ? AND status = 'active' AND origin = 'user'", id, userID).
		Where("EXISTS (SELECT 1 FROM sys_user u WHERE u.id = pla_planet.owner_user_id AND u.planet_id = pla_planet.id)").
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return bizerr.Forbidden("需要有效的个人星球")
	}
	return err
}

// lockContinentHierarchyForSystem 供后台优化与孤立资产 GC 按统一锁序（pla_planet -> pla_terrain_continent）加锁。
func lockContinentHierarchyForSystem(tx *gorm.DB, continentID uint64) (*terrain_domain.Continent, error) {
	var pre terrain_domain.Continent
	err := tx.Select("id, owner_planet_id, status").Where("id = ? AND status <> 'deleted'", continentID).Take(&pre).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.NotFound("大陆不存在")
	}
	if err != nil {
		return nil, err
	}
	if planet.IsUserID(pre.OwnerPlanetId) {
		var p planet.Planet
		if perr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", pre.OwnerPlanetId).Take(&p).Error; perr != nil && !errors.Is(perr, gorm.ErrRecordNotFound) {
			return nil, perr
		}
	}
	return findContinent(tx.Clauses(clause.Locking{Strength: "UPDATE"}), continentID)
}

// 同一星球在行锁内检查总量，避免并发创建或上传突破配额。
func checkPlanetQuota(tx *gorm.DB, planetID, extra uint64, creating bool) error {
	var usage struct {
		Count int64
		Bytes uint64
	}
	if err := tx.Model(&terrain_domain.Continent{}).Select("COUNT(*) AS count, COALESCE(SUM(storage_bytes),0) AS bytes").
		Where("owner_planet_id = ? AND status <> 'deleted'", planetID).Scan(&usage).Error; err != nil {
		return err
	}
	if creating && usage.Count >= maxPlanetContinents {
		return bizerr.Conflict("已达星球大陆数量上限")
	}
	if usage.Bytes >= maxPlanetContinentBytes || extra > maxPlanetContinentBytes-usage.Bytes {
		return bizerr.Conflict("已达星球大陆存储上限")
	}
	return nil
}

// 在同一文件系统暂存完整空清单，再原子发布全局编号目录。
func initContinentDirectory(row *terrain_domain.Continent) (err error) {
	root := ds.TerrainContinentsRoot()
	if err = os.MkdirAll(root, 0755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(root, ".new-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(tmp))
		}
	}()
	if err = os.Chmod(tmp, 0755); err != nil {
		return err
	}
	manifest := ContinentAssetManifest{
		SchemaVersion: ContinentManifestSchemaVersion, ContinentId: strconv.FormatUint(row.Id, 10), Name: row.Name, Origin: row.Origin, Revision: row.Revision,
		Packs: map[string]ContinentKitPackManifest{}, Models: map[string]ContinentSingleModelManifest{}, Materials: map[string]ContinentMaterialManifest{}, Data: map[string]ContinentDataManifest{},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	row.ManifestHash = fmt.Sprintf("%x", sha256.Sum256(raw))
	if err = os.WriteFile(filepath.Join(tmp, "manifest.json"), raw, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, continentStorageRootDir(row.Id))
}

// 在当前用户的星球下分配大陆编号。数据库提交失败时回收本次创建的目录。
func CreateContinent(req CreateContinentRequest, user *security.JwtUser) (*terrain_domain.Continent, error) {
	if user == nil || user.Id == 0 {
		return nil, bizerr.Unauthorized()
	}
	req.Name = strings.TrimSpace(req.Name)
	if !validContinentName(req.Name) {
		return nil, bizerr.Parameter("大陆名称须为 1~128 字符")
	}
	if req.Origin == "" {
		req.Origin = AssetOriginUser
	}
	if req.Origin != AssetOriginUser && req.Origin != "ai" {
		return nil, bizerr.Parameter("大陆来源无效")
	}
	var row terrain_domain.Continent
	created := false
	err := domain.Db.Transaction(func(tx *gorm.DB) error {
		planetID, err := resolveUserActivePlanetID(tx, user.Id)
		if err != nil {
			return err
		}
		if err := lockOwnerPlanet(tx, planetID, user.Id); err != nil {
			return err
		}
		if err := checkPlanetQuota(tx, planetID, 0, true); err != nil {
			return err
		}
		row = terrain_domain.Continent{
			Name:          req.Name,
			Origin:        req.Origin,
			OwnerPlanetId: planetID,
			AuthorId:      user.Id,
			Visibility:    AssetVisibilityPrivate,
			Status:        "draft",
			Revision:      1,
		}
		row.CreatedBy, row.UpdatedBy = user.Id, user.Id
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if !planet.IsUserID(row.Id) || !IsValidContinentID(strconv.FormatUint(row.Id, 10)) {
			return bizerr.Conflict("大陆自增编号超出用户号段")
		}
		if err := initContinentDirectory(&row); err != nil {
			return err
		}
		created = true
		return tx.Model(&row).UpdateColumn("manifest_hash", row.ManifestHash).Error
	})
	if err != nil {
		if created {
			err = errors.Join(err, os.RemoveAll(continentStorageRootDir(row.Id)))
		}
		return nil, err
	}
	return &row, nil
}

// 本人可见全部未删除大陆，其他访问者只可见已公开发布的大陆。
func ListPlanetContinents(planetID, callerID uint64) ([]terrain_domain.Continent, error) {
	if !planet.IsUserID(planetID) && !planet.IsOfficialID(planetID) {
		return nil, bizerr.Parameter("星球编号无效")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("大陆注册表未初始化")
	}
	var p planet.Planet
	if err := domain.Db.Select("id").Where("id = ? AND status = 'active'", planetID).Take(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, bizerr.NotFound("星球不存在或已停用")
		}
		return nil, err
	}
	var rows []terrain_domain.Continent
	q := domain.Db.Where("owner_planet_id = ? AND status <> 'deleted'", planetID).
		Where("(status = 'published' AND visibility = 'public') OR (author_id = ? AND author_id <> 0)", callerID)
	err := q.Order("id ASC").Find(&rows).Error
	return rows, err
}

// 校验星球归属后只读列出自己的大陆（不加写锁，避免与上传/发布争锁）。
func ListMyContinents(user *security.JwtUser) ([]terrain_domain.Continent, error) {
	if user == nil || user.Id == 0 {
		return nil, bizerr.Unauthorized()
	}
	planetID, err := resolveUserActivePlanetID(domain.Db, user.Id)
	if err != nil {
		return nil, err
	}
	var rows []terrain_domain.Continent
	err = domain.Db.Where("owner_planet_id = ? AND author_id = ? AND status <> 'deleted'", planetID, user.Id).Order("id ASC").Find(&rows).Error
	return rows, err
}

func findContinent(db *gorm.DB, id uint64) (*terrain_domain.Continent, error) {
	if db == nil {
		return nil, fmt.Errorf("大陆注册表未初始化")
	}
	var row terrain_domain.Continent
	err := db.Where("id = ? AND status <> 'deleted'", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.NotFound("大陆不存在")
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// assertContinentOwnerAccess 严格遵循全局锁序（pla_planet -> pla_terrain_continent）校验并锁定归属。
// allowArchived=false 时拦截向已归档大陆新增或修改资产。
func assertContinentOwnerAccess(tx *gorm.DB, continentID, userID uint64, allowArchived bool) (*terrain_domain.Continent, error) {
	if !planet.IsUserID(continentID) || userID == 0 {
		return nil, bizerr.Forbidden("官方大陆不可修改")
	}
	var pre terrain_domain.Continent
	err := tx.Select("id, owner_planet_id, author_id, origin, status").Where("id = ? AND status <> 'deleted'", continentID).Take(&pre).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.NotFound("大陆不存在")
	}
	if err != nil {
		return nil, err
	}
	if pre.Origin == AssetOriginOfficial || pre.AuthorId != userID {
		return nil, bizerr.Forbidden("仅大陆作者可修改")
	}
	if err := lockOwnerPlanet(tx, pre.OwnerPlanetId, userID); err != nil {
		return nil, err
	}
	row, err := findContinent(tx.Clauses(clause.Locking{Strength: "UPDATE"}), continentID)
	if err != nil {
		return nil, err
	}
	if row.Origin == AssetOriginOfficial || row.AuthorId != userID || row.OwnerPlanetId != pre.OwnerPlanetId {
		return nil, bizerr.Forbidden("仅大陆作者可修改")
	}
	if !allowArchived && row.Status == "archived" {
		return nil, bizerr.Forbidden("已归档大陆不可新增或修改资产")
	}
	return row, nil
}

// 在写事务中统一锁定并校验归属，禁止写入官方大陆或已归档大陆。
func AssertContinentWriteAccess(tx *gorm.DB, continentID, userID uint64) (*terrain_domain.Continent, error) {
	return assertContinentOwnerAccess(tx, continentID, userID, false)
}

func publicContinent(row *terrain_domain.Continent) bool {
	return row.Status == "published" && (row.Origin == AssetOriginOfficial || row.Visibility == AssetVisibilityPublic)
}

func readableContinent(id, callerID uint64) (*terrain_domain.Continent, error) {
	row, err := lookupContinent(id)
	if err != nil {
		return nil, err
	}
	if publicContinent(row) || callerID != 0 && callerID == row.AuthorId {
		return row, nil
	}
	// 归档后保留已发布星球的资源读取（使用短时缓存避免热路径全表 JSON_SEARCH），禁止新增引用。
	if row.Status == "archived" && row.Visibility == AssetVisibilityPublic {
		referenced, err := hasContinentReferencesCached(id)
		if err != nil {
			return nil, err
		}
		if referenced {
			return row, nil
		}
	}
	return nil, bizerr.Forbidden("该大陆尚未公开")
}

// 测试使用独立注册数据，生产环境始终查询主表。
var lookupContinent = func(id uint64) (*terrain_domain.Continent, error) { return findContinent(domain.Db, id) }

// 只修改允许的元数据，删除必须走引用检查。
func UpdateContinentMeta(id uint64, req UpdateContinentRequest, user *security.JwtUser) (*terrain_domain.Continent, error) {
	if user == nil || user.Id == 0 {
		return nil, bizerr.Unauthorized()
	}
	var updated *terrain_domain.Continent
	err := domain.Db.Transaction(func(tx *gorm.DB) error {
		row, err := assertContinentOwnerAccess(tx, id, user.Id, true)
		if err != nil {
			return err
		}
		wasReadable := publicContinent(row) || row.Status == "archived" && row.Visibility == AssetVisibilityPublic
		if req.Name != nil {
			row.Name = strings.TrimSpace(*req.Name)
		}
		if req.Visibility != nil {
			row.Visibility = *req.Visibility
		}
		if req.Status != nil {
			row.Status = *req.Status
		}
		if !validContinentName(row.Name) || (row.Visibility != "public" && row.Visibility != "private") || (row.Status != "draft" && row.Status != "archived" && row.Status != "published") {
			return bizerr.Parameter("大陆名称、可见性或状态无效")
		}
		if req.WorldTemplate != nil || req.PaletteGroups != nil || req.SignNames != nil {
			if row.Status == "archived" {
				return bizerr.Forbidden("已归档大陆不可修改清单元数据")
			}
			if err := validateUserContinentManifestPatch(row.Id, req); err != nil {
				return err
			}
			if req.WorldTemplate != nil {
				encoded, merr := json.Marshal(req.WorldTemplate)
				if merr != nil {
					return bizerr.Parameter("世界模板元数据序列化失败")
				}
				row.WorldTemplateMetaJson = string(encoded)
			}
		}
		if wasReadable && (row.Visibility == AssetVisibilityPrivate || row.Status == "draft") {
			referenced, err := hasContinentReferences(tx, id)
			if err != nil {
				return err
			}
			if referenced {
				return bizerr.Conflict("大陆仍有星球或模板引用，请先解除引用或保留公开归档")
			}
		}
		row.UpdatedBy = user.Id
		row.Revision++
		row.ManifestHash = ""
		updated = row
		return tx.Save(row).Error
	})
	if err == nil {
		if req.WorldTemplate != nil || req.PaletteGroups != nil || req.SignNames != nil {
			if werr := writeUserContinentManifestMeta(updated, req); werr != nil {
				log.Printf("写入大陆 %d 磁盘清单元数据失败: %v", id, werr)
				return nil, werr
			}
		}
		InvalidateContinentReferenceCache(id)
	}
	return updated, err
}

func validateUserContinentManifestPatch(continentID uint64, req UpdateContinentRequest) error {
	cid := strconv.FormatUint(continentID, 10)
	if wt := req.WorldTemplate; wt != nil {
		if strings.TrimSpace(wt.Label) == "" || utf8.RuneCountInString(wt.Label) > 64 ||
			strings.TrimSpace(wt.ActionLabel) == "" || utf8.RuneCountInString(wt.ActionLabel) > 128 ||
			utf8.RuneCountInString(wt.FocusLabel) > 64 ||
			strings.TrimSpace(wt.DefaultMaterialId) == "" || utf8.RuneCountInString(wt.DefaultMaterialId) > 64 ||
			wt.Extent[0] <= 0 || wt.Extent[0] > 4096 || wt.Extent[1] <= 0 || wt.Extent[1] > 4096 || wt.Extent[2] <= 0 || wt.Extent[2] > 4096 {
			return bizerr.Parameter("世界模板元数据无效")
		}
		if wt.PackageDataKey != "" && !terrainAssetSlugPattern.MatchString(wt.PackageDataKey) {
			return bizerr.Parameter("世界模板数据包键无效")
		}
	}
	if req.PaletteGroups != nil {
		if len(*req.PaletteGroups) > 24 {
			return bizerr.Parameter("建造菜单分组过多")
		}
		for _, g := range *req.PaletteGroups {
			if strings.TrimSpace(g.Label) == "" || utf8.RuneCountInString(g.Label) > 64 || len(g.Items) > 128 {
				return bizerr.Parameter("建造菜单分组配置无效")
			}
			for _, item := range g.Items {
				if strings.TrimSpace(item.Label) == "" || utf8.RuneCountInString(item.Label) > 64 {
					return bizerr.Parameter("建造菜单项名称无效")
				}
				wantKind := "model"
				if item.Construction {
					wantKind = "building"
				}
				if owner, kind, slug, ok := ParseContinentAssetID(item.Id); ok {
					if owner != cid || kind != wantKind || !terrainAssetSlugPattern.MatchString(slug) {
						return bizerr.Parameter("建造菜单项资产编号与大陆或类型不符")
					}
				} else if !terrainAssetSlugPattern.MatchString(item.Id) {
					return bizerr.Parameter("建造菜单项资产编号无效")
				}
			}
		}
	}
	if req.SignNames != nil {
		if len(*req.SignNames) > 1024 {
			return bizerr.Parameter("地名译名表条目过多")
		}
		for k, v := range *req.SignNames {
			if strings.TrimSpace(k) == "" || utf8.RuneCountInString(k) > 80 || strings.TrimSpace(v) == "" || utf8.RuneCountInString(v) > 120 {
				return bizerr.Parameter("地名译名条目无效")
			}
		}
	}
	return nil
}

func writeUserContinentManifestMeta(row *terrain_domain.Continent, req UpdateContinentRequest) error {
	manifestPath := filepath.Join(continentStorageRootDir(row.Id), "manifest.json")
	var m ContinentAssetManifest
	if raw, err := os.ReadFile(manifestPath); err == nil {
		_ = json.Unmarshal(raw, &m)
	}
	m.SchemaVersion = ContinentManifestSchemaVersion
	m.ContinentId = strconv.FormatUint(row.Id, 10)
	m.Name = row.Name
	m.Origin = row.Origin
	m.Revision = row.Revision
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
	if req.WorldTemplate != nil {
		wt := *req.WorldTemplate
		if wt.PackageDataKey == "" {
			wt.PackageDataKey = "world-template"
		}
		m.WorldTemplate = &wt
	}
	if req.PaletteGroups != nil {
		m.PaletteGroups = *req.PaletteGroups
	}
	if req.SignNames != nil {
		m.SignNames = *req.SignNames
	}
	encoded, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(manifestPath), 0755); err != nil {
		return err
	}
	tmp := manifestPath + ".tmp"
	if err := os.WriteFile(tmp, append(encoded, '\n'), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, manifestPath)
}

// 仅向作者展示引用目标，未公开的模板不返回内容。
type ContinentReferences struct {
	PlanetIds   []string `json:"planetIds"`   // 使用该大陆的星球
	TemplateIds []string `json:"templateIds"` // 使用该大陆的模板
	OtherCount  int      `json:"otherCount"`  // 其他资产引用
	SharedCount int64    `json:"sharedCount"` // 晋升公用的资产
	Action      string   `json:"action"`      // 实际执行时还会再次核对
}

const themeReferenceSQL = "LOCATE('\"theme\"', state_json) > 0 AND JSON_SEARCH(state_json, 'one', ?, NULL, '$.platforms[*].theme.id') IS NOT NULL"

func continentReferences(tx *gorm.DB, id uint64) (*ContinentReferences, error) {
	result := &ContinentReferences{PlanetIds: []string{}, TemplateIds: []string{}, Action: "deleted"}
	var refs []terrain_domain.AssetRef
	if err := tx.Distinct("ref_type", "ref_id").Where("(asset_id LIKE ? OR asset_id LIKE ?)", fmt.Sprintf("c%d:%%", id), fmt.Sprintf("continent:%d:%%", id)).Find(&refs).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&terrain_domain.Document{}).Where(themeReferenceSQL, strconv.FormatUint(id, 10)).Pluck("planet_id", &result.PlanetIds).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&terrain_domain.Template{}).Where("continent_id = ?", id).Pluck("id", &result.TemplateIds).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&terrain_domain.Asset{}).Where("owner_continent_id = ? AND scope = ?", id, AssetScopeShared).Count(&result.SharedCount).Error; err != nil {
		return nil, err
	}
	for _, ref := range refs {
		switch ref.RefType {
		case AssetRefTypePlanet:
			result.PlanetIds = append(result.PlanetIds, ref.RefId)
		case AssetRefTypeTemplate:
			result.TemplateIds = append(result.TemplateIds, ref.RefId)
		default:
			result.OtherCount++
		}
	}
	slices.Sort(result.PlanetIds)
	slices.Sort(result.TemplateIds)
	result.PlanetIds = slices.Compact(result.PlanetIds)
	result.TemplateIds = slices.Compact(result.TemplateIds)
	if len(result.PlanetIds)+len(result.TemplateIds)+result.OtherCount > 0 || result.SharedCount > 0 {
		result.Action = "archived"
	}
	return result, nil
}

// 作者可以在删除前核对引用详情和预计操作。
func GetContinentReferences(id uint64, user *security.JwtUser) (*ContinentReferences, error) {
	if user == nil || user.Id == 0 {
		return nil, bizerr.Unauthorized()
	}
	row, err := findContinent(domain.Db, id)
	if err != nil {
		return nil, err
	}
	if row.AuthorId != user.Id || row.Origin == AssetOriginOfficial {
		return nil, bizerr.Forbidden("仅大陆作者可查看引用")
	}
	return continentReferences(domain.Db, id)
}

// 除动态资产引用外，纯主题平台、模板与已晋升公用资产也会依赖大陆包，与 continentReferences 口径一致。
func hasContinentReferences(tx *gorm.DB, id uint64) (bool, error) {
	var count int64
	if err := tx.Model(&terrain_domain.AssetRef{}).Where("(asset_id LIKE ? OR asset_id LIKE ?)", fmt.Sprintf("c%d:%%", id), fmt.Sprintf("continent:%d:%%", id)).Count(&count).Error; err != nil || count > 0 {
		return count > 0, err
	}
	if err := tx.Model(&terrain_domain.Template{}).Where("continent_id = ?", id).Count(&count).Error; err != nil || count > 0 {
		return count > 0, err
	}
	if err := tx.Model(&terrain_domain.Asset{}).Where("owner_continent_id = ? AND scope = ?", id, AssetScopeShared).Count(&count).Error; err != nil || count > 0 {
		return count > 0, err
	}
	err := tx.Model(&terrain_domain.Document{}).Where(themeReferenceSQL, strconv.FormatUint(id, 10)).Count(&count).Error
	return count > 0, err
}

// 有引用或已晋升公用的资产必须保留物理位置。无依赖时标记删除并在提交后回收目录。
func ArchiveOrDeleteContinent(id uint64, user *security.JwtUser) (string, error) {
	return ConfirmContinentRemoval(id, user, "")
}

// 确认期间引用可能被移除，不允许将用户确认的归档变成物理删除。
func ConfirmContinentRemoval(id uint64, user *security.JwtUser, expectedAction string) (string, error) {
	if user == nil || user.Id == 0 {
		return "", bizerr.Unauthorized()
	}
	status := "archived"
	err := domain.Db.Transaction(func(tx *gorm.DB) error {
		row, err := assertContinentOwnerAccess(tx, id, user.Id, true)
		if err != nil {
			return err
		}
		refs, err := continentReferences(tx, id)
		if err != nil {
			return err
		}
		if expectedAction != "" && refs.Action != expectedAction {
			return bizerr.Conflict("大陆引用发生变化，请重新确认操作")
		}
		if refs.Action == "deleted" {
			if err := tx.Where("owner_continent_id = ?", id).Delete(&terrain_domain.Asset{}).Error; err != nil {
				return err
			}
			status = "deleted"
			row.StorageBytes = 0
		}
		row.Status = status
		row.Revision++
		row.UpdatedBy = user.Id
		row.ManifestHash = ""
		return tx.Save(row).Error
	})
	if err == nil {
		InvalidateContinentReferenceCache(id)
		if status == "deleted" {
			InvalidateDynamicAssetCache("")
			if rmErr := os.RemoveAll(continentStorageRootDir(id)); rmErr != nil {
				// 数据库删除已提交，记录日志并入队异步目录回收任务，避免遗留孤立目录且不向客户端误报 500。
				log.Printf("删除大陆 %d 磁盘目录失败，已入队异步回收: %v", id, rmErr)
				EnqueueContinentDirCleanup(id)
			}
		}
	}
	return status, err
}

// 计入当前版本的原件与各衍生文件。历史版本按快照宽限期回收，不重复占用逻辑配额。
func assetStorageBytes(row terrain_domain.Asset) (int64, error) {
	bytes := int64(row.FileBytes)
	seen := map[string]bool{row.FilePath: true}
	root, _ := resolveAssetStorageRoot(row.OwnerContinentId)
	for _, rel := range []string{row.Lod1FilePath, row.Lod2FilePath, row.NormalFilePath, row.Ktx2FilePath, row.DataFilePath} {
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return 0, err
		}
		bytes += info.Size()
	}
	return bytes, nil
}

// 上传、优化、晋升和回收共用修订及配额更新。正增量在星球行锁内核算。
func changeContinentUsage(tx *gorm.DB, before, after terrain_domain.Asset) error {
	id := before.OwnerContinentId
	if id == 0 {
		id = after.OwnerContinentId
	}
	if id == 0 {
		return nil
	}
	row, err := findContinent(tx.Clauses(clause.Locking{Strength: "UPDATE"}), id)
	if err != nil {
		return err
	}
	oldSize, err := assetStorageBytes(before)
	if err != nil {
		return err
	}
	newSize, err := assetStorageBytes(after)
	if err != nil {
		return err
	}
	delta := newSize - oldSize
	if delta > 0 {
		if err := lockOwnerPlanet(tx, row.OwnerPlanetId, row.AuthorId); err != nil {
			return err
		}
		if err := checkPlanetQuota(tx, row.OwnerPlanetId, uint64(delta), false); err != nil {
			return err
		}
	}
	return tx.Model(row).Updates(map[string]any{"storage_bytes": max(0, int64(row.StorageBytes)+delta), "revision": gorm.Expr("revision + 1"), "manifest_hash": ""}).Error
}
