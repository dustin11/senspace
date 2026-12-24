package planet

import (
	"errors"
	"fmt"
	"math"

	"senspace/domain"
	planet "senspace/domain/planet/planet"
	"senspace/domain/sys"
	"senspace/pkg/bizerr"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 在注册事务内锁定用户，已有星球必须归属本人。并发请求复用同一条登记。
func EnsureUserPlanet(tx *gorm.DB, user *sys.User) (int, error) {
	if user == nil || user.Id == 0 {
		return 0, bizerr.Unauthorized()
	}
	var current sys.User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "planet_id").First(&current, user.Id).Error; err != nil {
		return 0, err
	}
	var row planet.Planet
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_user_id = ?", user.Id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && current.PlanetId == 0 && user.PlanetId == 0 {
		row = planet.Planet{OwnerUserId: &user.Id, Origin: "user", Status: "active"}
		row.CreatedBy, row.UpdatedBy = user.Id, user.Id
		if err := tx.Create(&row).Error; err != nil {
			return 0, err
		}
		if err := tx.Model(&row).Update("name", fmt.Sprintf("Planet-%d", row.Id)).Error; err != nil {
			return 0, err
		}
	} else if err != nil {
		return 0, err
	}
	if !planet.IsUserID(row.Id) || row.Id > math.MaxInt || row.Status != "active" || row.Origin != "user" ||
		(current.PlanetId != 0 && current.PlanetId != int(row.Id)) || (user.PlanetId != 0 && user.PlanetId != int(row.Id)) {
		return 0, bizerr.Conflict("用户星球登记不一致或已停用")
	}
	if current.PlanetId == 0 {
		if err := tx.Model(&current).Update("planet_id", row.Id).Error; err != nil {
			return 0, err
		}
	}
	user.PlanetId = int(row.Id)
	return user.PlanetId, nil
}

// AssertOwner 同时核对当前星球登记和用户关联，失效或过期的 JWT 不能单独授予发布权限。
func AssertOwner(db *gorm.DB, planetID int, userID uint64) error {
	if userID == 0 {
		return bizerr.Unauthorized()
	}
	if planetID <= 0 || !planet.IsUserID(uint64(planetID)) {
		return bizerr.Forbidden("需要有效的个人星球")
	}
	var count int64
	err := db.Model(&planet.Planet{}).Joins("JOIN sys_user u ON u.id = pla_planet.owner_user_id AND u.planet_id = pla_planet.id").
		Where("pla_planet.id = ? AND u.id = ? AND pla_planet.origin = 'user' AND pla_planet.status = 'active'", planetID, userID).Count(&count).Error
	if err != nil {
		return err
	}
	if count != 1 {
		return bizerr.Forbidden("只有有效星球的主人可以发布")
	}
	return nil
}

// 星球公开信息仅返回场景需要的展示字段与主人钱包。
type Meta struct {
	Id   uint64 `json:"id"`   // 星球编号
	Name string `json:"name"` // 星球名称
	Host struct {
		Addr string `json:"addr"`           // 主人钱包，官方星球为空
		Name string `json:"name,omitempty"` // 昵称
	} `json:"host"` // 对应的登记用户
}

// GetMeta 查询可访问的星球，用户星球需双向关联一致。
func GetMeta(id uint64) (*Meta, error) {
	if !planet.IsUserID(id) && !planet.IsOfficialID(id) {
		return nil, bizerr.Parameter("星球编号无效")
	}
	var row planet.Planet
	err := domain.Db.Where("id = ? AND status = 'active'", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.NotFound("星球不存在或已停用")
	}
	if err != nil {
		return nil, err
	}
	result := &Meta{Id: row.Id, Name: row.Name}
	if planet.IsOfficialID(id) && row.Origin == "official" && row.OwnerUserId == nil {
		return result, nil
	}
	if !planet.IsUserID(id) || row.OwnerUserId == nil || row.Origin != "user" {
		return nil, bizerr.Conflict("星球登记不一致")
	}
	var user sys.User
	err = domain.Db.Select("addr", "nickname").Where("id = ? AND planet_id = ?", *row.OwnerUserId, id).Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, bizerr.Conflict("星球主人登记不一致")
	}
	if err != nil {
		return nil, err
	}
	result.Host.Addr, result.Host.Name = user.Addr, user.Nickname
	return result, nil
}
