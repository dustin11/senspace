package planet

import "senspace/domain"

const (
	// 官方编号上界，1000 永久保留。
	OfficialIDMax = 999
	// 用户星球及用户、AI 大陆的自增起点。
	UserIDStart = 1001
)

// 判断编号是否属于官方预留段。
func IsOfficialID(id uint64) bool { return id > 0 && id <= OfficialIDMax }

// 判断编号是否属于用户自增段。
func IsUserID(id uint64) bool { return id >= UserIDStart }

// 星球注册表。官方星球没有用户，唯一索引允许多个 NULL。
type Planet struct {
	Id          uint64  `gorm:"primaryKey;autoIncrement"`                                                      // 全局星球编号
	OwnerUserId *uint64 `gorm:"uniqueIndex:uk_pla_planet_owner_user"`                                          // 所属用户
	Origin      string  `gorm:"size:16;not null;default:user;index:idx_pla_planet_origin_status,priority:1"`   // 来源
	Code        *string `gorm:"size:64;uniqueIndex:uk_pla_planet_code"`                                        // 官方业务短码
	Name        string  `gorm:"size:128;not null;default:''"`                                                  // 展示名称
	Status      string  `gorm:"size:24;not null;default:active;index:idx_pla_planet_origin_status,priority:2"` // 生命周期
	domain.CreatInfo
	domain.UpdateInfo
}

// 使用星球领域表前缀。
func (Planet) TableName() string { return "pla_planet" }

// 返回星球注册表。
func Tables() []interface{} { return []interface{}{&Planet{}} }
