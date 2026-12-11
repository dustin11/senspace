package terrain

import (
	"encoding/json"
	"math"

	"senspace/pkg/bizerr"
)

// 山坡和湖岸的编号点共用径向比例范围与采样上限。
const (
	minTerrainContourScale   = 0.25
	maxTerrainContourScale   = 3
	maxTerrainContourSamples = 1024
)

// 非等角方位从零开始严格递增，与轮廓值一一对应。
func validTerrainContourSampleAngles(angles []float64, count int) bool {
	if count < 3 || count > maxTerrainContourSamples || len(angles) != count || angles[0] != 0 {
		return false
	}
	for i := 1; i < len(angles); i++ {
		if !(angles[i] > angles[i-1] && angles[i] < 2*math.Pi) {
			return false
		}
	}
	return true
}

// 山脊控制点，尺寸为相对主山的比例。
type terrainMountainNode struct {
	// 稳定身份与局部坐标。
	Id string  `json:"id"`
	X  float64 `json:"x"`
	Z  float64 `json:"z"`
	// 相对高度和半宽。
	Height float64 `json:"height"`
	Width  float64 `json:"width"`
}

// 可弯曲的侧峰山脊。
type terrainMountainBranch struct {
	// 稳定身份、有序节点及内侧陡度。
	Id             string                `json:"id"`
	Points         []terrainMountainNode `json:"points"`
	InnerSteepness float64               `json:"innerSteepness"`
}

// 雕入山体的局部岩台，位置和大小相对山半径，高程相对山高。
type terrainMountainLedge struct {
	// 稳定身份与山局部中心。
	Id string  `json:"id"`
	X  float64 `json:"x"`
	Z  float64 `json:"z"`
	// 顶面高度、长轴半径、短长轴比例及朝向。
	Height   float64 `json:"height"`
	Radius   float64 `json:"radius"`
	Aspect   float64 `json:"aspect"`
	Rotation float64 `json:"rotation"`
	// 可选草量，缺省时不写入记录，显式零值仍须保留。
	Grass *float64 `json:"grass,omitempty"`
}

// 洞口右、上、向内标架中的通道截面，与山脊二维节点分开校验。
type terrainMountainCaveNode struct {
	// 稳定身份、相对山半径的三维坐标及相对洞口的宽度。
	Id    string  `json:"id"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Z     float64 `json:"z"`
	Width float64 `json:"width"`
	// 保留岩棚净高，缺省时随宽度等比变化。
	Height *float64 `json:"height,omitempty"`
}

// 独立体积洞室，尺寸相对山半径，高程相对山高。
type terrainMountainCave struct {
	// 稳定身份与洞口中心。
	Id     string  `json:"id"`
	X      float64 `json:"x"`
	Z      float64 `json:"z"`
	Height float64 `json:"height"`
	// 半宽、高宽比与向内深度。
	Radius float64 `json:"radius"`
	Aspect float64 `json:"aspect"`
	Depth  float64 `json:"depth"`
	// 洞口外法线的朝向和仰角。
	Rotation float64 `json:"rotation"`
	Pitch    float64 `json:"pitch"`
	// 有序通道截面，缺省时保留自然岩棚；末点为可自由拖动的洞底。
	Path []terrainMountainCaveNode `json:"path,omitempty"`
	// 洞壁与洞底纹理独立保存，空值分别使用层岩与黄土。
	Texture      string `json:"texture,omitempty"`
	FloorTexture string `json:"floorTexture,omitempty"`
}

// 山面笔刷在山的局部标架内保存首次编辑的尺寸及压缩增量。
type terrainMountainBrush struct {
	Radius float64              `json:"radius"`
	Height float64              `json:"height"`
	Chunks []terrainHeightChunk `json:"chunks"`
}

// 平台上的可重建山体，不保存派生网格或纹理。
type terrainMountain struct {
	// 稳定身份和算法版本。
	Id      string `json:"id"`
	Version int    `json:"version"`
	// 平台局部落点、山高、半径与朝向。
	Center   []float64 `json:"center"`
	Height   float64   `json:"height"`
	Radius   float64   `json:"radius"`
	Rotation float64   `json:"rotation"`
	// 稳定随机源与侧峰定义。
	Seed     int64                   `json:"seed"`
	Branches []terrainMountainBranch `json:"branches"`
	// 从山局部正 X 轴等角采样的山脚伸缩量，旧记录使用八个采样。
	FootprintScales []float64 `json:"footprintScales,omitempty"`
	// 细化后的角度与山脚伸缩量一一对应。
	FootprintSampleAngles []float64 `json:"footprintSampleAngles,omitempty"`
	// 四个编号在各自四分之一圈内的角度偏移，与山形独立保存。
	FootprintAngles []float64 `json:"footprintAngles,omitempty"`
	// 接受旧客户端传来的编辑范围，写入文档前移除。
	LegacyFootprintRanges json.RawMessage `json:"footprintRanges,omitempty"`
	// 山面笔刷与整山变换一起保存。
	Brush *terrainMountainBrush `json:"brush,omitempty"`
	// 没有雕刻时省略岩台定义。
	Ledges []terrainMountainLedge `json:"ledges,omitempty"`
	// 没有开洞的山体省略体积雕刻。
	Caves []terrainMountainCave `json:"caves,omitempty"`
	// 同次地形的地表强度。
	Sediment float64 `json:"sediment"`
	Grass    float64 `json:"grass"`
	Gravel   float64 `json:"gravel"`
	Erosion  float64 `json:"erosion"`
	// 可选山体材质风格与峰形轮廓，空值沿用默认青石巨岩。
	Material string `json:"material,omitempty"`
	Profile  string `json:"profile,omitempty"`
	// 单独保存显示纹理，原样品的几何参数保持独立。
	Texture string `json:"texture,omitempty"`
}

// 校验山体和曲线容量，防止不可重建或无限量生成的发布参数。
func validateTerrainMountains(mountains []terrainMountain) error {
	if len(mountains) > 8 {
		return bizerr.Parameter("山地数量超过上限")
	}
	ids := make(map[string]struct{})
	valid := func(n, low, high float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) && n >= low && n <= high }
	for mountainIndex := range mountains {
		m := &mountains[mountainIndex]
		if err := validateTerrainRecordId(m.Id, ids); err != nil {
			return err
		}
		if m.Texture != "" && m.Texture != "alpine-rock" {
			m.Texture = normalizeSurfaceMaterialID(m.Texture)
		}
		if m.Version != 1 || len(m.Center) != 2 || !valid(m.Center[0], -10000, 10000) || !valid(m.Center[1], -10000, 10000) ||
			!valid(m.Radius, .5, 500) || !valid(m.Height, .2, 1000) ||
			!valid(m.Rotation, -math.Pi*8, math.Pi*8) || m.Seed < 0 || m.Seed > 2147483647 ||
			!valid(m.Sediment, 0, 2) || !valid(m.Grass, 0, 2) || !valid(m.Gravel, 0, 2) || !valid(m.Erosion, 0, 2) ||
			(m.Material != "" && m.Material != "alpine-rock" && m.Material != "blue-snow") ||
			(m.Texture != "" && m.Texture != "alpine-rock" && !IsAllowedSurfaceMaterialID(m.Texture)) ||
			(m.Profile != "" && m.Profile != "boulder" && m.Profile != "alpine") || len(m.Branches) > 6 {
			return bizerr.Parameter("山地参数无效")
		}
		if brush := m.Brush; brush != nil {
			if !valid(brush.Radius, .5, 500) || !valid(brush.Height, .2, 1000) {
				return bizerr.Parameter("山面笔刷尺寸无效")
			}
			if err := validateTerrainHeightField(terrainHeightField{Version: 2, CellSize: .5, SamplesPerChunk: 64,
				HeightUnit: .005, ZeroCode: 32768, Enabled: len(brush.Chunks) > 0, Chunks: brush.Chunks}); err != nil {
				return err
			}
		}
		if m.FootprintScales != nil {
			if m.FootprintSampleAngles == nil && len(m.FootprintScales) != 8 && len(m.FootprintScales) != 128 {
				return bizerr.Parameter("山脚轮廓采样数量无效")
			}
			for _, scale := range m.FootprintScales {
				if !valid(scale, minTerrainContourScale, maxTerrainContourScale) {
					return bizerr.Parameter("山脚轮廓点无效")
				}
			}
		}
		if m.FootprintAngles != nil {
			if len(m.FootprintAngles) != 4 {
				return bizerr.Parameter("山脚轮廓须有四个编号")
			}
			for _, angle := range m.FootprintAngles {
				if !valid(angle, -math.Pi/4, math.Pi/4) {
					return bizerr.Parameter("山脚编号位置超出分区")
				}
			}
		}
		if m.FootprintSampleAngles != nil && !validTerrainContourSampleAngles(m.FootprintSampleAngles, len(m.FootprintScales)) {
			return bizerr.Parameter("山脚轮廓采样角无效")
		}
		nodes := make(map[string]struct{})
		if err := validateTerrainSculpt(m.Ledges, m.Caves, nodes); err != nil {
			return err
		}
		for _, branch := range m.Branches {
			if err := validateTerrainRecordId(branch.Id, nodes); err != nil {
				return err
			}
			if len(branch.Points) < 2 || len(branch.Points) > 8 || !valid(branch.InnerSteepness, 0, 1) {
				return bizerr.Parameter("山脊参数无效")
			}
			for _, p := range branch.Points {
				if err := validateTerrainRecordId(p.Id, nodes); err != nil {
					return err
				}
				if !valid(p.X, -3, 3) || !valid(p.Z, -3, 3) || !valid(p.Height, .05, 1) || !valid(p.Width, .08, .65) {
					return bizerr.Parameter("山脊控制点无效")
				}
			}
			if err := validateMountainRidgePath(branch.Points); err != nil {
				return err
			}
		}
	}
	return nil
}

// 山体与湖盆共用岩台、洞穴和通道截面的尺寸及身份约束。
func validateTerrainSculpt(ledges []terrainMountainLedge, caves []terrainMountainCave, ids map[string]struct{}) error {
	if len(ledges) > 12 {
		return bizerr.Parameter("每个地形部位最多雕刻 12 处平台")
	}
	if len(caves) > 8 {
		return bizerr.Parameter("每个地形部位最多雕刻 8 处洞穴")
	}
	valid := func(value, min, max float64) bool { return value >= min && value <= max }
	for caveIndex := range caves {
		cave := &caves[caveIndex]
		if err := validateTerrainRecordId(cave.Id, ids); err != nil {
			return err
		}
		if cave.Texture != "" {
			cave.Texture = normalizeSurfaceMaterialID(cave.Texture)
		}
		if cave.FloorTexture != "" && cave.FloorTexture != "rock" {
			cave.FloorTexture = normalizeSurfaceMaterialID(cave.FloorTexture)
		}
		minimumDepth, maximumDepth := .08, 2.0
		if cave.Path != nil {
			minimumDepth, maximumDepth = .02, 8
			if len(cave.Path) < 1 || len(cave.Path) > 8 {
				return bizerr.Parameter("洞穴通道截面数量无效")
			}
			previous := terrainMountainCaveNode{}
			length := 0.0
			for _, point := range cave.Path {
				if err := validateTerrainRecordId(point.Id, ids); err != nil {
					return err
				}
				distance := math.Sqrt(math.Pow(point.X-previous.X, 2) + math.Pow(point.Y-previous.Y, 2) + math.Pow(point.Z-previous.Z, 2))
				if !valid(point.X, -4, 4) || !valid(point.Y, -4, 4) || !valid(point.Z, -4, 4) || !valid(point.Width, .15, 3) ||
					(point.Height != nil && !valid(*point.Height, .15, 3)) || distance < .01 {
					return bizerr.Parameter("洞穴截面无效或相邻截面过近")
				}
				length += distance
				previous = point
			}
			if !valid(length, .02, 8) || math.Abs(length-cave.Depth) > 1e-6 {
				return bizerr.Parameter("洞穴路径长度无效")
			}
		}
		if !valid(cave.X, -4, 4) || !valid(cave.Z, -4, 4) || !valid(cave.Height, .01, 1.25) ||
			!valid(cave.Radius, .04, .65) || !valid(cave.Aspect, .35, 1.5) || !valid(cave.Depth, minimumDepth, maximumDepth) ||
			!valid(cave.Rotation, -math.Pi*8, math.Pi*8) || !valid(cave.Pitch, -math.Pi/2, math.Pi/2) ||
			(cave.Texture != "" && !IsAllowedSurfaceMaterialID(cave.Texture)) ||
			(cave.FloorTexture != "" && cave.FloorTexture != "rock" && !IsAllowedSurfaceMaterialID(cave.FloorTexture)) {
			return bizerr.Parameter("洞穴参数无效")
		}
	}
	for _, ledge := range ledges {
		if err := validateTerrainRecordId(ledge.Id, ids); err != nil {
			return err
		}
		if !valid(ledge.X, -4, 4) || !valid(ledge.Z, -4, 4) || !valid(ledge.Height, .01, 1.25) ||
			!valid(ledge.Radius, .04, .65) || !valid(ledge.Aspect, .4, 1) || !valid(ledge.Rotation, -math.Pi*8, math.Pi*8) ||
			(ledge.Grass != nil && !valid(*ledge.Grass, 0, 2)) {
			return bizerr.Parameter("雕刻平台参数无效")
		}
	}
	return nil
}

// 路径保持连接主山，拒绝重合节点和自交控制线。
func validateMountainRidgePath(points []terrainMountainNode) error {
	if math.Hypot(points[0].X, points[0].Z) > .65 {
		return bizerr.Parameter("山脊根部须保留在主山山肩内")
	}
	cross := func(a, b, c terrainMountainNode) float64 { return (b.X-a.X)*(c.Z-a.Z) - (b.Z-a.Z)*(c.X-a.X) }
	for i := 0; i < len(points)-1; i++ {
		a, b := points[i], points[i+1]
		if math.Hypot(a.X-b.X, a.Z-b.Z) < .04 {
			return bizerr.Parameter("相邻山脊节点过近")
		}
		for j := i + 2; j < len(points)-1; j++ {
			c, d := points[j], points[j+1]
			if math.Max(a.X, b.X) < math.Min(c.X, d.X) || math.Max(c.X, d.X) < math.Min(a.X, b.X) ||
				math.Max(a.Z, b.Z) < math.Min(c.Z, d.Z) || math.Max(c.Z, d.Z) < math.Min(a.Z, b.Z) {
				continue
			}
			if cross(a, b, c)*cross(a, b, d) <= 0 && cross(c, d, a)*cross(c, d, b) <= 0 {
				return bizerr.Parameter("山脊不能交叉或闭合")
			}
		}
	}
	return nil
}
