package terrain

import (
	"time"

	"senspace/domain"
)

// Asset 保存动态注册的地形模型（GLB / Kit GLB）、贴图（KTX2/WebP/PNG/JPEG）及大陆辅助数据资产元数据。
// 支持双层作用域：shared（公用资产池）与 continent（大陆私有资产空间，官方与用户大陆共用同一套隔离规范）。
type Asset struct {
	// Id 为全局稳定资产标识：
	// - 公用池：dyn-model:<slug> / dyn-tex:<slug>
	// - 大陆私有：continent:<continentId>:(model|tex|pack|data):<slug>
	Id string `json:"id" gorm:"column:id;type:varchar(128);primaryKey"`
	// Scope 区分资产归属作用域：shared（公用） / continent（大陆私有）。
	Scope string `json:"scope" gorm:"column:scope;type:varchar(16);not null;default:'shared';index:idx_pla_asset_scope_owner,priority:1"`
	// OwnerContinentId 为归属大陆标识（如 fairytale / desert-demo）；公用资产为空字符串。
	OwnerContinentId string `json:"ownerContinentId" gorm:"column:owner_continent_id;type:varchar(64);not null;default:'';index:idx_pla_asset_scope_owner,priority:2"`
	// Visibility 控制目录可见性：public（公共可检索复用） / private（仅归属大陆与作者可见，随已发布大陆按引用放行）。
	Visibility string `json:"visibility" gorm:"column:visibility;type:varchar(16);not null;default:'public';index:idx_pla_asset_visibility"`
	// Origin 标识资产来源：official（官方大陆包，受保护防误删） / user（用户上传或生成）。
	Origin string `json:"origin" gorm:"column:origin;type:varchar(16);not null;default:'user'"`
	// PackId 标识所属多节点 Kit GLB 包名（如 fairytale-clock-kit）；单文件资产为空。
	PackId string `json:"packId" gorm:"column:pack_id;type:varchar(64);not null;default:''"`
	// Kind 为资产类型：model / texture / data。
	Kind string `json:"kind" gorm:"column:kind;type:varchar(16);not null;index:idx_pla_asset_kind_status"`
	// Name 为展示名称。
	Name string `json:"name" gorm:"column:name;type:varchar(128);not null"`
	// Category 为业务分类（如 desert / building / rock / foliage / ground）。
	Category string `json:"category" gorm:"column:category;type:varchar(64);not null;default:'';index:idx_pla_asset_cat"`
	// AuthorId 为上传创作者用户 ID。
	AuthorId uint64 `json:"authorId" gorm:"column:author_id;not null;index:idx_pla_asset_author"`
	// Status 控制可用状态：ready / disabled。
	Status string `json:"status" gorm:"column:status;type:varchar(32);not null;default:'ready';index:idx_pla_asset_kind_status"`
	// Format 为魔数嗅探后的真实文件格式（glb / ktx2 / webp / png / jpg）。
	Format string `json:"format" gorm:"column:format;type:varchar(16);not null"`
	// MimeType 为响应分发使用的 MIME 类型。
	MimeType string `json:"mimeType" gorm:"column:mime_type;type:varchar(64);not null"`
	// ContentHash 为资产文件 SHA-256 摘要，兼作版本查询参数与 ETag。
	ContentHash string `json:"contentHash" gorm:"column:content_hash;type:char(64);not null"`
	// FilePath 为相对 terrain-assets 根目录的文件路径（绝不直接暴露给客户端）。
	FilePath string `json:"-" gorm:"column:file_path;type:varchar(255);not null"`
	// FileBytes 为资产文件字节大小。
	FileBytes int `json:"fileBytes" gorm:"column:file_bytes;not null;default:0"`
	// Revision 为资产更新修订号。
	Revision int64 `json:"revision" gorm:"column:revision;not null;default:1"`
	// OptimizeStatus 记录后台减面/KTX2 转码管线状态：pending / processing / ready / skipped / failed。
	OptimizeStatus string `json:"optimizeStatus" gorm:"column:optimize_status;type:varchar(32);not null;default:'pending'"`
	// OptimizeError 记录后台优化失败原因（不影响原始合规文件立即使用）。
	OptimizeError string `json:"optimizeError" gorm:"column:optimize_error;type:varchar(512);not null;default:''"`
	// Lod1FilePath 为 gltfpack 自动减面生成的 LOD1 模型相对路径（绝不直接暴露给客户端）。
	Lod1FilePath string `json:"-" gorm:"column:lod1_file_path;type:varchar(255);not null;default:''"`
	// Lod2FilePath 为 gltfpack 自动减面生成的 LOD2 模型相对路径。
	Lod2FilePath string `json:"-" gorm:"column:lod2_file_path;type:varchar(255);not null;default:''"`
	// Ktx2FilePath 为 ktx 自动编码生成的 BasisU KTX2 贴图相对路径。
	Ktx2FilePath string `json:"-" gorm:"column:ktx2_file_path;type:varchar(255);not null;default:''"`
	// NormalFilePath 为 PBR 材质可选法线/粗糙度打包贴图相对路径（支持童话大陆及自定义大陆多通道材质）。
	NormalFilePath string `json:"-" gorm:"column:normal_file_path;type:varchar(255);not null;default:''"`
	// DataFilePath 为辅助数据（如碰撞 JSON / 紧凑二进制点云）相对路径。
	DataFilePath string `json:"-" gorm:"column:data_file_path;type:varchar(255);not null;default:''"`
	// MetaJson 保存扩展元数据（如 Kit 多节点子部件映射、lodOffsets、lodHashes、纹理通道与粗糙度存储策略）。
	MetaJson string `json:"-" gorm:"column:meta_json;type:longtext"`
	// TriangleCount 为模型 LOD0 总三角面数（贴图恒为 0）。
	TriangleCount int `json:"triangleCount" gorm:"column:triangle_count;not null;default:0"`
	// Lod1Triangles 为自动减面后 LOD1 三角面数。
	Lod1Triangles int `json:"lod1Triangles" gorm:"column:lod1_triangles;not null;default:0"`
	// Lod2Triangles 为自动减面后 LOD2 三角面数。
	Lod2Triangles int `json:"lod2Triangles" gorm:"column:lod2_triangles;not null;default:0"`
	// VertexCount 为模型总顶点数（贴图恒为 0）。
	VertexCount int `json:"vertexCount" gorm:"column:vertex_count;not null;default:0"`
	// TextureWidth 为贴图宽度像素（模型恒为 0）。
	TextureWidth int `json:"textureWidth" gorm:"column:texture_width;not null;default:0"`
	// TextureHeight 为贴图高度像素（模型恒为 0）。
	TextureHeight int `json:"textureHeight" gorm:"column:texture_height;not null;default:0"`
	// BoundsJson 保存模型归一化包围盒 JSON（[minX,minY,minZ,maxX,maxY,maxZ]）。
	BoundsJson string `json:"-" gorm:"column:bounds_json;type:varchar(256);not null;default:''"`
	// CollisionJson 保存简化碰撞体 JSON（含包围盒尺寸与可选承重面标记）。
	CollisionJson string `json:"-" gorm:"column:collision_json;type:text"`
	// Repeat 控制贴图是否循环平铺。
	Repeat bool `json:"repeat" gorm:"column:repeat_wrap;not null;default:true"`
	// Roughness 控制贴图默认粗糙度（0~1）。
	Roughness float64 `json:"roughness" gorm:"column:roughness;not null;default:0.86"`
	// BaseColorHex 控制贴图加载前的兜底十六进制色值。
	BaseColorHex string `json:"baseColorHex" gorm:"column:base_color_hex;type:varchar(16);not null;default:'#9ba89d'"`
	domain.CreatInfo
	domain.UpdateInfo
}

// TableName 使用 planet 领域统一的 pla_ 前缀。
func (Asset) TableName() string {
	return "pla_terrain_asset"
}

// AssetRef 记录星球文档、已发布大陆模板或大陆清单对动态/私有资产的引用关系。
// 用于：① 私有资产随已发布大陆按引用放行；② Remix 写时复制免拷贝大文件；③ 引用归零触发延迟 GC。
type AssetRef struct {
	Id          uint64    `json:"id" gorm:"column:id;primaryKey;autoIncrement"`
	AssetId     string    `json:"assetId" gorm:"column:asset_id;type:varchar(128);not null;uniqueIndex:uk_pla_asset_ref,priority:1;index:idx_pla_asset_ref_asset"`
	ContentHash string    `json:"contentHash" gorm:"column:content_hash;type:char(64);not null;default:''"`
	RefType     string    `json:"refType" gorm:"column:ref_type;type:varchar(16);not null;uniqueIndex:uk_pla_asset_ref,priority:2;index:idx_pla_asset_ref_target,priority:1"`
	RefId       string    `json:"refId" gorm:"column:ref_id;type:varchar(64);not null;uniqueIndex:uk_pla_asset_ref,priority:3;index:idx_pla_asset_ref_target,priority:2"`
	CreatedAt   time.Time `json:"createdAt" gorm:"column:created_at"`
	UpdatedAt   time.Time `json:"updatedAt" gorm:"column:updated_at"`
}

// TableName 使用 planet 领域统一的 pla_ 前缀。
func (AssetRef) TableName() string {
	return "pla_terrain_asset_ref"
}
