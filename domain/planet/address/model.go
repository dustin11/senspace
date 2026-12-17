package address

import "senspace/domain"

// SpatialAddressEntityKind 空间地址实体类别。
type SpatialAddressEntityKind string

const (
	// EntityKindContinent 大陆（地形平台）。
	EntityKindContinent SpatialAddressEntityKind = "continent"
	// EntityKindRoad 逻辑道路（按 corridorId 归口）。
	EntityKindRoad SpatialAddressEntityKind = "road"
	// EntityKindBuilding 整栋建筑（按 assemblyId 归口）。
	EntityKindBuilding SpatialAddressEntityKind = "building"
	// EntityKindRoom 建筑内独立房间（按不可变 roomUid 归口）。
	EntityKindRoom SpatialAddressEntityKind = "room"
)

// SpatialAddressStatus 空间地址生命周期状态。
type SpatialAddressStatus string

const (
	// StatusActive 活跃可寻址状态。
	StatusActive SpatialAddressStatus = "active"
	// StatusArchived 已归档状态。
	StatusArchived SpatialAddressStatus = "archived"
)

// SourceDomain 来源文档域。
const (
	SourceDomainTerrain = "terrain"
	SourceDomainRoad    = "road"
)

// SpatialAddress 星球空间地址统一索引表（支撑跨星球寻址、唯一性校验与 NFT 资产绑定锁定）。
type SpatialAddress struct {
	// 主键 ID。
	Id uint64 `json:"id,string" gorm:"primaryKey;autoIncrement;comment:主键ID"`
	// 所属星球 ID。
	PlanetId int `json:"planetId" gorm:"column:planet_id;not null;uniqueIndex:idx_pla_addr_planet_entity,priority:1;uniqueIndex:idx_pla_addr_planet_code,priority:1;index:idx_pla_addr_planet_kind_status,priority:1;index:idx_pla_addr_planet_short,priority:1;comment:星球ID"`
	// 实体类别（continent / road / building / room）。
	EntityKind SpatialAddressEntityKind `json:"entityKind" gorm:"column:entity_kind;type:varchar(24);not null;uniqueIndex:idx_pla_addr_planet_entity,priority:2;uniqueIndex:idx_pla_addr_planet_code,priority:2;index:idx_pla_addr_planet_kind_status,priority:2;comment:实体类别"`
	// 永久稳定实体标识（platformId / corridorId / assemblyId / roomUid），用于 NFT 锚定。
	EntityUid string `json:"entityUid" gorm:"column:entity_uid;type:varchar(128);not null;uniqueIndex:idx_pla_addr_planet_entity,priority:3;comment:永久稳定实体ID"`
	// 父级实体标识（仅房间填建筑 assemblyId，其余层级为空字符串，确保星球内唯一编号索引精确）。
	ParentUid string `json:"parentUid" gorm:"column:parent_uid;type:varchar(128);not null;default:'';uniqueIndex:idx_pla_addr_planet_code,priority:3;index:idx_pla_addr_parent;comment:父级实体ID"`
	// 所属大陆 platformId（用于按大陆筛选与展示）。
	ContinentUid string `json:"continentUid" gorm:"column:continent_uid;type:varchar(128);not null;default:'';index:idx_pla_addr_continent;comment:所属大陆ID"`
	// 关联临近道路 corridorId（建筑门牌街道引用，可选）。
	RoadUid string `json:"roadUid" gorm:"column:road_uid;type:varchar(128);not null;default:'';comment:关联道路ID"`
	// 可读编号（大陆 C01 / 道路 R001 / 建筑 B001 / 房间 101）。
	Code string `json:"code" gorm:"column:code;type:varchar(64);not null;uniqueIndex:idx_pla_addr_planet_code,priority:4;comment:可读编号"`
	// 完整可读地址路径（例如 P10001/C01/R001/B001/101）。
	FullAddress string `json:"fullAddress" gorm:"column:full_address;type:varchar(255);not null;index:idx_pla_addr_full;comment:完整可读地址"`
	// 星球内快捷短码（例如 C01、R001、B001、B001-101）。
	ShortCode string `json:"shortCode" gorm:"column:short_code;type:varchar(128);not null;index:idx_pla_addr_planet_short,priority:2;comment:星球内短码"`
	// 显示名称（大陆名 / 路名 / 楼名 / 房间名）。
	Name string `json:"name" gorm:"column:name;type:varchar(128);not null;default:'';comment:显示名称"`
	// 房间楼层（非房间为 0）。
	Floor int `json:"floor" gorm:"column:floor;not null;default:0;comment:房间楼层"`
	// 定位锚点 X（地形根/星球局部坐标）。
	AnchorX float64 `json:"anchorX" gorm:"column:anchor_x;not null;default:0;comment:定位锚点X"`
	// 定位锚点 Y。
	AnchorY float64 `json:"anchorY" gorm:"column:anchor_y;not null;default:0;comment:定位锚点Y"`
	// 定位锚点 Z。
	AnchorZ float64 `json:"anchorZ" gorm:"column:anchor_z;not null;default:0;comment:定位锚点Z"`
	// 包围盒 JSON（{"min":[x,y,z],"max":[x,y,z]}）。
	BoundsJson string `json:"boundsJson,omitempty" gorm:"column:bounds_json;type:varchar(512);not null;default:'';comment:包围盒JSON"`
	// 来源文档域（terrain / road），按域独立投影同步。
	SourceDomain string `json:"sourceDomain" gorm:"column:source_domain;type:varchar(24);not null;index:idx_pla_addr_source;comment:来源域"`
	// 生命周期状态。
	Status SpatialAddressStatus `json:"status" gorm:"column:status;type:varchar(24);not null;default:'active';index:idx_pla_addr_planet_kind_status,priority:3;comment:地址状态"`
	// 是否已铸造 NFT 锁定（锁定后禁止在地形/道路发布中删除或篡改编号）。
	NftLocked bool `json:"nftLocked" gorm:"column:nft_locked;not null;default:false;index:idx_pla_addr_nft_locked;comment:是否已铸造NFT锁定"`
	// 关联 NFT 资产标识（预留对接 fact_nft_inventory_item / 链上 tokenId）。
	NftTokenRef string `json:"nftTokenRef,omitempty" gorm:"column:nft_token_ref;type:varchar(128);not null;default:'';index:idx_pla_addr_nft_ref;comment:关联NFT资产标识"`
	domain.CreatInfo
	domain.UpdateInfo
}

// TableName 使用 planet 领域统一的 pla_ 前缀。
func (SpatialAddress) TableName() string {
	return "pla_spatial_address"
}

// Tables 返回 planet/address 领域需要迁移的表。
func Tables() []interface{} {
	return []interface{}{&SpatialAddress{}}
}
