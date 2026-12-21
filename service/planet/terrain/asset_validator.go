package terrain

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strings"

	"senspace/pkg/bizerr"
)

const (
	// MaxTerrainModelAssetBytes 单个动态 GLB 模型字节上限（8 MiB）。
	MaxTerrainModelAssetBytes = 8 * 1024 * 1024
	// MaxTerrainTextureAssetBytes 单个动态贴图字节上限（4 MiB）。
	MaxTerrainTextureAssetBytes = 4 * 1024 * 1024
	// MaxTerrainDataAssetBytes 单个大陆私有辅助数据文件字节上限（2 MiB）。
	MaxTerrainDataAssetBytes = 2 * 1024 * 1024
	// MaxTerrainAssetMetaBytes 资产扩展元数据 JSON 上限（64 KiB）。
	MaxTerrainAssetMetaBytes = 64 * 1024
	// MaxUploadAssetRequestBodyBytes 上传动态资产 multipart HTTP 请求体上限（支持底色 + 法线双贴图）。
	MaxUploadAssetRequestBodyBytes = MaxTerrainModelAssetBytes + MaxTerrainTextureAssetBytes + 256*1024

	maxGLBMeshes        = 128
	maxGLBPrimitives    = 256
	maxGLBNodes         = 512
	maxGLBImages        = 16
	maxGLBAccessors     = 2048
	maxGLBBufferViews   = 2048
	maxGLBBuffers       = 4
	maxGLBVertices      = 100_000
	maxGLBTriangles     = 60_000
	maxGLBExtentMeters  = 200.0
	minTextureDimension = 16
	maxTextureDimension = 2048

	glbMagic     = 0x46546C67 // "glTF"
	glbVersion2  = 2
	glbChunkJSON = 0x4E4F534A // "JSON"
	glbChunkBIN  = 0x004E4942 // "BIN\0"

	gltfComponentTypeByte          = 5120
	gltfComponentTypeUnsignedByte  = 5121
	gltfComponentTypeShort         = 5122
	gltfComponentTypeUnsignedShort = 5123
	gltfComponentTypeFloat         = 5126
)

var ktx2Magic = []byte{0xAB, 0x4B, 0x54, 0x58, 0x20, 0x32, 0x30, 0xBB, 0x0D, 0x0A, 0x1A, 0x0A}

// 允许的 glTF 2.0 标准安全扩展前缀（拒绝脚本／外部代码类未知扩展）。
var allowedGLTFExtensions = map[string]struct{}{
	"KHR_mesh_quantization":                {},
	"EXT_meshopt_compression":              {},
	"KHR_draco_mesh_compression":           {},
	"KHR_texture_basisu":                   {},
	"EXT_texture_webp":                     {},
	"KHR_texture_transform":                {},
	"KHR_materials_unlit":                  {},
	"KHR_materials_emissive_strength":      {},
	"KHR_materials_ior":                    {},
	"KHR_materials_specular":               {},
	"KHR_materials_sheen":                  {},
	"KHR_materials_clearcoat":              {},
	"KHR_materials_transmission":           {},
	"KHR_materials_volume":                 {},
	"KHR_materials_pbrSpecularGlossiness":  {},
	"KHR_lights_punctual":                  {},
	"EXT_mesh_gpu_instancing":              {},
}

// AssetCollisionMesh 为动态 GLB 模型提取的低面数视觉碰撞网格（与视觉模型共享同一局部坐标与原点）。
type AssetCollisionMesh struct {
	Positions   []float64 `json:"positions"`
	Indices     []int     `json:"indices"`
	Landable    bool      `json:"landable,omitempty"`
	HollowShell *bool     `json:"hollowShell,omitempty"`
}

// AssetCollisionDescriptor 为动态模型生成的简化碰撞描述（支持包围盒或低面数视觉碰撞网格）。
type AssetCollisionDescriptor struct {
	Kind           string              `json:"kind"`
	Center         [3]float64          `json:"center"`
	Size           [3]float64          `json:"size"`
	SupportSurface bool                `json:"supportSurface,omitempty"`
	Mesh           *AssetCollisionMesh `json:"mesh,omitempty"`
}

// GLBAssetInspection 保存纯 Go 解析 GLB 后的安全与几何预算检查结果。
type GLBAssetInspection struct {
	VertexCount   int
	TriangleCount int
	Bounds        [6]float64 // [minX, minY, minZ, maxX, maxY, maxZ]
	HasBounds     bool
	Collision     AssetCollisionDescriptor
}

// TextureAssetInspection 保存纯 Go 嗅探贴图魔数与分辨率后的结果。
type TextureAssetInspection struct {
	Format   string
	MimeType string
	Width    int
	Height   int
}

type gltfNodeHeader struct {
	Mesh        *int      `json:"mesh"`
	Children    []int     `json:"children"`
	Scale       []float64 `json:"scale"`
	Translation []float64 `json:"translation"`
	Matrix      []float64 `json:"matrix"`
}

type gltfNodeWorldTransform struct {
	scale       [3]float64
	translation [3]float64
}

type gltfDocumentHeader struct {
	Asset struct {
		Version string `json:"version"`
	} `json:"asset"`
	ExtensionsUsed     []string `json:"extensionsUsed"`
	ExtensionsRequired []string `json:"extensionsRequired"`
	Buffers            []struct {
		ByteLength int    `json:"byteLength"`
		URI        string `json:"uri"`
	} `json:"buffers"`
	BufferViews []struct {
		Buffer     int `json:"buffer"`
		ByteOffset int `json:"byteOffset"`
		ByteLength int `json:"byteLength"`
	} `json:"bufferViews"`
	Accessors []struct {
		ComponentType int       `json:"componentType"`
		Normalized    bool      `json:"normalized"`
		Count         int       `json:"count"`
		Type          string    `json:"type"`
		Min           []float64 `json:"min"`
		Max           []float64 `json:"max"`
	} `json:"accessors"`
	Images []struct {
		URI      string `json:"uri"`
		MimeType string `json:"mimeType"`
	} `json:"images"`
	Nodes  []gltfNodeHeader `json:"nodes"`
	Meshes []struct {
		Primitives []struct {
			Attributes map[string]int `json:"attributes"`
			Indices    *int           `json:"indices"`
			Mode       *int           `json:"mode"`
		} `json:"primitives"`
	} `json:"meshes"`
}

func isAllowedGLTFExtension(name string) bool {
	_, ok := allowedGLTFExtensions[name]
	return ok
}

func isAllowedInlineImageURI(uri string) bool {
	lower := strings.ToLower(strings.TrimSpace(uri))
	return strings.HasPrefix(lower, "data:image/png;base64,") ||
		strings.HasPrefix(lower, "data:image/jpeg;base64,") ||
		strings.HasPrefix(lower, "data:image/webp;base64,") ||
		strings.HasPrefix(lower, "data:image/ktx2;base64,")
}

// ValidateGLBAsset 以纯 Go 严格校验 GLB 2.0 二进制结构、外链安全、面数/顶点预算并提取简化包围盒碰撞描述。
func ValidateGLBAsset(raw []byte, supportSurface bool) (*GLBAssetInspection, error) {
	if len(raw) < 20 {
		return nil, bizerr.Parameter("GLB 模型文件过小或格式无效")
	}
	if len(raw) > MaxTerrainModelAssetBytes {
		return nil, bizerr.Parameter("GLB 模型文件超过 8MB 上限")
	}
	magic := binary.LittleEndian.Uint32(raw[0:4])
	version := binary.LittleEndian.Uint32(raw[4:8])
	declaredLength := binary.LittleEndian.Uint32(raw[8:12])
	if magic != glbMagic || version != glbVersion2 {
		return nil, bizerr.Parameter("仅支持标准 glTF 2.0 二进制 GLB 模型")
	}
	if int(declaredLength) != len(raw) {
		return nil, bizerr.Parameter("GLB 文件头声明长度与实际字节数不一致")
	}

	var jsonChunk []byte
	offset := 12
	for offset < len(raw) {
		if offset+8 > len(raw) {
			return nil, bizerr.Parameter("GLB 分块头截断")
		}
		chunkLen := int(binary.LittleEndian.Uint32(raw[offset : offset+4]))
		chunkType := binary.LittleEndian.Uint32(raw[offset+4 : offset+8])
		offset += 8
		if chunkLen < 0 || offset+chunkLen > len(raw) {
			return nil, bizerr.Parameter("GLB 分块长度越界")
		}
		chunkData := raw[offset : offset+chunkLen]
		offset += chunkLen
		if chunkType == glbChunkJSON && jsonChunk == nil {
			jsonChunk = bytes.TrimRight(chunkData, " \t\r\n\x00")
		} else if chunkType != glbChunkBIN && chunkType != glbChunkJSON {
			return nil, bizerr.Parameter("GLB 包含不受支持的未知二进制分块")
		}
	}
	if len(jsonChunk) == 0 {
		return nil, bizerr.Parameter("GLB 缺少 JSON 描述分块")
	}

	var doc gltfDocumentHeader
	if err := json.Unmarshal(jsonChunk, &doc); err != nil {
		return nil, bizerr.Parameter("GLB 内部 JSON 描述损坏")
	}
	if !strings.HasPrefix(strings.TrimSpace(doc.Asset.Version), "2.") {
		return nil, bizerr.Parameter("GLB asset.version 必须为 2.x")
	}
	for _, ext := range doc.ExtensionsUsed {
		if !isAllowedGLTFExtension(ext) {
			return nil, bizerr.Parameter(fmt.Sprintf("GLB 使用了未允许的扩展: %s", ext))
		}
	}
	for _, ext := range doc.ExtensionsRequired {
		if !isAllowedGLTFExtension(ext) {
			return nil, bizerr.Parameter(fmt.Sprintf("GLB 强制依赖了未允许的扩展: %s", ext))
		}
	}
	if len(doc.Buffers) > maxGLBBuffers ||
		len(doc.BufferViews) > maxGLBBufferViews ||
		len(doc.Accessors) > maxGLBAccessors ||
		len(doc.Images) > maxGLBImages ||
		len(doc.Nodes) > maxGLBNodes ||
		len(doc.Meshes) > maxGLBMeshes {
		return nil, bizerr.Parameter("GLB 内部节点／网格／贴图数量超过安全预算")
	}
	for _, buf := range doc.Buffers {
		if strings.TrimSpace(buf.URI) != "" {
			return nil, bizerr.Parameter("GLB 必须为自包含二进制，禁止引用外部 buffer URI")
		}
	}
	for _, img := range doc.Images {
		if strings.TrimSpace(img.URI) != "" && !isAllowedInlineImageURI(img.URI) {
			return nil, bizerr.Parameter("GLB 禁止引用外部贴图 URI，请打包内嵌贴图")
		}
	}

	meshTransforms := collectGLTFMeshNodeTransforms(doc.Nodes)
	totalPrimitives := 0
	totalVertices := 0
	totalTriangles := 0
	minX, minY, minZ := math.Inf(1), math.Inf(1), math.Inf(1)
	maxX, maxY, maxZ := math.Inf(-1), math.Inf(-1), math.Inf(-1)
	hasBounds := false

	for meshIdx, mesh := range doc.Meshes {
		transforms := meshTransforms[meshIdx]
		for _, prim := range mesh.Primitives {
			totalPrimitives++
			if totalPrimitives > maxGLBPrimitives {
				return nil, bizerr.Parameter("GLB 图元数量超过 256 上限")
			}
			posIdx, hasPos := prim.Attributes["POSITION"]
			if !hasPos || posIdx < 0 || posIdx >= len(doc.Accessors) {
				return nil, bizerr.Parameter("GLB 网格图元缺少有效的 POSITION 顶点属性")
			}
			posAcc := doc.Accessors[posIdx]
			if posAcc.Count <= 0 {
				continue
			}
			totalVertices += posAcc.Count
			if totalVertices > maxGLBVertices {
				return nil, bizerr.Parameter("GLB 总顶点数超过 100,000 预算上限")
			}
			if len(posAcc.Min) == 3 && len(posAcc.Max) == 3 {
				valid := true
				var localMin, localMax [3]float64
				for i := 0; i < 3; i++ {
					if math.IsNaN(posAcc.Min[i]) || math.IsInf(posAcc.Min[i], 0) ||
						math.IsNaN(posAcc.Max[i]) || math.IsInf(posAcc.Max[i], 0) ||
						posAcc.Min[i] > posAcc.Max[i] {
						valid = false
						break
					}
					localMin[i] = dequantizeGLTFComponent(posAcc.Min[i], posAcc.ComponentType, posAcc.Normalized)
					localMax[i] = dequantizeGLTFComponent(posAcc.Max[i], posAcc.ComponentType, posAcc.Normalized)
				}
				isQuantized := posAcc.ComponentType != 0 && posAcc.ComponentType != gltfComponentTypeFloat
				if valid {
					effectiveTransforms := transforms
					if len(effectiveTransforms) == 0 {
						// 量化整数网格若无节点缩放映射，不把原始量化网格整数坐标直接当作米制尺寸。
						if !isQuantized || posAcc.Normalized {
							effectiveTransforms = []gltfNodeWorldTransform{{scale: [3]float64{1, 1, 1}}}
						}
					}
					for _, tr := range effectiveTransforms {
						loX, hiX := transformAxisBounds(localMin[0], localMax[0], tr.scale[0], tr.translation[0])
						loY, hiY := transformAxisBounds(localMin[1], localMax[1], tr.scale[1], tr.translation[1])
						loZ, hiZ := transformAxisBounds(localMin[2], localMax[2], tr.scale[2], tr.translation[2])
						hasBounds = true
						minX = math.Min(minX, loX)
						minY = math.Min(minY, loY)
						minZ = math.Min(minZ, loZ)
						maxX = math.Max(maxX, hiX)
						maxY = math.Max(maxY, hiY)
						maxZ = math.Max(maxZ, hiZ)
					}
				}
			}

			mode := 4 // TRIANGLES
			if prim.Mode != nil {
				mode = *prim.Mode
			}
			indexCount := posAcc.Count
			if prim.Indices != nil {
				idx := *prim.Indices
				if idx < 0 || idx >= len(doc.Accessors) {
					return nil, bizerr.Parameter("GLB 索引 accessor 越界")
				}
				indexCount = doc.Accessors[idx].Count
			}
			switch mode {
			case 4: // TRIANGLES
				totalTriangles += indexCount / 3
			case 5, 6: // TRIANGLE_STRIP / TRIANGLE_FAN
				if indexCount >= 3 {
					totalTriangles += indexCount - 2
				}
			}
			if totalTriangles > maxGLBTriangles {
				return nil, bizerr.Parameter("GLB 总三角面数超过 60,000 预算上限")
			}
		}
	}

	if totalPrimitives == 0 || totalVertices == 0 {
		return nil, bizerr.Parameter("GLB 不包含任何可渲染网格")
	}

	var bounds [6]float64
	collision := AssetCollisionDescriptor{
		Kind:           "box",
		Center:         [3]float64{0, 0.5, 0},
		Size:           [3]float64{1, 1, 1},
		SupportSurface: supportSurface,
	}
	if hasBounds {
		dx := maxX - minX
		dy := maxY - minY
		dz := maxZ - minZ
		if dx > maxGLBExtentMeters || dy > maxGLBExtentMeters || dz > maxGLBExtentMeters {
			return nil, bizerr.Parameter("GLB 模型单轴尺寸超过 200 米上限，请先按米制缩放归一化")
		}
		// 归一化到贴地坐标系（底部对齐 y=0，水平居中由原始局部坐标保持）。
		bounds = [6]float64{
			roundMetric(minX),
			0,
			roundMetric(minZ),
			roundMetric(maxX),
			roundMetric(math.Max(dy, 0.05)),
			roundMetric(maxZ),
		}
		collision.Center = [3]float64{
			roundMetric((minX + maxX) * 0.5),
			roundMetric(math.Max(dy, 0.05) * 0.5),
			roundMetric((minZ + maxZ) * 0.5),
		}
		collision.Size = [3]float64{
			roundMetric(math.Max(dx, 0.05)),
			roundMetric(math.Max(dy, 0.05)),
			roundMetric(math.Max(dz, 0.05)),
		}
	}

	// 若原始 GLB 已足够轻量（≤600 面）且为未压缩标准缓冲，上传阶段即同步提取真实视觉碰撞网格；
	// 复杂或压缩 GLB 则由异步 gltfpack 优化管线生成锁边界低面数碰撞网格并回写。
	if totalTriangles > 0 && totalTriangles <= 600 {
		if mesh, err := ExtractGLBCollisionMesh(raw, 600); err == nil && mesh != nil {
			mesh.Landable = supportSurface
			mesh.HollowShell = boolPtr(!supportSurface)
			collision.Kind = "mesh"
			collision.Mesh = mesh
		}
	}

	return &GLBAssetInspection{
		VertexCount:   totalVertices,
		TriangleCount: totalTriangles,
		Bounds:        bounds,
		HasBounds:     hasBounds,
		Collision:     collision,
	}, nil
}

func roundMetric(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func dequantizeGLTFComponent(v float64, componentType int, normalized bool) float64 {
	if !normalized {
		return v
	}
	switch componentType {
	case gltfComponentTypeByte:
		return math.Max(v/127.0, -1.0)
	case gltfComponentTypeUnsignedByte:
		return v / 255.0
	case gltfComponentTypeShort:
		return math.Max(v/32767.0, -1.0)
	case gltfComponentTypeUnsignedShort:
		return v / 65535.0
	default:
		return v
	}
}

func transformAxisBounds(localMin, localMax, scale, translation float64) (float64, float64) {
	a := localMin*scale + translation
	b := localMax*scale + translation
	if a <= b {
		return a, b
	}
	return b, a
}

func localNodeTransform(node gltfNodeHeader) gltfNodeWorldTransform {
	tr := gltfNodeWorldTransform{scale: [3]float64{1, 1, 1}}
	if len(node.Matrix) == 16 {
		m := node.Matrix
		sx := math.Sqrt(m[0]*m[0] + m[1]*m[1] + m[2]*m[2])
		sy := math.Sqrt(m[4]*m[4] + m[5]*m[5] + m[6]*m[6])
		sz := math.Sqrt(m[8]*m[8] + m[9]*m[9] + m[10]*m[10])
		if isFinitePositive(sx) && isFinitePositive(sy) && isFinitePositive(sz) {
			tr.scale = [3]float64{sx, sy, sz}
		}
		if isFiniteNumber(m[12]) && isFiniteNumber(m[13]) && isFiniteNumber(m[14]) {
			tr.translation = [3]float64{m[12], m[13], m[14]}
		}
		return tr
	}
	if len(node.Scale) == 3 &&
		isFiniteNumber(node.Scale[0]) && isFiniteNumber(node.Scale[1]) && isFiniteNumber(node.Scale[2]) {
		tr.scale = [3]float64{node.Scale[0], node.Scale[1], node.Scale[2]}
	}
	if len(node.Translation) == 3 &&
		isFiniteNumber(node.Translation[0]) && isFiniteNumber(node.Translation[1]) && isFiniteNumber(node.Translation[2]) {
		tr.translation = [3]float64{node.Translation[0], node.Translation[1], node.Translation[2]}
	}
	return tr
}

func isFiniteNumber(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func isFinitePositive(v float64) bool {
	return isFiniteNumber(v) && v > 0
}

// collectGLTFMeshNodeTransforms 沿 glTF 节点树传播缩放与平移，确保 KHR_mesh_quantization 量化坐标按真实米制还原包围盒。
func collectGLTFMeshNodeTransforms(nodes []gltfNodeHeader) map[int][]gltfNodeWorldTransform {
	result := make(map[int][]gltfNodeWorldTransform)
	if len(nodes) == 0 {
		return result
	}
	hasParent := make([]bool, len(nodes))
	for _, n := range nodes {
		for _, childIdx := range n.Children {
			if childIdx >= 0 && childIdx < len(nodes) {
				hasParent[childIdx] = true
			}
		}
	}
	inStack := make([]bool, len(nodes))
	var walk func(idx int, parent gltfNodeWorldTransform, depth int)
	walk = func(idx int, parent gltfNodeWorldTransform, depth int) {
		if idx < 0 || idx >= len(nodes) || inStack[idx] || depth > maxGLBNodes {
			return
		}
		inStack[idx] = true
		defer func() { inStack[idx] = false }()

		node := nodes[idx]
		local := localNodeTransform(node)
		world := gltfNodeWorldTransform{
			scale: [3]float64{
				parent.scale[0] * local.scale[0],
				parent.scale[1] * local.scale[1],
				parent.scale[2] * local.scale[2],
			},
			translation: [3]float64{
				parent.translation[0] + parent.scale[0]*local.translation[0],
				parent.translation[1] + parent.scale[1]*local.translation[1],
				parent.translation[2] + parent.scale[2]*local.translation[2],
			},
		}
		if node.Mesh != nil && *node.Mesh >= 0 {
			result[*node.Mesh] = append(result[*node.Mesh], world)
		}
		for _, childIdx := range node.Children {
			walk(childIdx, world, depth+1)
		}
	}

	identity := gltfNodeWorldTransform{scale: [3]float64{1, 1, 1}}
	for idx := range nodes {
		if !hasParent[idx] {
			walk(idx, identity, 0)
		}
	}
	return result
}

// ValidateTextureAsset 仅凭文件魔数嗅探贴图格式（KTX2 / WebP / PNG / JPEG）并校验分辨率与大小预算。
func ValidateTextureAsset(raw []byte) (*TextureAssetInspection, error) {
	if len(raw) < 16 {
		return nil, bizerr.Parameter("贴图文件过小或格式无效")
	}
	if len(raw) > MaxTerrainTextureAssetBytes {
		return nil, bizerr.Parameter("贴图文件超过 4MB 上限")
	}

	// 1. KTX2
	if len(raw) >= 28 && bytes.Equal(raw[:12], ktx2Magic) {
		width := int(binary.LittleEndian.Uint32(raw[20:24]))
		height := int(binary.LittleEndian.Uint32(raw[24:28]))
		if err := validateTextureDimensions(width, height); err != nil {
			return nil, err
		}
		return &TextureAssetInspection{
			Format:   "ktx2",
			MimeType: "image/ktx2",
			Width:    width,
			Height:   height,
		}, nil
	}

	// 2. WebP (RIFF....WEBP)
	if len(raw) >= 30 && string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		width, height, err := parseWebPDimensions(raw)
		if err != nil {
			return nil, err
		}
		if err := validateTextureDimensions(width, height); err != nil {
			return nil, err
		}
		return &TextureAssetInspection{
			Format:   "webp",
			MimeType: "image/webp",
			Width:    width,
			Height:   height,
		}, nil
	}

	// 3. PNG / JPEG
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, bizerr.Parameter("仅支持 KTX2 / WebP / PNG / JPEG 格式贴图")
	}
	var mimeType string
	switch format {
	case "png":
		mimeType = "image/png"
	case "jpeg":
		format = "jpg"
		mimeType = "image/jpeg"
	default:
		return nil, bizerr.Parameter("仅支持 KTX2 / WebP / PNG / JPEG 格式贴图")
	}
	if err := validateTextureDimensions(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	return &TextureAssetInspection{
		Format:   format,
		MimeType: mimeType,
		Width:    cfg.Width,
		Height:   cfg.Height,
	}, nil
}

func validateTextureDimensions(width, height int) error {
	if width < minTextureDimension || height < minTextureDimension ||
		width > maxTextureDimension || height > maxTextureDimension {
		return bizerr.Parameter("贴图分辨率必须在 16×16 到 2048×2048 像素之间")
	}
	return nil
}

// parseWebPDimensions 纯 Go 解析 WebP 的 VP8 / VP8L / VP8X 分辨率，零外部依赖。
func parseWebPDimensions(raw []byte) (int, int, error) {
	chunk := string(raw[12:16])
	switch chunk {
	case "VP8X":
		if len(raw) < 30 {
			return 0, 0, bizerr.Parameter("WebP VP8X 头部不完整")
		}
		width := 1 + int(raw[24]) | (int(raw[25]) << 8) | (int(raw[26]) << 16)
		height := 1 + int(raw[27]) | (int(raw[28]) << 8) | (int(raw[29]) << 16)
		return width, height, nil
	case "VP8L":
		if len(raw) < 25 || raw[20] != 0x2F {
			return 0, 0, bizerr.Parameter("WebP VP8L 头部无效")
		}
		bits := binary.LittleEndian.Uint32(raw[21:25])
		width := int(bits&0x3FFF) + 1
		height := int((bits>>14)&0x3FFF) + 1
		return width, height, nil
	case "VP8 ":
		if len(raw) < 30 || raw[23] != 0x9D || raw[24] != 0x01 || raw[25] != 0x2A {
			return 0, 0, bizerr.Parameter("WebP VP8 关键帧标识无效")
		}
		width := int(binary.LittleEndian.Uint16(raw[26:28]) & 0x3FFF)
		height := int(binary.LittleEndian.Uint16(raw[28:30]) & 0x3FFF)
		return width, height, nil
	default:
		return 0, 0, bizerr.Parameter("无法识别的 WebP 分块格式")
	}
}
