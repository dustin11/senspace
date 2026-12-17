package terrain

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"senspace/domain"
	"senspace/domain/ds"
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
	AssetId          string `json:"assetId"`
	OwnerContinentId string `json:"ownerContinentId,omitempty"`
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
			MaterialId   string `json:"materialId"`
			Fence        *struct{ MaterialId string `json:"materialId"` } `json:"fence"`
			SurfaceBlend *struct {
				Base      string `json:"base"`
				Steep     *struct{ MaterialId string `json:"materialId"` } `json:"steep"`
				Highland  *struct{ MaterialId string `json:"materialId"` } `json:"highland"`
				Lowland   *struct{ MaterialId string `json:"materialId"` } `json:"lowland"`
				WaterEdge *struct{ MaterialId string `json:"materialId"` } `json:"waterEdge"`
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
			MaterialId   string `json:"materialId"`
			Fence        *struct{ MaterialId string `json:"materialId"` } `json:"fence"`
			SurfaceBlend *struct {
				Base      string `json:"base"`
				Steep     *struct{ MaterialId string `json:"materialId"` } `json:"steep"`
				Highland  *struct{ MaterialId string `json:"materialId"` } `json:"highland"`
				Lowland   *struct{ MaterialId string `json:"materialId"` } `json:"lowland"`
				WaterEdge *struct{ MaterialId string `json:"materialId"` } `json:"waterEdge"`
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
			Base      string `json:"base"`
			Steep     *struct{ MaterialId string `json:"materialId"` } `json:"steep"`
			Highland  *struct{ MaterialId string `json:"materialId"` } `json:"highland"`
			Lowland   *struct{ MaterialId string `json:"materialId"` } `json:"lowland"`
			WaterEdge *struct{ MaterialId string `json:"materialId"` } `json:"waterEdge"`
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
			var packs []terrain_domain.Asset
			if err := tx.Select("id, content_hash, meta_json").
				Where("scope = ? AND owner_continent_id = ? AND pack_id <> '' AND status = ?",
					AssetScopeContinent, cid, AssetStatusReady).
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
		_, _ = task_service.Enqueue(task_service.EnqueueRequest{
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
		})
	}
}

func runTerrainAssetGCTask(item *task.AsyncTask) error {
	if item == nil || domain.Db == nil {
		return nil
	}
	var payload terrainAssetGCPayload
	if err := json.Unmarshal([]byte(item.PayloadJson), &payload); err != nil || payload.AssetId == "" {
		return fmt.Errorf("%w: 资产回收任务载荷无效", task_service.ErrPermanentFailure)
	}
	_, err := CollectOrphanContinentAssetIfUnreferenced(payload.AssetId)
	return err
}

// CollectOrphanContinentAssetIfUnreferenced 在事务锁下二次确认非官方大陆私有资产引用仍为 0，确认后原子清理记录与磁盘文件。
func CollectOrphanContinentAssetIfUnreferenced(assetID string) (bool, error) {
	if domain.Db == nil || strings.TrimSpace(assetID) == "" {
		return false, nil
	}
	var pathsToRemove []string
	var removeDir string
	collected := false

	err := domain.Db.Transaction(func(tx *gorm.DB) error {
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
		if row.Scope != AssetScopeContinent || row.Origin == AssetOriginOfficial {
			return nil
		}
		var refCount int64
		if err := tx.Model(&terrain_domain.AssetRef{}).Where("asset_id = ?", row.Id).Count(&refCount).Error; err != nil {
			return err
		}
		if refCount > 0 {
			return nil
		}
		for _, rel := range []string{row.FilePath, row.Lod1FilePath, row.Lod2FilePath, row.Ktx2FilePath, row.NormalFilePath, row.DataFilePath} {
			cleaned := strings.TrimLeft(filepath.ToSlash(strings.TrimSpace(rel)), "/")
			if cleaned != "" && !strings.Contains(cleaned, "..") {
				pathsToRemove = append(pathsToRemove, filepath.Join(ds.TerrainAssetsRoot(), filepath.FromSlash(cleaned)))
			}
		}
		if row.OwnerContinentId != "" {
			var remainingInContinent int64
			_ = tx.Model(&terrain_domain.Asset{}).
				Where("scope = ? AND owner_continent_id = ? AND id <> ?", AssetScopeContinent, row.OwnerContinentId, row.Id).
				Count(&remainingInContinent).Error
			if remainingInContinent == 0 {
				removeDir = continentStorageRootDir(row.OwnerContinentId)
			}
		}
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
		for _, full := range pathsToRemove {
			_ = os.Remove(full)
		}
		if removeDir != "" {
			_ = os.RemoveAll(removeDir)
		}
		InvalidateDynamicAssetCache(assetID)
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

// IsAssetReadableByCaller 校验请求者是否可读取该资产文件/元数据：
// 公用公开资产与官方大陆资产对全部访客放行；私有大陆资产仅对作者或已被已发布星球/大陆模板引用时放行。
func IsAssetReadableByCaller(row terrain_domain.Asset, callerUserID uint64) bool {
	if row.Visibility == "" || row.Visibility == AssetVisibilityPublic {
		return true
	}
	if row.Origin == AssetOriginOfficial {
		return true
	}
	if callerUserID != 0 && row.AuthorId == callerUserID {
		return true
	}
	if HasAssetRef(row.Id) {
		return true
	}
	// 若归属大陆已发布为公开模板，也放行该大陆私有资产加载。
	if row.Scope == AssetScopeContinent && row.OwnerContinentId != "" && domain.Db != nil {
		var pubCount int64
		err := domain.Db.Model(&terrain_domain.Template{}).
			Where("(id = ? OR theme_id = ?) AND status = ?", row.OwnerContinentId, row.OwnerContinentId, TemplateStatusPublished).
			Count(&pubCount).Error
		if err == nil && pubCount > 0 {
			return true
		}
	}
	return false
}

// ValidateReferencedAssetsWritableByUser 校验当前写入方（星球保存或模板发布）是否有权引用文档内的动态／大陆私有资产：
// 1. 官方资产、公开／公用资产、以及资产原作者本人始终放行；
// 2. 他人大陆私有资产仅在归属大陆已发布并授予对应许可时放行（星球使用需 != view-only，模板二创需 == remixable），
//    彻底杜绝跨用户盗用未公开或仅参观大陆的私有模型／贴图。
func ValidateReferencedAssetsWritableByUser(assetIDs []string, callerUserID uint64, forTemplatePublish bool) error {
	if len(assetIDs) == 0 || domain.Db == nil {
		return nil
	}
	cleanSet := make(map[string]struct{}, len(assetIDs))
	cleanIDs := make([]string, 0, len(assetIDs))
	for _, raw := range assetIDs {
		norm := NormalizeAnyDynamicAssetID(raw)
		if norm == "" || !IsAnyDynamicTerrainAssetID(norm) {
			continue
		}
		if _, dup := cleanSet[norm]; dup {
			continue
		}
		cleanSet[norm] = struct{}{}
		cleanIDs = append(cleanIDs, norm)
	}
	if len(cleanIDs) == 0 {
		return nil
	}

	var rows []terrain_domain.Asset
	if err := domain.Db.Where("id IN ?", cleanIDs).Find(&rows).Error; err != nil {
		return err
	}
	rowByID := make(map[string]terrain_domain.Asset, len(rows))
	for _, r := range rows {
		rowByID[r.Id] = r
	}

	// 按大陆缓存授权查询结果，避免同一大陆多资产重复查表。
	continentAllowedCache := map[string]bool{}
	canUseContinentPrivate := func(continentID string) bool {
		cid := NormalizeContinentID(continentID)
		if cid == "" {
			return false
		}
		if allowed, cached := continentAllowedCache[cid]; cached {
			return allowed
		}
		var count int64
		q := domain.Db.Model(&terrain_domain.Template{}).
			Where("(id = ? OR theme_id = ?) AND status = ?", cid, cid, TemplateStatusPublished)
		if forTemplatePublish {
			q = q.Where("license = ?", TemplateLicenseRemixable)
		} else {
			q = q.Where("license <> ?", TemplateLicenseViewOnly)
		}
		err := q.Count(&count).Error
		allowed := err == nil && count > 0
		continentAllowedCache[cid] = allowed
		return allowed
	}

	checkRowWritable := func(row terrain_domain.Asset) bool {
		if row.Origin == AssetOriginOfficial {
			return true
		}
		if row.Visibility == "" || row.Visibility == AssetVisibilityPublic {
			return true
		}
		if callerUserID != 0 && row.AuthorId == callerUserID {
			return true
		}
		if row.Scope == AssetScopeContinent && row.OwnerContinentId != "" {
			return canUseContinentPrivate(row.OwnerContinentId)
		}
		return false
	}

	for _, id := range cleanIDs {
		if row, found := rowByID[id]; found {
			if !checkRowWritable(row) {
				return bizerr.Forbidden("包含无权引用的他人大陆私有资产: " + id)
			}
			continue
		}
		// 未直接命中单资产行时，检查是否归属于大陆多节点 Kit 包或离线官方清单。
		cid, assetType, slug, ok := ParseContinentAssetID(id)
		if !ok {
			continue
		}
		if diskManifest, derr := readDiskContinentManifest(cid); derr == nil && diskManifest != nil {
			if diskManifest.Origin == AssetOriginOfficial {
				continue
			}
			if !canUseContinentPrivate(cid) {
				return bizerr.Forbidden("包含无权引用的他人大陆私有资产: " + id)
			}
			continue
		}
		if assetType == "model" {
			var packs []terrain_domain.Asset
			if perr := domain.Db.
				Where("scope = ? AND owner_continent_id = ? AND kind = ? AND pack_id <> '' AND status = ?",
					AssetScopeContinent, cid, AssetKindModel, AssetStatusReady).
				Find(&packs).Error; perr == nil {
				for _, pack := range packs {
					if packMetaContainsItem(pack.MetaJson, slug) {
						if !checkRowWritable(pack) {
							return bizerr.Forbidden("包含无权引用的他人大陆私有资产: " + id)
						}
						break
					}
				}
			}
		}
	}
	return nil
}
