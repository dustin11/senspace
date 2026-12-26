package terrain

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"regexp"
	"senspace/pkg/bizerr"
	"strings"
	"unicode/utf16"
)

const (
	// 导入 GLB 文件名按 UTF-16 码元计数，与前端 string.length 上限保持一致。
	maxImportSourceNameUTF16 = 128
	// 单个导入 GLB 解码后的最大字节数（1 MiB）。
	maxImportSourceDecodedBytes = 1024 * 1024
	// 静态网格法线与 UV 坐标分量的绝对值上限。
	maxShapeMeshNormalAbs = 100.0
	maxShapeMeshUVAbs     = 1000.0
	// 刚性机构父子链最大深度，与前端 validateTerrainRigHierarchy 一致。
	maxShapeRigDepth = 32
	// glTF 2.0 二进制容器魔数与块类型标识（小端序）。
	glbMagicHeader   uint32 = 0x46546c67
	glbChunkTypeJSON uint32 = 0x4e4f534a
	glbChunkTypeBin  uint32 = 0x004e4942
)

// 参数化形状的持久化描述，派生几何不作为运行时权威状态。
type terrainShapeModifier struct {
	Kind   string  `json:"kind"`
	Amount float64 `json:"amount"`
}

// 参数化形状记录。
type terrainShapeRig struct {
	// 显式启用世界里的任意轴独立铰链。
	Interactive *bool                  `json:"interactive,omitempty"`
	ID          string                 `json:"id"`
	Parent      string                 `json:"parent,omitempty"`
	Kind        string                 `json:"kind"`
	Pivot       []float64              `json:"pivot"`
	Axis        []float64              `json:"axis"`
	Min         float64                `json:"min"`
	Max         float64                `json:"max"`
	Value       float64                `json:"value"`
	Keys        []terrainShapeKeyframe `json:"keys"`
}
type terrainShapeKeyframe struct {
	Time  float64 `json:"time"`
	Value float64 `json:"value"`
}
type terrainShapeOperand struct {
	PresetID  string           `json:"presetId"`
	Shape     *terrainShape    `json:"shape"`
	Transform terrainTransform `json:"transform"`
}
type terrainShapeRecipe struct {
	Operation string                `json:"operation"`
	Operands  []terrainShapeOperand `json:"operands"`
}
type terrainShapeImport struct {
	Name   string `json:"name"`
	Base64 string `json:"base64"`
}

// 放样截面，宽度和深度为半尺寸，中心可沿 XZ 偏移。
type terrainShapeSection struct {
	Y       float64 `json:"y"`       // 截面高度。
	Width   float64 `json:"width"`   // 截面半宽。
	Depth   float64 `json:"depth"`   // 截面半深。
	OffsetX float64 `json:"offsetX"` // 中心横向偏移。
	OffsetZ float64 `json:"offsetZ"` // 中心纵深偏移。
}

// 展台承托面上声明的单个插件展品槽位（通用数据驱动）。
type terrainShowcaseSlot struct {
	Plugin    string   `json:"plugin"`
	OffsetX   *float64 `json:"offsetX,omitempty"`
	Width     float64  `json:"width"`
	Height    float64  `json:"height"`
	Depth     float64  `json:"depth"`
	Yaw       *float64 `json:"yaw,omitempty"`
	Pitch     *float64 `json:"pitch,omitempty"`
	BackInset *float64 `json:"backInset,omitempty"`
}

// 步踏互动音乐盘声明式配置。
type terrainMusicalDial struct {
	Radius         float64   `json:"radius"`
	Orbit          float64   `json:"orbit"`
	KeyRadius      float64   `json:"keyRadius"`
	Tones          []float64 `json:"tones"`
	BaseHz         *float64  `json:"baseHz,omitempty"`
	FaceTextureKey string    `json:"faceTextureKey,omitempty"`
	LitTextureKey  string    `json:"litTextureKey,omitempty"`
}

// 贴附在物件局部坐标的静态铺装网格。
type terrainSurfaceOverlayMesh struct {
	Positions []float64 `json:"positions"`
	UVs       []float64 `json:"uvs"`
	Indices   []int     `json:"indices"`
}

// 贴附于地形部件上方的静态铺装叠加层声明。
type terrainSurfaceOverlay struct {
	TextureKey         string                    `json:"textureKey"`
	Mesh               terrainSurfaceOverlayMesh `json:"mesh"`
	PolygonOffsetUnits *float64                  `json:"polygonOffsetUnits,omitempty"`
	AnchorObjectID     string                    `json:"anchorObjectId,omitempty"`
	AnchorOffset       []float64                 `json:"anchorOffset,omitempty"`
}

// 形状源定义与有界高级造型描述。
type terrainShape struct {
	// 指针区分无好运匣与已暂停的空奖池，每件奖品单独按万分之一判定。
	Starbell        *map[string]int        `json:"starbell,omitempty"`
	StarbellPrices  map[string]int         `json:"starbellPrices,omitempty"`
	SupportObjectID string                 `json:"supportObjectId,omitempty"`
	RoomShell       bool                   `json:"roomShell,omitempty"`
	Showcase        []terrainShowcaseSlot  `json:"showcase,omitempty"`
	MusicalDial     *terrainMusicalDial    `json:"musicalDial,omitempty"`
	SurfaceOverlay  *terrainSurfaceOverlay `json:"surfaceOverlay,omitempty"`
	RoomID          string                 `json:"roomId,omitempty"`
	Rooms          *terrainRoomLayout     `json:"rooms,omitempty"`
	LOD            *terrainShapeLOD       `json:"lod,omitempty"`
	Rig            *terrainShapeRig       `json:"rig,omitempty"`
	Recipe         *terrainShapeRecipe    `json:"recipe,omitempty"`
	ImportSource   *terrainShapeImport    `json:"importSource,omitempty"`
	Modifiers      []terrainShapeModifier `json:"modifiers,omitempty"`
	Version        int                    `json:"version"`
	Name           string                 `json:"name,omitempty"`
	Parameters     map[string]float64     `json:"parameters"`
	// 棱台保持棱面或采用圆滑采样。
	Sampling string                `json:"sampling,omitempty"`
	Profile  [][]float64           `json:"profile,omitempty"`
	Holes    [][][]float64         `json:"holes,omitempty"`
	Path     [][]float64           `json:"path,omitempty"`
	Sections []terrainShapeSection `json:"sections,omitempty"`
	// 墙体朝室内的局部面，edge 表示挤出轮廓的第一条边。
	InteriorFace *string `json:"interiorFace,omitempty"`
	// UV 遮蔽随形状存档；零值保持普通表面的材质和几何共享。
	UVOcclusion [][]int           `json:"uvOcclusion,omitempty"`
	LoftPoints  [][][]float64     `json:"loftPoints,omitempty"`
	Style       terrainShapeStyle `json:"style"`
	Decorative  bool              `json:"decorative,omitempty"`
	Mesh        *terrainShapeMesh `json:"mesh,omitempty"`
}

// 用户确认的细节约束；重要部件优先于固定档位，开口始终保留。
type terrainShapeLOD struct {
	Important bool `json:"important,omitempty"`
	Fixed     *int `json:"fixed,omitempty"`
	// 中景曲面采样段数，缺省沿用生成器默认值。
	MiddleSegments *int `json:"middleSegments,omitempty"`
}

// 形状的基础 PBR 外观。
type terrainShapeStyle struct {
	Color     string  `json:"color"`
	Roughness float64 `json:"roughness"`
	Metalness float64 `json:"metalness"`
	Opacity   float64 `json:"opacity"`
	Emissive  string  `json:"emissive"`
}

// 有界静态网格，禁止不受控顶点和非法索引。
type terrainShapeMesh struct {
	Positions []float64 `json:"positions"`
	Normals   []float64 `json:"normals,omitempty"`
	UVs       []float64 `json:"uvs,omitempty"`
	Indices   []int     `json:"indices"`
}

var (
	shapeColorPattern     = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	showcasePluginPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
)

func finiteRange(v, minVal, maxVal float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= minVal && v <= maxVal
}

// 参数范围与前端生成器一致；未列出的字段拒绝进入存档。
var shapeParameterRanges = map[string][2]float64{
	"ridge": {0, 10}, "roundness": {1, 4}, "mirror": {0, 1},
	"openBottom": {0, 1}, "openEnds": {0, 1}, "polyline": {0, 1}, "openProfile": {0, 1},
	"width": {.005, 100}, "height": {.005, 100}, "depth": {.005, 100}, "radius": {.005, 100},
	"topWidth": {.005, 100}, "topDepth": {.005, 100}, "topRadius": {0, 50}, "offset": {-20, 20},
	"bevel": {0, 10}, "smooth": {1, 5}, "top": {0, 1}, "sides": {3, 64}, "wall": {0, 10},
	"square": {0, 1}, "tube": {.005, 100}, "start": {-360, 360}, "arc": {1, 360},
	"left": {0, 100}, "right": {0, 100}, "cut": {5, 180}, "aspect": {.005, 100},
	"eave": {0, 4}, "corner": {0, 4}, "thickness": {.005, 100}, "curve": {.3, 4},
}
var shapeParameterKeys = map[string]string{
	"shape-box": "width height depth bevel smooth", "shape-wedge": "width height depth top", "shape-corner": "width height depth",
	"shape-frustum": "width height depth topWidth topDepth offset", "shape-prism": "radius height topRadius sides",
	"shape-pipe": "radius height wall sides square", "shape-arc": "radius tube wall start arc left right",
	"shape-dome": "radius cut wall sides", "shape-capsule": "radius height sides", "shape-extrude": "depth bevel ridge mirror",
	"shape-loft":  "sides roundness arc start smooth mirror",
	"shape-sweep": "radius wall square aspect", "shape-lathe": "arc start aspect sides", "shape-roof": "width depth height eave corner thickness curve", "shape-mesh": "",
}
var shapeOptionalParameterKeys = map[string]string{
	"shape-box": "openBottom", "shape-pipe": "openEnds", "shape-sweep": "polyline sides", "shape-lathe": "openProfile",
}

// 检查固定维度控制点，不允许 NaN、越界和无限细分。
func validShapePoints(points [][]float64, dimensions, minimum int) bool {
	if len(points) < minimum || len(points) > 128 {
		return false
	}
	for _, point := range points {
		if len(point) != dimensions {
			return false
		}
		for _, v := range point {
			if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 100 {
				return false
			}
		}
	}
	return true
}

// 同时校验物件和预制体形状，避免服务端重编码丢失源参数。
func validateTerrainShape(id string, shape *terrainShape) error {
	return validateTerrainShapeWithBudget(id, shape, &terrainShapeBudget{})
}

func validateTerrainShapeWithBudget(id string, shape *terrainShape, budget *terrainShapeBudget) error {
	return validateTerrainShapeDepth(id, shape, 0, budget)
}

func validateTerrainShapeDepth(id string, shape *terrainShape, depth int, budget *terrainShapeBudget) error {
	if depth > 3 {
		return bizerr.Parameter("布尔源嵌套超限")
	}

	keys, isShape := shapeParameterKeys[id]
	if !isShape {
		if shape != nil {
			return bizerr.Parameter("旧预设不接受参数化形状")
		}
		return nil
	}
	if shape == nil || shape.Version != 1 || len([]rune(shape.Name)) > 80 || hasDisallowedControlOrBidi(shape.Name) {
		return bizerr.Parameter("形状描述或版本无效")
	}
	if shape.Sampling != "" && (id != "shape-prism" || (shape.Sampling != "faceted" && shape.Sampling != "smooth")) {
		return bizerr.Parameter("只有棱台可声明棱面或圆滑采样")
	}
	if face := shape.InteriorFace; face != nil {
		// 旧版村舍侧墙开窗后转为旋转过的挤出体，原 X 轴内墙面对应局部 Z 轴。
		if id == "shape-extrude" && shape.Name == "村舍侧墙" && (*face == "x" || *face == "-x") {
			*face = strings.Replace(*face, "x", "z", 1)
		}
		zFace := *face == "z" || *face == "-z"
		boxFace := id == "shape-box" && (zFace || *face == "x" || *face == "-x")
		extrudeFace := id == "shape-extrude" && (zFace || *face == "edge")
		if !boxFace && !extrudeFace {
			return bizerr.Parameter("内墙面方向无效")
		}
	}
	if shape.Starbell != nil || shape.StarbellPrices != nil {
		if id != "shape-box" || depth != 0 || shape.Starbell == nil {
			return bizerr.Parameter("只有独立柜身可配置好运匣")
		}
		validPrize := func(id string) bool {
			return id == "FishTank" || id == "Jeep" || id == "ClassicalLamp"
		}
		for prize, weight := range *shape.Starbell {
			if !validPrize(prize) {
				return bizerr.Parameter("好运匣奖项无效")
			}
			if weight <= 0 || weight > 10000 {
				return bizerr.Parameter("好运匣中奖概率无效")
			}
		}
		for prize, price := range shape.StarbellPrices {
			if !validPrize(prize) || price < 0 || price > 999999 {
				return bizerr.Parameter("好运匣参考价无效")
			}
		}
	}
	if len(shape.SupportObjectID) > 128 || hasDisallowedControlOrBidi(shape.SupportObjectID) {
		return bizerr.Parameter("承托对象编号无效")
	}
	if len(shape.Showcase) > 0 {
		if len(shape.Showcase) > 8 {
			return bizerr.Parameter("展台槽位数量超限")
		}
		for _, slot := range shape.Showcase {
			if !showcasePluginPattern.MatchString(slot.Plugin) ||
				!finiteRange(slot.Width, 0.001, 20) ||
				!finiteRange(slot.Height, 0.001, 20) ||
				!finiteRange(slot.Depth, 0.001, 20) ||
				(slot.OffsetX != nil && !finiteRange(*slot.OffsetX, -20, 20)) ||
				(slot.Yaw != nil && !finiteRange(*slot.Yaw, -math.Pi*4, math.Pi*4)) ||
				(slot.Pitch != nil && !finiteRange(*slot.Pitch, -math.Pi*4, math.Pi*4)) ||
				(slot.BackInset != nil && !finiteRange(*slot.BackInset, -10, 10)) {
				return bizerr.Parameter("展台槽位参数无效")
			}
		}
	}
	if dial := shape.MusicalDial; dial != nil {
		if depth != 0 ||
			!finiteRange(dial.Radius, 0.2, 50) ||
			!finiteRange(dial.Orbit, 0.001, dial.Radius) ||
			!finiteRange(dial.KeyRadius, 0.05, dial.Radius) ||
			len(dial.Tones) == 0 || len(dial.Tones) > 36 ||
			(dial.BaseHz != nil && !finiteRange(*dial.BaseHz, 20, 4000)) ||
			len(dial.FaceTextureKey) > 160 || hasDisallowedControlOrBidi(dial.FaceTextureKey) ||
			len(dial.LitTextureKey) > 160 || hasDisallowedControlOrBidi(dial.LitTextureKey) {
			return bizerr.Parameter("音乐步盘配置无效")
		}
		for _, tone := range dial.Tones {
			if !finiteRange(tone, -72, 72) {
				return bizerr.Parameter("音乐步盘音高无效")
			}
		}
	}
	if ov := shape.SurfaceOverlay; ov != nil {
		if depth != 0 ||
			strings.TrimSpace(ov.TextureKey) == "" || len(ov.TextureKey) > 160 || hasDisallowedControlOrBidi(ov.TextureKey) ||
			len(ov.Mesh.Positions) < 9 || len(ov.Mesh.Positions) > 3000 || len(ov.Mesh.Positions)%3 != 0 ||
			len(ov.Mesh.UVs) != (len(ov.Mesh.Positions)/3)*2 ||
			len(ov.Mesh.Indices) < 3 || len(ov.Mesh.Indices) > 6000 || len(ov.Mesh.Indices)%3 != 0 ||
			(ov.PolygonOffsetUnits != nil && !finiteRange(*ov.PolygonOffsetUnits, -32, 32)) ||
			len(ov.AnchorObjectID) > 128 || hasDisallowedControlOrBidi(ov.AnchorObjectID) ||
			(len(ov.AnchorOffset) != 0 && len(ov.AnchorOffset) != 3) {
			return bizerr.Parameter("表面铺装叠加层配置无效")
		}
		for _, v := range ov.Mesh.Positions {
			if !finiteRange(v, -200, 200) {
				return bizerr.Parameter("表面铺装叠加层顶点无效")
			}
		}
		for _, v := range ov.Mesh.UVs {
			if !finiteRange(v, -100, 100) {
				return bizerr.Parameter("表面铺装叠加层 UV 无效")
			}
		}
		vertCount := len(ov.Mesh.Positions) / 3
		for _, idx := range ov.Mesh.Indices {
			if idx < 0 || idx >= vertCount {
				return bizerr.Parameter("表面铺装叠加层索引越界")
			}
		}
		for _, v := range ov.AnchorOffset {
			if !finiteRange(v, -200, 200) {
				return bizerr.Parameter("表面铺装叠加层锚点偏移无效")
			}
		}
	}
	if grid := shape.UVOcclusion; grid != nil {
		if len(grid) < 2 || len(grid) > 32 || len(grid[0]) < 2 || len(grid[0]) > 32 {
			return bizerr.Parameter("UV 遮蔽网格尺寸无效")
		}
		for _, row := range grid {
			if len(row) != len(grid[0]) {
				return bizerr.Parameter("UV 遮蔽网格行宽不同")
			}
			for _, sample := range row {
				if sample < 0 || sample > 255 {
					return bizerr.Parameter("UV 遮蔽采样越界")
				}
			}
		}
	}
	if shape.RoomID != "" && !roomIDPattern.MatchString(shape.RoomID) {
		return bizerr.Parameter("所属房间名称无效")
	}
	if err := validateTerrainRooms(shape.Rooms); err != nil {
		return err
	}
	if shape.LOD != nil && shape.LOD.Fixed != nil && (*shape.LOD.Fixed < 0 || *shape.LOD.Fixed > 2) {
		return bizerr.Parameter("LOD 档位只能为 0、1、2")
	}
	if shape.LOD != nil && shape.LOD.MiddleSegments != nil && *shape.LOD.MiddleSegments != 16 && *shape.LOD.MiddleSegments != 24 {
		return bizerr.Parameter("LOD 中景曲面段数只能为 16 或 24")
	}
	if shape.Rig != nil {
		if err := validateShapeRig(shape.Rig); err != nil {
			return err
		}
	}
	if shape.Recipe != nil {
		recipe := shape.Recipe
		if id != "shape-mesh" || len(recipe.Operands) != 2 || (recipe.Operation != "union" && recipe.Operation != "subtract" && recipe.Operation != "intersect") {
			return bizerr.Parameter("布尔源无效")
		}
		for _, operand := range recipe.Operands {
			if !strings.HasPrefix(operand.PresetID, "shape-") || !validTerrainTransform(operand.Transform) {
				return bizerr.Parameter("布尔源变换无效")
			}
			if err := validateTerrainShapeDepth(operand.PresetID, operand.Shape, depth+1, budget); err != nil {
				return err
			}
		}
	}
	if shape.ImportSource != nil {
		source := shape.ImportSource
		if id != "shape-mesh" || !validGlbImportFileName(source.Name) || len(source.Base64) == 0 || len(source.Base64) > 1398104 {
			return bizerr.Parameter("导入源超限或文件名无效")
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(source.Base64)
		if err != nil {
			return bizerr.Parameter("GLB源文件无效")
		}
		if err := budget.consumeImportSource(len(decoded)); err != nil {
			return err
		}
		if err := validateTerrainGlbPayload(decoded); err != nil {
			return err
		}
	}
	// 新增可选参数与前端默认值一致，已有形状文档无需重写。
	if shape.Parameters != nil {
		if id == "shape-extrude" || id == "shape-loft" {
			if _, exists := shape.Parameters["mirror"]; !exists {
				shape.Parameters["mirror"] = 0
			}
		}
		if id == "shape-extrude" {
			if _, exists := shape.Parameters["ridge"]; !exists {
				shape.Parameters["ridge"] = 0
			}
		}
		if id == "shape-lathe" {
			if _, exists := shape.Parameters["start"]; !exists {
				shape.Parameters["start"] = 0
			}
			if _, exists := shape.Parameters["aspect"]; !exists {
				shape.Parameters["aspect"] = 1
			}
		}
		if id == "shape-dome" || id == "shape-capsule" || id == "shape-lathe" {
			if _, exists := shape.Parameters["sides"]; !exists {
				shape.Parameters["sides"] = 32
			}
			if shape.Parameters["sides"] < 6 {
				return bizerr.Parameter("环向细分至少为6")
			}
		}
	}
	allowed := strings.Fields(keys)
	for _, key := range strings.Fields(shapeOptionalParameterKeys[id]) {
		if _, ok := shape.Parameters[key]; ok {
			allowed = append(allowed, key)
		}
	}
	if len(shape.Parameters) != len(allowed) {
		return bizerr.Parameter("形状参数不完整")
	}
	for _, key := range allowed {
		value, ok := shape.Parameters[key]
		bounds := shapeParameterRanges[key]
		if id == "shape-loft" {
			if key == "sides" {
				bounds = [2]float64{4, 32}
			}
			if key == "smooth" {
				bounds = [2]float64{0, 1}
			}
		}
		integer := key == "sides" || key == "smooth" || key == "mirror" || key == "polyline" || strings.HasPrefix(key, "open")
		if !ok || math.IsNaN(value) || math.IsInf(value, 0) || value < bounds[0] || value > bounds[1] || (integer && math.Trunc(value) != value) {
			return bizerr.Parameter("形状参数超出范围: " + key)
		}
	}
	if len(shape.Modifiers) > 4 {
		return bizerr.Parameter("修改器数量超限")
	}
	for _, m := range shape.Modifiers {
		if math.IsNaN(m.Amount) || math.IsInf(m.Amount, 0) {
			return bizerr.Parameter("修改器数值无效")
		}
		switch m.Kind {
		case "bend", "twist":
			if math.Abs(m.Amount) > 180 {
				return bizerr.Parameter("修改器角度超限")
			}
		case "taper":
			if m.Amount < -0.9 || m.Amount > 3 {
				return bizerr.Parameter("锥化比例超限")
			}
		default:
			return bizerr.Parameter("未知修改器")
		}
	}
	p := shape.Parameters
	if (id == "shape-box" && p["openBottom"] != 1 && p["bevel"] > math.Min(p["width"], math.Min(p["height"], p["depth"]))/2) ||
		(id == "shape-pipe" && (p["wall"] >= p["radius"] || (p["wall"] < .005 && !(p["openEnds"] == 1 && p["wall"] == 0)))) ||
		(id == "shape-arc" && (p["tube"] >= p["radius"] || p["wall"] >= p["tube"])) ||
		((id == "shape-dome" || (id == "shape-sweep" && p["polyline"] != 1)) && p["wall"] >= p["radius"]) ||
		(id == "shape-extrude" && p["bevel"] > 1) || (id == "shape-sweep" && p["wall"] > 5) {
		return bizerr.Parameter("形状壁厚、倒角或半径无效")
	}
	if (id == "shape-extrude" || id == "shape-lathe" || shape.Profile != nil) && !validShapePoints(shape.Profile, 2, 3) {
		return bizerr.Parameter("形状轮廓无效")
	}
	if (id == "shape-sweep" || shape.Path != nil) && !validShapePoints(shape.Path, 3, 2) {
		return bizerr.Parameter("形状路径无效")
	}
	if id == "shape-loft" && shape.LoftPoints == nil && p["roundness"] == 1 &&
		(math.Floor(p["start"]/90)+1)*90 >= p["start"]+p["arc"] {
		return bizerr.Parameter("菱形截面弧段须跨过至少一个角点，不能退化为直线")
	}
	if shape.LoftPoints != nil {
		if id != "shape-loft" || len(shape.LoftPoints) < 2 || len(shape.LoftPoints) > 64 {
			return bizerr.Parameter("逐点三维放样需要2–64层")
		}
		columns := len(shape.LoftPoints[0])
		for _, row := range shape.LoftPoints {
			if columns > 64 || len(row) != columns || !validShapePoints(row, 3, 2) {
				return bizerr.Parameter("逐点三维放样各层需要相同数量的有效点（2–64点）")
			}
		}
		shape.Sections = nil
	} else if id == "shape-loft" || shape.Sections != nil {
		if err := validateShapeSections(shape.Sections); err != nil {
			return err
		}
	}
	if len(shape.Holes) > 16 {
		return bizerr.Parameter("形状孔洞过多")
	}
	for _, hole := range shape.Holes {
		if !validShapePoints(hole, 2, 3) {
			return bizerr.Parameter("形状孔洞无效")
		}
	}
	if id == "shape-extrude" {
		if err := validateShapePolygonWithBudget(shape.Profile, shape.Holes, budget); err != nil {
			return err
		}
		if p["ridge"] > 0 {
			positive, negative := false, false
			for i, a := range shape.Profile {
				b, c := shape.Profile[(i+1)%len(shape.Profile)], shape.Profile[(i+2)%len(shape.Profile)]
				turn := (b[0]-a[0])*(c[1]-b[1]) - (b[1]-a[1])*(c[0]-b[0])
				positive = positive || turn > 1e-8
				negative = negative || turn < -1e-8
			}
			if p["bevel"] > 0 || len(shape.Holes) > 0 || (positive && negative) {
				return bizerr.Parameter("棱脊体需要无孔凸轮廓，且不能同时使用倒角")
			}
		}
	}
	if id == "shape-sweep" {
		if err := validateShapePath(shape.Path); err != nil {
			return err
		}
	}
	if id == "shape-lathe" {
		hasRadius := false
		for _, point := range shape.Profile {
			if point[0] < 0 {
				return bizerr.Parameter("旋转体半径不能为负")
			}
			hasRadius = hasRadius || point[0] > 0
		}
		if p["openProfile"] == 1 && !hasRadius {
			return bizerr.Parameter("旋转剖面至少需要一个正半径")
		}
	}
	style := shape.Style
	if !shapeColorPattern.MatchString(style.Color) || !shapeColorPattern.MatchString(style.Emissive) {
		return bizerr.Parameter("形状颜色无效")
	}
	for _, v := range []float64{style.Roughness, style.Metalness, style.Opacity} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return bizerr.Parameter("形状材质无效")
		}
	}
	if id == "shape-mesh" {
		return validateTerrainShapeMeshWithBudget(shape.Mesh, budget)
	}
	if shape.Mesh != nil {
		return bizerr.Parameter("基础形状不能携带网格")
	}
	return nil
}

// 校验导入源文件名：与前端 128 码元上限一致，禁止路径分隔符与控制字符，强制 .glb 后缀。
func validGlbImportFileName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name ||
		len(utf16.Encode([]rune(name))) > maxImportSourceNameUTF16 ||
		hasDisallowedControlOrBidi(name) ||
		strings.ContainsAny(name, `/\:*?"<>|`) {
		return false
	}
	return len(name) > 4 && strings.HasSuffix(strings.ToLower(name), ".glb")
}

// 校验 GLB v2 容器头部、块边界与 JSON 元数据，拒绝任意二进制托管与外部 URI 引用。
func validateTerrainGlbPayload(data []byte) error {
	invalid := func() error { return bizerr.Parameter("GLB源文件无效") }
	if len(data) < 20 || len(data) > maxImportSourceDecodedBytes {
		return invalid()
	}
	if binary.LittleEndian.Uint32(data[0:4]) != glbMagicHeader ||
		binary.LittleEndian.Uint32(data[4:8]) != 2 ||
		binary.LittleEndian.Uint32(data[8:12]) != uint32(len(data)) {
		return invalid()
	}
	jsonLen := uint64(binary.LittleEndian.Uint32(data[12:16]))
	jsonType := binary.LittleEndian.Uint32(data[16:20])
	if jsonType != glbChunkTypeJSON || jsonLen == 0 || jsonLen%4 != 0 || 20+jsonLen > uint64(len(data)) {
		return invalid()
	}
	var binLen uint64
	offset := 20 + jsonLen
	if offset < uint64(len(data)) {
		if offset+8 > uint64(len(data)) {
			return invalid()
		}
		binLen = uint64(binary.LittleEndian.Uint32(data[offset : offset+4]))
		binType := binary.LittleEndian.Uint32(data[offset+4 : offset+8])
		if binType != glbChunkTypeBin || binLen%4 != 0 || offset+8+binLen != uint64(len(data)) {
			return invalid()
		}
	}
	rawJSON := bytes.TrimRight(data[20:20+jsonLen], " ")
	if len(rawJSON) == 0 || rawJSON[0] != '{' {
		return invalid()
	}
	var metadata struct {
		Asset struct {
			Version string `json:"version"`
		} `json:"asset"`
		Animations         []json.RawMessage `json:"animations"`
		Skins              []json.RawMessage `json:"skins"`
		Images             []json.RawMessage `json:"images"`
		Textures           []json.RawMessage `json:"textures"`
		ExtensionsRequired []string          `json:"extensionsRequired"`
		ExtensionsUsed     []string          `json:"extensionsUsed"`
		Buffers            []struct {
			URI        string `json:"uri"`
			ByteLength int64  `json:"byteLength"`
		} `json:"buffers"`
		Nodes []struct {
			Camera *int `json:"camera"`
		} `json:"nodes"`
	}
	decoder := json.NewDecoder(bytes.NewReader(rawJSON))
	if err := decoder.Decode(&metadata); err != nil || ensureJsonEnd(decoder) != nil {
		return invalid()
	}
	if !strings.HasPrefix(metadata.Asset.Version, "2.") {
		return invalid()
	}
	if len(metadata.Animations) > 0 || len(metadata.Skins) > 0 ||
		len(metadata.Images) > 0 || len(metadata.Textures) > 0 ||
		len(metadata.ExtensionsRequired) > 0 {
		return invalid()
	}
	for _, extension := range metadata.ExtensionsUsed {
		if extension != "KHR_materials_unlit" {
			return invalid()
		}
	}
	for index, buffer := range metadata.Buffers {
		if strings.TrimSpace(buffer.URI) != "" || buffer.ByteLength < 0 ||
			(index == 0 && uint64(buffer.ByteLength) > binLen) ||
			(index > 0 && buffer.ByteLength > 0) {
			return invalid()
		}
	}
	for _, node := range metadata.Nodes {
		if node.Camera != nil {
			return invalid()
		}
	}
	return nil
}

// 检查网格所有数组，防止发布后加载越界。
func validateTerrainShapeMesh(mesh *terrainShapeMesh) error {
	return validateTerrainShapeMeshWithBudget(mesh, nil)
}

func validateTerrainShapeMeshWithBudget(mesh *terrainShapeMesh, budget *terrainShapeBudget) error {
	invalid := func() error { return bizerr.Parameter("静态网格数据无效或超出预算") }
	if mesh == nil || len(mesh.Positions) < 9 || len(mesh.Positions) > 60000 || len(mesh.Positions)%3 != 0 || len(mesh.Indices) < 3 || len(mesh.Indices) > 90000 || len(mesh.Indices)%3 != 0 {
		return invalid()
	}
	if err := budget.consumeMesh(len(mesh.Positions)/3, len(mesh.Indices)); err != nil {
		return err
	}
	for _, v := range mesh.Positions {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 1000 {
			return invalid()
		}
	}
	for _, v := range mesh.Indices {
		if v < 0 || v >= len(mesh.Positions)/3 {
			return invalid()
		}
	}
	if (mesh.Normals != nil && len(mesh.Normals) != len(mesh.Positions)) || (mesh.UVs != nil && len(mesh.UVs) != len(mesh.Positions)/3*2) {
		return invalid()
	}
	for _, v := range mesh.Normals {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > maxShapeMeshNormalAbs {
			return invalid()
		}
	}
	for _, v := range mesh.UVs {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > maxShapeMeshUVAbs {
			return invalid()
		}
	}
	return nil
}

// 校验关节角度、轴、关键帧与行程，拒绝无界动画。
func validateShapeRig(rig *terrainShapeRig) error {
	invalid := func() error { return bizerr.Parameter("刚性机构描述无效") }
	if rig.ID == "" || strings.TrimSpace(rig.ID) != rig.ID || len(rig.ID) > 128 || hasDisallowedControlOrBidi(rig.ID) ||
		len(rig.Parent) > 128 || (rig.Parent != "" && (strings.TrimSpace(rig.Parent) != rig.Parent || hasDisallowedControlOrBidi(rig.Parent))) ||
		rig.Parent == rig.ID || len(rig.Axis) != 3 || len(rig.Pivot) != 3 {
		return invalid()
	}
	if rig.Interactive != nil && (rig.Kind != "hinge" || rig.Parent != "") {
		return invalid()
	}
	if rig.Kind != "fixed" && rig.Kind != "hinge" && rig.Kind != "slider" {
		return invalid()
	}
	length := 0.0
	for _, v := range rig.Axis {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 100 {
			return invalid()
		}
		length += v * v
	}
	for _, v := range rig.Pivot {
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 100 {
			return invalid()
		}
	}
	if length < 1e-12 || rig.Min > rig.Max || rig.Value < rig.Min || rig.Value > rig.Max || len(rig.Keys) > 64 {
		return invalid()
	}
	limit := 180.0
	if rig.Kind == "slider" {
		limit = 100
	}
	if math.Abs(rig.Min) > limit || math.Abs(rig.Max) > limit {
		return invalid()
	}
	for i, key := range rig.Keys {
		if key.Time < 0 || key.Time > 120 || key.Value < rig.Min || key.Value > rig.Max || (i > 0 && key.Time <= rig.Keys[i-1].Time) {
			return invalid()
		}
	}
	return nil
}

// 校验单个组合体或预制体内部的刚性机构唯一性、父节点存在性、无环性与深度上限。
func validateShapeRigHierarchy(rigs []*terrainShapeRig) error {
	if len(rigs) == 0 {
		return nil
	}
	nodes := make(map[string]*terrainShapeRig, len(rigs))
	for _, rig := range rigs {
		if rig == nil {
			continue
		}
		if _, exists := nodes[rig.ID]; exists {
			return bizerr.Parameter("刚性机构节点身份重复")
		}
		nodes[rig.ID] = rig
	}
	state := make(map[string]uint8, len(nodes))
	depth := make(map[string]int, len(nodes))
	chain := make([]string, 0, 16)
	for id, start := range nodes {
		if state[id] == 2 {
			continue
		}
		chain = chain[:0]
		baseDepth := 0
		for current := start; current != nil; {
			if state[current.ID] == 1 {
				return bizerr.Parameter("刚性机构父子关系成环")
			}
			if state[current.ID] == 2 {
				baseDepth = depth[current.ID]
				break
			}
			state[current.ID] = 1
			chain = append(chain, current.ID)
			if current.Parent == "" {
				break
			}
			parent, exists := nodes[current.Parent]
			if !exists {
				return bizerr.Parameter("刚性机构父节点不存在")
			}
			current = parent
		}
		for i, nodeID := range chain {
			nodeDepth := baseDepth + (len(chain) - i)
			if nodeDepth > maxShapeRigDepth {
				return bizerr.Parameter("刚性机构父子层级超过上限")
			}
			depth[nodeID] = nodeDepth
			state[nodeID] = 2
		}
	}
	return nil
}

// 截面有界且高度递增，仅首尾允许同时归零为尖端，防止翻面和无体积几何。
func validateShapeSections(sections []terrainShapeSection) error {
	if len(sections) < 2 || len(sections) > 32 {
		return bizerr.Parameter("放样截面需要2–32层")
	}
	hasVolume := false
	for i, section := range sections {
		for _, value := range []float64{section.Y, section.Width, section.Depth, section.OffsetX, section.OffsetZ} {
			if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > 100 {
				return bizerr.Parameter("放样截面数值无效")
			}
		}
		if section.Width < 0 || section.Depth < 0 || (i > 0 && section.Y <= sections[i-1].Y) {
			return bizerr.Parameter("截面须按高度递增，半宽半深不能为负")
		}
		if (section.Width == 0 || section.Depth == 0) &&
			(section.Width != 0 || section.Depth != 0 || (i > 0 && i < len(sections)-1)) {
			return bizerr.Parameter("仅首尾截面可同时归零为尖端")
		}
		hasVolume = hasVolume || section.Width > 0
	}
	if !hasVolume {
		return bizerr.Parameter("放样体至少需要一个非零截面")
	}
	return nil
}
