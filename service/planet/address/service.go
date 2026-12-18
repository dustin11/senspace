package address

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"senspace/domain"
	address_domain "senspace/domain/planet/address"
	"senspace/pkg/bizerr"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SyncEntry 描述一次地形或道路发布投影到空间地址索引表的单条记录。
type SyncEntry struct {
	EntityKind   address_domain.SpatialAddressEntityKind
	EntityUid    string
	ParentUid    string
	ContinentUid string
	RoadUid      string
	Code         string
	Name         string
	Floor        int
	AnchorX      float64
	AnchorY      float64
	AnchorZ      float64
	BoundsJson   string
}

// ListFilter 空间地址列表查询过滤条件。
type ListFilter struct {
	EntityKind   string
	ContinentUid string
	Query        string
}

// ReconcilePlan 描述一次按域投影同步的增删改计划，便于纯单测验证。
type ReconcilePlan struct {
	ToDelete []uint64
	// ToStageUniqueKey 记录更新期间涉及 (parent_uid, code) 唯一键变更的已有行 ID，
	// 执行正式更新前须先暂存到不冲突的临时占位编号，防止 MySQL 单语句校验触发 1062 唯一键冲突。
	ToStageUniqueKey []uint64
	ToUpdate         []address_domain.SpatialAddress
	ToInsert         []address_domain.SpatialAddress
}

// temporaryReconcileCode 生成事务内两阶段更新使用的临时唯一编号。
// 合法空间编号最长 16 位，而该占位码长度 >=17 且 <=64，且按主键 id 唯一，数学上绝不与任何合法编号或其他暂存行冲突。
func temporaryReconcileCode(id uint64) string {
	return fmt.Sprintf("__reconcile_tmp_%d", id)
}

// FormatFullAddress 按 5 级空间层级拼装完整可读地址（P10001/C01/R001/B001/101）。
func FormatFullAddress(
	planetId int,
	kind address_domain.SpatialAddressEntityKind,
	code string,
	continentCode string,
	roadCode string,
	buildingCode string,
) string {
	parts := []string{fmt.Sprintf("P%d", planetId)}
	switch kind {
	case address_domain.EntityKindContinent:
		parts = append(parts, code)
	case address_domain.EntityKindRoad:
		if continentCode != "" {
			parts = append(parts, continentCode)
		}
		parts = append(parts, code)
	case address_domain.EntityKindBuilding:
		if continentCode != "" {
			parts = append(parts, continentCode)
		}
		if roadCode != "" {
			parts = append(parts, roadCode)
		}
		parts = append(parts, code)
	case address_domain.EntityKindRoom:
		if continentCode != "" {
			parts = append(parts, continentCode)
		}
		if roadCode != "" {
			parts = append(parts, roadCode)
		}
		if buildingCode != "" {
			parts = append(parts, buildingCode)
		}
		parts = append(parts, code)
	default:
		parts = append(parts, code)
	}
	return strings.Join(parts, "/")
}

// FormatShortCode 拼装星球内快捷短码（C01 / R001 / B001 / B001-101）。
func FormatShortCode(
	kind address_domain.SpatialAddressEntityKind,
	code string,
	buildingCode string,
) string {
	if kind == address_domain.EntityKindRoom && buildingCode != "" {
		return buildingCode + "-" + code
	}
	return code
}

type entityKey struct {
	kind address_domain.SpatialAddressEntityKind
	uid  string
}

type codeKey struct {
	kind      address_domain.SpatialAddressEntityKind
	parentUid string
	code      string
}

// ReconcileDomainAddresses 计算单域空间地址同步计划，并强制执行唯一性与已铸造 NFT 锁定保护。
func ReconcileDomainAddresses(
	planetId int,
	sourceDomain string,
	existingAll []address_domain.SpatialAddress,
	incoming []SyncEntry,
	userId uint64,
	now time.Time,
) (*ReconcilePlan, error) {
	if planetId <= 0 {
		return nil, bizerr.Parameter("planetId无效")
	}
	if sourceDomain != address_domain.SourceDomainTerrain && sourceDomain != address_domain.SourceDomainRoad {
		return nil, bizerr.Parameter("空间地址来源域无效")
	}

	existingDomain := make(map[entityKey]address_domain.SpatialAddress)
	peerRows := make([]address_domain.SpatialAddress, 0)
	peerCodes := make(map[codeKey]struct{})
	continentCodeByUid := make(map[string]string)
	roadCodeByUid := make(map[string]string)
	buildingCodeByUid := make(map[string]string)

	for _, row := range existingAll {
		if row.SourceDomain == sourceDomain {
			existingDomain[entityKey{kind: row.EntityKind, uid: row.EntityUid}] = row
		} else {
			peerRows = append(peerRows, row)
			peerCodes[codeKey{
				kind:      row.EntityKind,
				parentUid: row.ParentUid,
				code:      strings.ToUpper(strings.TrimSpace(row.Code)),
			}] = struct{}{}
			switch row.EntityKind {
			case address_domain.EntityKindContinent:
				continentCodeByUid[row.EntityUid] = row.Code
			case address_domain.EntityKindRoad:
				roadCodeByUid[row.EntityUid] = row.Code
			case address_domain.EntityKindBuilding:
				buildingCodeByUid[row.EntityUid] = row.Code
			}
		}
	}

	// 校验本次输入唯一性并收集本域编码映射。
	seenEntities := make(map[entityKey]struct{}, len(incoming))
	seenCodes := make(map[codeKey]struct{}, len(incoming))
	for _, entry := range incoming {
		code := strings.TrimSpace(entry.Code)
		uid := strings.TrimSpace(entry.EntityUid)
		name := strings.TrimSpace(entry.Name)
		if uid == "" || code == "" {
			return nil, bizerr.Parameter("空间地址实体ID与编号不能为空")
		}
		if len(code) > 16 {
			return nil, bizerr.Parameter("空间编号长度不能超过 16 位")
		}
		if name != "" && utf8.RuneCountInString(name) > 32 {
			return nil, bizerr.Parameter("空间名称长度不能超过 32 个字符")
		}
		ek := entityKey{kind: entry.EntityKind, uid: uid}
		if _, dup := seenEntities[ek]; dup {
			return nil, bizerr.Parameter("空间地址实体重复：" + uid)
		}
		seenEntities[ek] = struct{}{}

		ck := codeKey{kind: entry.EntityKind, parentUid: entry.ParentUid, code: strings.ToUpper(code)}
		if _, dup := seenCodes[ck]; dup {
			return nil, bizerr.Parameter("同一范围内存在重复编号：" + code)
		}
		if _, dup := peerCodes[ck]; dup {
			return nil, bizerr.Conflict("同一范围内存在与其它域冲突的编号：" + code)
		}
		seenCodes[ck] = struct{}{}

		switch entry.EntityKind {
		case address_domain.EntityKindContinent:
			continentCodeByUid[uid] = code
		case address_domain.EntityKindRoad:
			roadCodeByUid[uid] = code
		case address_domain.EntityKindBuilding:
			buildingCodeByUid[uid] = code
		}
	}

	// 校验已铸造 NFT 的实体不得被删除、改号或更改所属建筑。
	for ek, prev := range existingDomain {
		if !prev.NftLocked {
			continue
		}
		if _, kept := seenEntities[ek]; !kept {
			return nil, bizerr.Conflict(fmt.Sprintf("已铸造 NFT 的空间地址禁止删除：%s", prev.FullAddress))
		}
	}

	plan := &ReconcilePlan{}
	for ek, prev := range existingDomain {
		if _, kept := seenEntities[ek]; !kept {
			plan.ToDelete = append(plan.ToDelete, prev.Id)
		}
	}

	for _, entry := range incoming {
		code := strings.TrimSpace(entry.Code)
		uid := strings.TrimSpace(entry.EntityUid)
		name := strings.TrimSpace(entry.Name)
		continentCode := continentCodeByUid[entry.ContinentUid]
		roadCode := roadCodeByUid[entry.RoadUid]
		buildingCode := ""
		if entry.EntityKind == address_domain.EntityKindRoom {
			buildingCode = buildingCodeByUid[entry.ParentUid]
		}
		fullAddress := FormatFullAddress(planetId, entry.EntityKind, code, continentCode, roadCode, buildingCode)
		shortCode := FormatShortCode(entry.EntityKind, code, buildingCode)

		ek := entityKey{kind: entry.EntityKind, uid: uid}
		if prev, exists := existingDomain[ek]; exists {
			if prev.NftLocked {
				if prev.Code != code {
					return nil, bizerr.Conflict(fmt.Sprintf("已铸造 NFT 的空间地址禁止修改编号：%s", prev.FullAddress))
				}
				if prev.ParentUid != entry.ParentUid {
					return nil, bizerr.Conflict(fmt.Sprintf("已铸造 NFT 的房间禁止迁移所属建筑：%s", prev.FullAddress))
				}
			}
			next := prev
			next.ParentUid = entry.ParentUid
			next.ContinentUid = entry.ContinentUid
			next.RoadUid = entry.RoadUid
			next.Code = code
			next.FullAddress = fullAddress
			next.ShortCode = shortCode
			next.Name = name
			next.Floor = entry.Floor
			next.AnchorX = entry.AnchorX
			next.AnchorY = entry.AnchorY
			next.AnchorZ = entry.AnchorZ
			next.BoundsJson = entry.BoundsJson
			next.Status = address_domain.StatusActive
			if rowChanged(prev, next) {
				if prev.ParentUid != next.ParentUid || !strings.EqualFold(prev.Code, next.Code) {
					plan.ToStageUniqueKey = append(plan.ToStageUniqueKey, next.Id)
				}
				next.UpdatedAt = now
				next.UpdatedBy = userId
				plan.ToUpdate = append(plan.ToUpdate, next)
			}
			continue
		}

		plan.ToInsert = append(plan.ToInsert, address_domain.SpatialAddress{
			PlanetId:     planetId,
			EntityKind:   entry.EntityKind,
			EntityUid:    uid,
			ParentUid:    entry.ParentUid,
			ContinentUid: entry.ContinentUid,
			RoadUid:      entry.RoadUid,
			Code:         code,
			FullAddress:  fullAddress,
			ShortCode:    shortCode,
			Name:         name,
			Floor:        entry.Floor,
			AnchorX:      entry.AnchorX,
			AnchorY:      entry.AnchorY,
			AnchorZ:      entry.AnchorZ,
			BoundsJson:   entry.BoundsJson,
			SourceDomain: sourceDomain,
			Status:       address_domain.StatusActive,
			CreatInfo: domain.CreatInfo{
				CreatedAt: now,
				CreatedBy: userId,
			},
			UpdateInfo: domain.UpdateInfo{
				UpdatedAt: now,
				UpdatedBy: userId,
			},
		})
	}

	// 跨域联动刷新完整地址：例如道路新增/改号后刷新挂靠该路的建筑与房间 FullAddress，大陆改号后刷新道路 FullAddress。
	for _, peer := range peerRows {
		continentCode := continentCodeByUid[peer.ContinentUid]
		roadCode := roadCodeByUid[peer.RoadUid]
		buildingCode := ""
		if peer.EntityKind == address_domain.EntityKindRoom {
			buildingCode = buildingCodeByUid[peer.ParentUid]
		}
		nextFull := FormatFullAddress(planetId, peer.EntityKind, peer.Code, continentCode, roadCode, buildingCode)
		if nextFull != peer.FullAddress {
			updated := peer
			updated.FullAddress = nextFull
			updated.UpdatedAt = now
			updated.UpdatedBy = userId
			plan.ToUpdate = append(plan.ToUpdate, updated)
		}
	}

	return plan, nil
}

func rowChanged(a, b address_domain.SpatialAddress) bool {
	return a.ParentUid != b.ParentUid ||
		a.ContinentUid != b.ContinentUid ||
		a.RoadUid != b.RoadUid ||
		a.Code != b.Code ||
		a.FullAddress != b.FullAddress ||
		a.ShortCode != b.ShortCode ||
		a.Name != b.Name ||
		a.Floor != b.Floor ||
		a.AnchorX != b.AnchorX ||
		a.AnchorY != b.AnchorY ||
		a.AnchorZ != b.AnchorZ ||
		a.BoundsJson != b.BoundsJson ||
		a.Status != b.Status
}

// SyncDomainAddressesTx 在地形或道路发布事务内同步空间地址索引表。
func SyncDomainAddressesTx(
	tx *gorm.DB,
	planetId int,
	sourceDomain string,
	incoming []SyncEntry,
	userId uint64,
) error {
	if tx == nil {
		return nil
	}
	var existingAll []address_domain.SpatialAddress
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("planet_id = ?", planetId).
		Find(&existingAll).Error; err != nil {
		return err
	}
	plan, err := ReconcileDomainAddresses(planetId, sourceDomain, existingAll, incoming, userId, time.Now().UTC())
	if err != nil {
		return err
	}
	if len(plan.ToDelete) > 0 {
		if err := tx.Where("id IN ?", plan.ToDelete).Delete(&address_domain.SpatialAddress{}).Error; err != nil {
			return err
		}
	}
	// 两阶段更新 idx_pla_addr_planet_code 唯一键：
	// 先把所有变更 (parent_uid, code) 的行暂存为不冲突的唯一占位码，再写回目标编号，
	// 避免多栋建筑/房间互换或顺延编号时被 MySQL 单条语句唯一约束拦成 1062。
	for _, id := range plan.ToStageUniqueKey {
		if err := tx.Model(&address_domain.SpatialAddress{}).
			Where("id = ?", id).
			UpdateColumn("code", temporaryReconcileCode(id)).Error; err != nil {
			return err
		}
	}
	for i := range plan.ToUpdate {
		if err := tx.Save(&plan.ToUpdate[i]).Error; err != nil {
			return err
		}
	}
	if len(plan.ToInsert) > 0 {
		if err := tx.Create(&plan.ToInsert).Error; err != nil {
			return err
		}
	}
	return nil
}

// ListByPlanet 公开查询单个星球的活跃空间地址索引列表。
func ListByPlanet(planetId int, filter ListFilter) ([]address_domain.SpatialAddress, error) {
	if planetId <= 0 {
		return nil, bizerr.Parameter("planetId无效")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("planet address db not initialized")
	}
	query := domain.Db.Model(&address_domain.SpatialAddress{}).
		Where("planet_id = ? AND status = ?", planetId, address_domain.StatusActive)
	if kind := strings.TrimSpace(filter.EntityKind); kind != "" {
		switch address_domain.SpatialAddressEntityKind(kind) {
		case address_domain.EntityKindContinent,
			address_domain.EntityKindRoad,
			address_domain.EntityKindBuilding,
			address_domain.EntityKindRoom:
			query = query.Where("entity_kind = ?", kind)
		default:
			return nil, bizerr.Parameter("实体类别无效")
		}
	}
	if continentUid := strings.TrimSpace(filter.ContinentUid); continentUid != "" {
		query = query.Where("continent_uid = ? OR entity_uid = ?", continentUid, continentUid)
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		query = query.Where(
			"LOWER(code) LIKE ? OR LOWER(short_code) LIKE ? OR LOWER(full_address) LIKE ? OR LOWER(name) LIKE ? OR LOWER(entity_uid) LIKE ?",
			like, like, like, like, like,
		)
	}
	var rows []address_domain.SpatialAddress
	if err := query.Order("FIELD(entity_kind,'continent','road','building','room'), short_code ASC, id ASC").
		Limit(1000).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []address_domain.SpatialAddress{}
	}
	return rows, nil
}

// Resolve 在指定星球内按实体 ID、完整地址、短码或编号精确解析唯一地址。
func Resolve(planetId int, rawQuery string) (*address_domain.SpatialAddress, error) {
	if planetId <= 0 {
		return nil, bizerr.Parameter("planetId无效")
	}
	q := strings.TrimSpace(rawQuery)
	if q == "" || len(q) > 255 {
		return nil, bizerr.Parameter("地址查询条件无效")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("planet address db not initialized")
	}
	lower := strings.ToLower(q)
	var row address_domain.SpatialAddress
	err := domain.Db.Where(
		"planet_id = ? AND status = ? AND (entity_uid = ? OR LOWER(full_address) = ? OR LOWER(short_code) = ? OR LOWER(code) = ?)",
		planetId, address_domain.StatusActive, q, lower, lower, lower,
	).Order("FIELD(entity_kind,'room','building','road','continent'), id ASC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.NotFound("未找到对应的空间地址")
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// LockForNFTTx 在 NFT 铸造事务中锁定空间地址并绑定链上/库存资产标识。
func LockForNFTTx(
	tx *gorm.DB,
	planetId int,
	entityKind address_domain.SpatialAddressEntityKind,
	entityUid string,
	nftTokenRef string,
	userId uint64,
) (*address_domain.SpatialAddress, error) {
	if planetId <= 0 || strings.TrimSpace(entityUid) == "" || strings.TrimSpace(nftTokenRef) == "" {
		return nil, bizerr.Parameter("NFT 空间地址锁定参数无效")
	}
	var row address_domain.SpatialAddress
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("planet_id = ? AND entity_kind = ? AND entity_uid = ? AND status = ?",
			planetId, entityKind, strings.TrimSpace(entityUid), address_domain.StatusActive).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.NotFound("空间地址不存在，请先保存发布地形或道路")
	}
	if err != nil {
		return nil, err
	}
	tokenRef := strings.TrimSpace(nftTokenRef)
	if row.NftLocked && row.NftTokenRef != "" && row.NftTokenRef != tokenRef {
		return nil, bizerr.Conflict("该空间地址已被其他 NFT 资产锁定")
	}
	row.NftLocked = true
	row.NftTokenRef = tokenRef
	row.UpdatedAt = time.Now().UTC()
	row.UpdatedBy = userId
	if err := tx.Save(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}
