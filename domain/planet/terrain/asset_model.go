package terrain

import "senspace/domain"

// Asset 保存动态注册的地形模型（GLB）与贴图（KTX2/WebP/PNG/JPEG）资产元数据。
// 原始二进制文件按内容哈希不可变存放在 internal 资产目录，经后端校验入库并由 Nginx 零拷贝直出。
type Asset struct {
	// Id 为全局稳定资产标识：dyn-model:<slug> 或 dyn-tex:<slug>。
	Id string `json:"id" gorm:"column:id;type:varchar(64);primaryKey"`
	// Kind 为资产类型：model / texture。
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
