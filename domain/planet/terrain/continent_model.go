package terrain

import "senspace/domain"

// 独立大陆注册表。磁盘目录只取全局编号，改名和跨星球引用不改变资源位置。
type Continent struct {
	Id                    uint64  `json:"continentId,string" gorm:"primaryKey;autoIncrement"`                                                                                                                                      // 大陆编号
	Code                  *string `json:"code,omitempty" gorm:"size:64;uniqueIndex:uk_pla_continent_code"`                                                                                                                         // 官方业务短码
	Name                  string  `json:"name" gorm:"size:128;not null;default:''"`                                                                                                                                                // 展示名称
	Origin                string  `json:"origin" gorm:"size:16;not null;default:user;index:idx_pla_continent_origin_status,priority:1"`                                                                                            // official、user 或 ai
	OwnerPlanetId         uint64  `json:"ownerPlanetId,string" gorm:"not null;default:0;index:idx_pla_continent_owner_planet,priority:1"`                                                                                          // 官方为 0
	AuthorId              uint64  `json:"authorId,string" gorm:"not null;default:0;index:idx_pla_continent_author,priority:1"`                                                                                                     // 作者用户
	Visibility            string  `json:"visibility" gorm:"size:16;not null;default:private"`                                                                                                                                      // 可见范围
	Status                string  `json:"status" gorm:"size:24;not null;default:draft;index:idx_pla_continent_owner_planet,priority:2;index:idx_pla_continent_author,priority:2;index:idx_pla_continent_origin_status,priority:2"` // 草稿、发布、归档或删除
	Revision              int64   `json:"revision" gorm:"not null;default:1"`                                                                                                                                                      // 清单修订号
	ManifestHash          string  `json:"manifestHash" gorm:"size:64;not null;default:''"`                                                                                                                                         // 清单摘要
	StorageBytes          uint64  `json:"storageBytes" gorm:"not null;default:0"`                                                                                                                                                  // 占用字节数
	WorldTemplateMetaJson string  `json:"-" gorm:"type:text"`                                                                                                                                                                      // 官方目录使用的世界模板摘要
	domain.CreatInfo
	domain.UpdateInfo
}

// 使用星球领域表前缀。
func (Continent) TableName() string { return "pla_terrain_continent" }

// 官方童话大陆的初始登记信息。
func OfficialContinent() Continent {
	code := "fairytale"
	return Continent{Id: 1, Code: &code, Name: "童话大陆", Origin: "official", Visibility: "public", Status: "published", Revision: 1}
}
