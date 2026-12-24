package terrain

import "senspace/domain"

// Template 保存地块模板的轻量索引元数据（完整模板包以预压缩文件存放在 internal 快照目录）。
type Template struct {
	// Id 为模板稳定业务标识（^[a-z][a-z0-9-]{0,63}$）。
	Id string `json:"id" gorm:"column:id;type:varchar(64);primaryKey"`
	// Name 为展示名称。
	Name string `json:"name" gorm:"column:name;type:varchar(128);not null"`
	// Category 为分类标识（如 forest / town / island / mountain）。
	Category string `json:"category" gorm:"column:category;type:varchar(64);not null;default:'';index:idx_pla_tpl_status_cat"`
	// Description 为简要说明。
	Description string `json:"description" gorm:"column:description;type:varchar(512);not null;default:''"`
	// AuthorId 为当前模板维护者用户 ID。
	AuthorId uint64 `json:"authorId" gorm:"column:author_id;not null;index:idx_pla_tpl_author"`
	// OriginAuthorId 为源头原作者 ID，用于二创署名溯源。
	OriginAuthorId uint64 `json:"originAuthorId" gorm:"column:origin_author_id;not null"`
	// ThumbnailUrl 为可选缩略图地址。
	ThumbnailUrl string `json:"thumbnailUrl" gorm:"column:thumbnail_url;type:varchar(512);not null;default:''"`
	// ExtentJson 为建议占地尺寸 JSON（[width,height,depth]）。
	ExtentJson string `json:"-" gorm:"column:extent_json;type:varchar(128);not null"`
	// DefaultMaterialId 为默认地表材质 ID。
	DefaultMaterialId string `json:"defaultMaterialId" gorm:"column:default_material_id;type:varchar(64);not null;default:'grass'"`
	// 大陆编号，纯外观模板为 0。
	ContinentId uint64 `json:"continentId,string,omitempty" gorm:"not null;default:0;index:idx_pla_tpl_continent"`
	// ThemeId 为关联主题标识（用于前端识别与视角聚焦）。
	ThemeId string `json:"themeId" gorm:"column:theme_id;type:varchar(64);not null;default:''"`
	// ActionLabel 为构建按钮文案。
	ActionLabel string `json:"actionLabel" gorm:"column:action_label;type:varchar(128);not null;default:''"`
	// FocusLabel 为聚焦按钮文案。
	FocusLabel string `json:"focusLabel" gorm:"column:focus_label;type:varchar(128);not null;default:''"`
	// License 控制授权级别：view-only（仅预览）、use-only（允许套用不可二次导出）、remixable（允许二创）。
	License string `json:"license" gorm:"column:license;type:varchar(32);not null;default:'use-only'"`
	// Status 控制上下架状态：published / unpublished。
	Status string `json:"status" gorm:"column:status;type:varchar(32);not null;default:'published';index:idx_pla_tpl_status_cat"`
	// Revision 为模板发布修订号。
	Revision int64 `json:"revision" gorm:"column:revision;not null;default:1"`
	// ContentHash 为规范化模板包 SHA-256 摘要，兼作版本参数与 ETag 基础。
	ContentHash string `json:"contentHash" gorm:"column:content_hash;type:char(64);not null"`
	// PackageFile 为 internal 目录下预压缩包文件名（绝不直接暴露给未鉴权接口）。
	PackageFile string `json:"-" gorm:"column:package_file;type:varchar(255);not null"`
	// PackageBytes 为解压前规范 JSON 字节数。
	PackageBytes int `json:"packageBytes" gorm:"column:package_bytes;not null;default:0"`
	// UseCount 为模板被鉴权下载套用次数。
	UseCount int64 `json:"useCount" gorm:"column:use_count;not null;default:0"`
	domain.CreatInfo
	domain.UpdateInfo
}

// TableName 使用 planet 领域统一的 pla_ 前缀。
func (Template) TableName() string {
	return "pla_terrain_template"
}
