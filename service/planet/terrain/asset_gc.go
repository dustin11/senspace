package terrain

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"senspace/domain"
	"senspace/domain/planet/planet"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/domain/task"
	"senspace/pkg/bizerr"
	"senspace/service/task_service"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AssetRefTypePlanet    = "planet"
	AssetRefTypeTemplate  = "template"
	AssetRefTypeContinent = "continent"

	terrainAssetGCBizType = "terrain_asset_gc"
	// DefaultContinentAssetGCGrace 大陆私有资产引用归零后的默认延迟回收宽限期（7 天）。
	DefaultContinentAssetGCGrace = 7 * 24 * time.Hour
)

type terrainAssetGCPayload struct {
	AssetId          string `json:"assetId,omitempty"`
	OwnerContinentId string `json:"ownerContinentId,omitempty"`
	CleanupContinent bool   `json:"cleanupContinent,omitempty"`
}

func init() {
	task_service.RegisterHandler(task.TypeTerrainAssetGC, runTerrainAssetGCTask)
	task_service.RegisterDeleteHandler(task.TypeTerrainAssetGC, deleteTerrainAssetGCTask)
	task_service.RegisterAccessChecker(task.TypeTerrainAssetGC, checkTerrainAssetGCAccess)
}

func deleteTerrainAssetGCTask(_ *task.AsyncTask) error {
	return nil
}

func checkTerrainAssetGCAccess(_ *task.AsyncTask, _ uint64) error {
	return bizerr.Forbidden("系统自动回收任务不可手动操作")
}

// ExtractReferencedAssetIDsFromTerrainJSON 扫描地形状态或模板包 JSON 中引用的所有公用动态与大陆私有资产 ID（已去重与归一化）。
func ExtractReferencedAssetIDsFromTerrainJSON(raw []byte) []string {
	var doc struct {
		Platform *struct {
			MaterialId string `json:"materialId"`
			Fence      *struct {
				MaterialId string `json:"materialId"`
			} `json:"fence"`
			SurfaceBlend *struct {
				Base  string `json:"base"`
				Steep *struct {
					MaterialId string `json:"materialId"`
				} `json:"steep"`
				Highland *struct {
					MaterialId string `json:"materialId"`
				} `json:"highland"`
				Lowland *struct {
					MaterialId string `json:"materialId"`
				} `json:"lowland"`
				WaterEdge *struct {
					MaterialId string `json:"materialId"`
				} `json:"waterEdge"`
			} `json:"surfaceBlend"`
			Mountains []struct {
				Texture string `json:"texture"`
				Caves   []struct {
					Texture      string `json:"texture"`
					FloorTexture string `json:"floorTexture"`
				} `json:"caves"`
			} `json:"mountains"`
		} `json:"platform"`
		Platforms []struct {
			MaterialId string `json:"materialId"`
			Fence      *struct {
				MaterialId string `json:"materialId"`
			} `json:"fence"`
			SurfaceBlend *struct {
				Base  string `json:"base"`
				Steep *struct {
					MaterialId string `json:"materialId"`
				} `json:"steep"`
				Highland *struct {
					MaterialId string `json:"materialId"`
				} `json:"highland"`
				Lowland *struct {
					MaterialId string `json:"materialId"`
				} `json:"lowland"`
				WaterEdge *struct {
					MaterialId string `json:"materialId"`
				} `json:"waterEdge"`
			} `json:"surfaceBlend"`
			Mountains []struct {
				Texture string `json:"texture"`
				Caves   []struct {
					Texture      string `json:"texture"`
					FloorTexture string `json:"floorTexture"`
				} `json:"caves"`
			} `json:"mountains"`
		} `json:"platforms"`
		Objects []struct {
			PresetId   string `json:"presetId"`
			MaterialId string `json:"materialId"`
		} `json:"objects"`
		Prefabs []struct {
			Parts []struct {
				PresetId   string `json:"presetId"`
				MaterialId string `json:"materialId"`
			} `json:"parts"`
		} `json:"prefabs"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	set := map[string]struct{}{}
	add := func(id string) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || !IsAnyDynamicTerrainAssetID(trimmed) {
			return
		}
		set[NormalizeAnyDynamicAssetID(trimmed)] = struct{}{}
	}
	scanPlatform := func(
		materialId string,
		fenceMat string,
		blend *struct {
			Base  string `json:"base"`
			Steep *struct {
				MaterialId string `json:"materialId"`
			} `json:"steep"`
			Highland *struct {
				MaterialId string `json:"materialId"`
			} `json:"highland"`
			Lowland *struct {
				MaterialId string `json:"materialId"`
			} `json:"lowland"`
			WaterEdge *struct {
				MaterialId string `json:"materialId"`
			} `json:"waterEdge"`
		},
		mountains []struct {
			Texture string `json:"texture"`
			Caves   []struct {
				Texture      string `json:"texture"`
				FloorTexture string `json:"floorTexture"`
			} `json:"caves"`
		},
	) {
		add(materialId)
		add(fenceMat)
		if blend != nil {
			add(blend.Base)
			if blend.Steep != nil {
				add(blend.Steep.MaterialId)
			}
			if blend.Highland != nil {
				add(blend.Highland.MaterialId)
			}
			if blend.Lowland != nil {
				add(blend.Lowland.MaterialId)
			}
			if blend.WaterEdge != nil {
				add(blend.WaterEdge.MaterialId)
			}
		}
		for _, m := range mountains {
			add(m.Texture)
			for _, c := range m.Caves {
				add(c.Texture)
				add(c.FloorTexture)
			}
		}
	}
	if doc.Platform != nil {
		fenceMat := ""
		if doc.Platform.Fence != nil {
			fenceMat = doc.Platform.Fence.MaterialId
		}
		scanPlatform(doc.Platform.MaterialId, fenceMat, doc.Platform.SurfaceBlend, doc.Platform.Mountains)
	}
	for _, p := range doc.Platforms {
		fenceMat := ""
		if p.Fence != nil {
			fenceMat = p.Fence.MaterialId
		}
		scanPlatform(p.MaterialId, fenceMat, p.SurfaceBlend, p.Mountains)
	}
	for _, obj := range doc.Objects {
		add(obj.PresetId)
		add(obj.MaterialId)
	}
	for _, prefab := range doc.Prefabs {
		for _, part := range prefab.Parts {
			add(part.PresetId)
			add(part.MaterialId)
		}
	}
	if len(set) == 0 {
		return nil
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// SyncAssetRefsForTarget 在事务内原子同步某个星球或大陆模板的资产引用集合，返回引用数刚归零的大陆私有资产列表供延迟 GC 入队。
func SyncAssetRefsForTarget(tx *gorm.DB, refType, refID string, assetIDs []string) ([]string, error) {
	if tx == nil || strings.TrimSpace(refType) == "" || strings.TrimSpace(refID) == "" {
		return nil, nil
	}
	var existingRefs []terrain_domain.AssetRef
	if err := tx.Where("ref_type = ? AND ref_id = ?", refType, refID).Find(&existingRefs).Error; err != nil {
		return nil, err
	}
	oldSet := make(map[string]struct{}, len(existingRefs))
	for _, r := range existingRefs {
		oldSet[r.AssetId] = struct{}{}
	}

	newSet := make(map[string]struct{}, len(assetIDs))
	for _, rawID := range assetIDs {
		normalized := NormalizeAnyDynamicAssetID(rawID)
		if IsAnyDynamicTerrainAssetID(normalized) {
			newSet[normalized] = struct{}{}
		}
	}

	// 解析待引用资产的物理行（支持大陆 Kit 包内子部件映射到对应 pack 资产 ID）。
	resolvedNew := make(map[string]string, len(newSet))
	if len(newSet) > 0 {
		idsSlice := make([]string, 0, len(newSet))
		for id := range newSet {
			idsSlice = append(idsSlice, id)
		}
		var rows []terrain_domain.Asset
		if err := tx.Select("id, content_hash").Where("id IN ?", idsSlice).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			resolvedNew[r.Id] = r.ContentHash
		}
		// 对未直接命中单行的 continent:<cid>:model:<slug>，自动回查该大陆 Kit 包并登记对 pack 资产的引用。
		unresolvedByContinent := map[string][]string{}
		for id := range newSet {
			if _, ok := resolvedNew[id]; ok {
				continue
			}
			if cid, assetType, slug, ok := ParseContinentAssetID(id); ok && assetType == "model" {
				unresolvedByContinent[cid] = append(unresolvedByContinent[cid], slug)
			}
		}
		for cid, slugs := range unresolvedByContinent {
			ownerID, perr := ParseContinentID(cid)
			if perr != nil {
				continue
			}
			// 晋升公用后的 Kit 包仍保留 owner_continent_id，不能叠加 scope='continent' 过滤，否则子部件引用追踪中断。
			var packs []terrain_domain.Asset
			if err := tx.Select("id, content_hash, meta_json").
				Where("owner_continent_id = ? AND pack_id <> '' AND status = ?",
					ownerID, AssetStatusReady).
				Find(&packs).Error; err != nil {
				return nil, err
			}
			for _, pack := range packs {
				for _, slug := range slugs {
					if packMetaContainsItem(pack.MetaJson, slug) {
						resolvedNew[pack.Id] = pack.ContentHash
						break
					}
				}
			}
		}
	}

	// 删除不再被引用的旧记录。
	removedIDs := make([]string, 0)
	for oldID := range oldSet {
		if _, stillUsed := resolvedNew[oldID]; !stillUsed {
			removedIDs = append(removedIDs, oldID)
		}
	}
	if len(removedIDs) > 0 {
		if err := tx.Where("ref_type = ? AND ref_id = ? AND asset_id IN ?", refType, refID, removedIDs).
			Delete(&terrain_domain.AssetRef{}).Error; err != nil {
			return nil, err
		}
	}

	// 写入或刷新当前引用记录。
	now := time.Now()
	for assetID, hash := range resolvedNew {
		if _, exists := oldSet[assetID]; exists {
			if err := tx.Model(&terrain_domain.AssetRef{}).
				Where("asset_id = ? AND ref_type = ? AND ref_id = ?", assetID, refType, refID).
				Updates(map[string]any{"content_hash": hash, "updated_at": now}).Error; err != nil {
				return nil, err
			}
			continue
		}
		ref := terrain_domain.AssetRef{
			AssetId:     assetID,
			ContentHash: hash,
			RefType:     refType,
			RefId:       refID,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := tx.Create(&ref).Error; err != nil {
			return nil, err
		}
	}

	// 检查刚解除引用的资产是否已彻底归零，仅对非官方大陆私有资产返回待 GC 候选。
	if len(removedIDs) == 0 {
		return nil, nil
	}
	var orphanCandidates []string
	for _, id := range removedIDs {
		var remaining int64
		if err := tx.Model(&terrain_domain.AssetRef{}).Where("asset_id = ?", id).Count(&remaining).Error; err != nil {
			return nil, err
		}
		if remaining > 0 {
			continue
		}
		var asset terrain_domain.Asset
		if err := tx.Select("id, scope, origin").Where("id = ?", id).First(&asset).Error; err == nil {
			if asset.Scope == AssetScopeContinent && asset.Origin != AssetOriginOfficial {
				orphanCandidates = append(orphanCandidates, asset.Id)
			}
		}
	}
	return orphanCandidates, nil
}

// EnqueueDelayedAssetGC 复用现有 sys_async_task 入队延迟垃圾回收任务，到期复查引用仍归零才清理磁盘文件。
func EnqueueDelayedAssetGC(assetIDs []string, delay time.Duration) {
	if domain.Db == nil || len(assetIDs) == 0 {
		return
	}
	if delay < 0 {
		delay = 0
	}
	notBefore := time.Now().Add(delay)
	for _, assetID := range assetIDs {
		trimmed := strings.TrimSpace(assetID)
		if trimmed == "" {
			continue
		}
		cid, _, _, _ := ParseContinentAssetID(trimmed)
		if _, err := task_service.Enqueue(task_service.EnqueueRequest{
			TaskType:  task.TypeTerrainAssetGC,
			TaskKey:   trimmed,
			BizType:   terrainAssetGCBizType,
			BizName:   trimmed,
			DedupeKey: "terrain-asset-gc:" + trimmed,
			Payload: terrainAssetGCPayload{
				AssetId:          trimmed,
				OwnerContinentId: cid,
			},
			Priority:  200,
			MaxRetry:  2,
			NotBefore: &notBefore,
		}); err != nil {
			log.Printf("地形资产 %s 回收任务入队失败: %v", trimmed, err)
		}
	}
}

// EnqueueContinentDirCleanup 在大陆已逻辑删除但磁盘清理失败时入队异步重试，复用 sys_async_task。
func EnqueueContinentDirCleanup(continentID uint64) {
	if domain.Db == nil || !planet.IsUserID(continentID) {
		return
	}
	cid := strconv.FormatUint(continentID, 10)
	if _, err := task_service.Enqueue(task_service.EnqueueRequest{
		TaskType:  task.TypeTerrainAssetGC,
		TaskKey:   "continent-dir:" + cid,
		BizType:   terrainAssetGCBizType,
		BizName:   "continent-dir:" + cid,
		DedupeKey: "terrain-continent-gc:" + cid,
		Payload: terrainAssetGCPayload{
			OwnerContinentId: cid,
			CleanupContinent: true,
		},
		Priority: 150,
		MaxRetry: 5,
	}); err != nil {
		log.Printf("大陆 %s 目录清理任务入队失败: %v", cid, err)
	}
}

// CollectDeletedContinentDir 二次核对数据库确认为已删除的用户大陆后，安全回收残留目录。
func CollectDeletedContinentDir(continentID uint64) error {
	if domain.Db == nil || !planet.IsUserID(continentID) {
		return nil
	}
	var row terrain_domain.Continent
	err := domain.Db.Select("id, origin, status").Where("id = ?", continentID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if row.Origin == AssetOriginOfficial || row.Status != "deleted" {
		return nil
	}
	return os.RemoveAll(continentStorageRootDir(continentID))
}

func runTerrainAssetGCTask(item *task.AsyncTask) error {
	if item == nil || domain.Db == nil {
		return nil
	}
	var payload terrainAssetGCPayload
	if err := json.Unmarshal([]byte(item.PayloadJson), &payload); err != nil {
		return fmt.Errorf("%w: 资产回收任务载荷无效", task_service.ErrPermanentFailure)
	}
	if payload.CleanupContinent {
		cid, err := ParseContinentID(payload.OwnerContinentId)
		if err != nil {
			return fmt.Errorf("%w: 大陆目录回收编号无效", task_service.ErrPermanentFailure)
		}
		return CollectDeletedContinentDir(cid)
	}
	if payload.AssetId == "" {
		return fmt.Errorf("%w: 资产回收任务载荷无效", task_service.ErrPermanentFailure)
	}
	_, err := CollectOrphanContinentAssetIfUnreferenced(payload.AssetId)
	return err
}

// CollectOrphanContinentAssetIfUnreferenced 在事务锁下二次确认非官方大陆私有资产引用仍为 0，确认后原子清理记录与磁盘文件。
// 严格遵循 pla_planet -> pla_terrain_continent -> pla_terrain_asset 锁序。
func CollectOrphanContinentAssetIfUnreferenced(assetID string) (bool, error) {
	if domain.Db == nil || strings.TrimSpace(assetID) == "" {
		return false, nil
	}
	var pre terrain_domain.Asset
	if err := domain.Db.Select("id, scope, origin, owner_continent_id").Where("id = ?", assetID).First(&pre).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if pre.Scope != AssetScopeContinent || pre.Origin == AssetOriginOfficial || !planet.IsUserID(pre.OwnerContinentId) {
		return false, nil
	}
	var deleted terrain_domain.Asset
	collected := false

	err := domain.Db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockContinentHierarchyForSystem(tx, pre.OwnerContinentId); err != nil {
			if bizerr.IsKind(err, bizerr.KindNotFound) {
				return nil
			}
			return err
		}
		var row terrain_domain.Asset
		ferr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", assetID).First(&row).Error
		if errors.Is(ferr, gorm.ErrRecordNotFound) {
			return nil
		}
		if ferr != nil {
			return ferr
		}
		// 官方大陆与公用资产池永不被自动引用归零 GC 删除。
		if row.Scope != AssetScopeContinent || row.Origin == AssetOriginOfficial || !planet.IsUserID(row.OwnerContinentId) {
			return nil
		}
		var refCount int64
		if err := tx.Model(&terrain_domain.AssetRef{}).Where("asset_id = ?", row.Id).Count(&refCount).Error; err != nil {
			return err
		}
		if refCount > 0 {
			return nil
		}
		if err := changeContinentUsage(tx, row, terrain_domain.Asset{}); err != nil {
			return err
		}
		deleted = row
		if err := tx.Delete(&row).Error; err != nil {
			return err
		}
		collected = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if collected {
		InvalidateDynamicAssetCache(assetID)
		InvalidateContinentReferenceCache(deleted.OwnerContinentId)
		return true, reconcileAssetFiles(deleted, nil)
	}
	return collected, nil
}

// HasAssetRef 检查资产是否仍被任一星球或模板引用。
func HasAssetRef(assetID string) bool {
	if domain.Db == nil || assetID == "" {
		return false
	}
	var count int64
	err := domain.Db.Model(&terrain_domain.AssetRef{}).
		Where("asset_id = ?", assetID).Count(&count).Error
	return err == nil && count > 0
}

// 私有大陆的单资产接口与清单采用同一读权限。晋升后按公用资产授权。
func IsAssetReadableByCaller(row terrain_domain.Asset, callerUserID uint64) bool {
	if row.Scope == AssetScopeContinent {
		_, err := readableContinent(row.OwnerContinentId, callerUserID)
		return err == nil
	}
	return row.Visibility == "" || row.Visibility == AssetVisibilityPublic || row.Origin == AssetOriginOfficial || (callerUserID != 0 && row.AuthorId == callerUserID) || HasAssetRef(row.Id)
}

// 只允许已发布的公开大陆和官方大陆；requirePublic=false 时允许作者在未上架草稿模板中引用本人私有/草稿大陆。
// 公开星球与上架模板强制要求大陆已公开且已发布，防止访客访问时全部 403。
func checkContinentReference(tx *gorm.DB, id, userID uint64, forTemplate bool, targetID string, requirePublic bool) error {
	row, err := findContinent(tx.Clauses(clause.Locking{Strength: "SHARE"}), id)
	if err != nil {
		return err
	}
	// 归档后只能在原来的星球或模板上延续依赖，作者也不能在新目标上添加。
	if row.Status == "archived" {
		if targetID == "" || row.Visibility != AssetVisibilityPublic && row.AuthorId != userID {
			return bizerr.Forbidden("已归档大陆不能新增引用")
		}
		if requirePublic && row.Visibility != AssetVisibilityPublic {
			return bizerr.Forbidden("已归档私有大陆不能用于公开目标")
		}
		var count int64
		refType := AssetRefTypePlanet
		if forTemplate {
			refType = AssetRefTypeTemplate
		}
		if err := tx.Model(&terrain_domain.AssetRef{}).Where("ref_type = ? AND ref_id = ? AND asset_id LIKE ?", refType, targetID, fmt.Sprintf("continent:%d:%%", id)).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			q := tx.Model(&terrain_domain.Document{}).Where("planet_id = ?", targetID).Where(themeReferenceSQL, fmt.Sprint(id))
			if forTemplate {
				q = tx.Model(&terrain_domain.Template{}).Where("id = ? AND continent_id = ?", targetID, id)
			}
			if err := q.Count(&count).Error; err != nil {
				return err
			}
		}
		if count > 0 {
			return nil
		}
		return bizerr.Forbidden("已归档大陆不能新增引用")
	}
	if row.AuthorId == userID && userID != 0 {
		if requirePublic && !publicContinent(row) {
			return bizerr.Conflict("大陆尚未公开发布，请先设为公开并发布后再保存")
		}
		return nil
	}
	if !publicContinent(row) {
		return bizerr.Forbidden("不能引用未公开的大陆")
	}
	if row.Origin == AssetOriginOfficial {
		return nil
	}
	var licenses []string
	if err := tx.Model(&terrain_domain.Template{}).Where("continent_id = ? AND status = ?", id, TemplateStatusPublished).Pluck("license", &licenses).Error; err != nil {
		return err
	}
	for _, license := range licenses {
		if license == TemplateLicenseRemixable || !forTemplate && license != TemplateLicenseViewOnly {
			return nil
		}
	}
	if len(licenses) > 0 {
		return bizerr.Forbidden("大陆模板未授权该用途")
	}
	return nil
}

// 按大陆合并权限查询，兼容离线清单及 Kit 子部件。公用晋升资产（含晋升 Kit 包内子部件）不再依赖大陆可见性。
// 所有涉及大陆按编号升序加共享锁，避免并发引用多个大陆时锁序冲突。
func validateAssetReferences(tx *gorm.DB, assetIDs []string, callerUserID uint64, forTemplate bool, targetID string, requirePublic bool) error {
	if len(assetIDs) == 0 {
		return nil
	}
	var rows []terrain_domain.Asset
	if err := tx.Where("id IN ?", assetIDs).Find(&rows).Error; err != nil {
		return err
	}
	byID := make(map[string]terrain_domain.Asset, len(rows))
	for _, row := range rows {
		byID[row.Id] = row
	}
	sharedPacksByContinent := map[uint64][]terrain_domain.Asset{}
	loadSharedPacks := func(owner uint64) ([]terrain_domain.Asset, error) {
		if cached, ok := sharedPacksByContinent[owner]; ok {
			return cached, nil
		}
		var packs []terrain_domain.Asset
		if err := tx.Select("id, scope, visibility, author_id, origin, meta_json").
			Where("owner_continent_id = ? AND scope = ? AND kind = ? AND pack_id <> '' AND status = ?",
				owner, AssetScopeShared, AssetKindModel, AssetStatusReady).
			Find(&packs).Error; err != nil {
			return nil, err
		}
		sharedPacksByContinent[owner] = packs
		return packs, nil
	}
	needCheck := map[uint64]struct{}{}
	for _, id := range assetIDs {
		if row, found := byID[id]; found && row.Scope != AssetScopeContinent {
			if row.Visibility == AssetVisibilityPrivate && row.AuthorId != callerUserID && row.Origin != AssetOriginOfficial {
				return bizerr.Forbidden("包含无权引用的私有资产: " + id)
			}
			continue
		}
		cid, assetType, slug, ok := ParseContinentAssetID(id)
		if !ok {
			continue
		}
		owner, err := ParseContinentID(cid)
		if err != nil {
			return err
		}
		if assetType == "model" {
			packs, err := loadSharedPacks(owner)
			if err != nil {
				return err
			}
			promotedMatch := false
			for _, pack := range packs {
				if packMetaContainsItem(pack.MetaJson, slug) {
					if pack.Visibility == AssetVisibilityPrivate && pack.AuthorId != callerUserID && pack.Origin != AssetOriginOfficial {
						return bizerr.Forbidden("包含无权引用的私有资产: " + id)
					}
					promotedMatch = true
					break
				}
			}
			if promotedMatch {
				continue
			}
		}
		needCheck[owner] = struct{}{}
	}
	if len(needCheck) == 0 {
		return nil
	}
	continentIDs := make([]uint64, 0, len(needCheck))
	for owner := range needCheck {
		continentIDs = append(continentIDs, owner)
	}
	slices.Sort(continentIDs)
	for _, owner := range continentIDs {
		if err := checkContinentReference(tx, owner, callerUserID, forTemplate, targetID, requirePublic); err != nil {
			return err
		}
	}
	return nil
}

// 校验星球或模板是否可以引用指定资产集合。
func ValidateReferencedAssetsWritableByUser(assetIDs []string, callerUserID uint64, forTemplatePublish bool) error {
	return validateAssetReferences(domain.Db, assetIDs, callerUserID, forTemplatePublish, "", true)
}
