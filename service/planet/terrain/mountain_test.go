package terrain

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"senspace/pkg/bizerr"
)

// 山体参数必须完整往返；非法高度、节点和重复身份不能发布。
func TestEditableMountainState(t *testing.T) {
	mountain := terrainMountain{Id: "mountain", Version: 1, Center: []float64{0, 0}, Height: 32, Radius: 8, Seed: 1867, Sediment: 1, Grass: 1, Gravel: .4, Erosion: 1, Texture: "marble",
		FootprintScales: []float64{1.55, 1, .5, 1, 1, 1, 1, .87},
		FootprintAngles: []float64{.20, -.33, math.Pi / 4, -math.Pi / 4},
		Branches:        []terrainMountainBranch{{Id: "ridge", InnerSteepness: .8, Points: []terrainMountainNode{{Id: "root", X: .2, Z: 0, Height: .6, Width: .35}, {Id: "tip", X: 1, Z: .5, Height: .7, Width: .3}}}}}
	data, err := json.Marshal(mountain)
	if err != nil {
		t.Fatal(err)
	}
	source := `{"platforms":[{"id":"p1","kind":"platform","materialId":"grass","transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[64,1,64]},"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]},"mountains":[MOUNTAIN]}],"objects":[]}`
	normalized, err := validateState(json.RawMessage(strings.ReplaceAll(source, "MOUNTAIN", string(data))))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(normalized), string(data)) {
		t.Fatalf("山地参数丢失: %s", normalized)
	}
	if _, err := validateState(normalized); err != nil {
		t.Fatalf("无法读取已保存的山体纹理: %v", err)
	}
	reshaped := mountain
	brushChunk := terrainHeightChunk{X: -1, Z: 0, Encoding: "delta-rle-v1", Data: "AcgB/x8A"}
	reshaped.Brush = &terrainMountainBrush{Radius: 8, Height: 32, Chunks: []terrainHeightChunk{brushChunk}}
	reshaped.FootprintScales = make([]float64, 128)
	for i := range reshaped.FootprintScales {
		reshaped.FootprintScales[i] = .85 + .2*math.Sin(float64(i)*math.Pi/64)
	}
	reshaped.FootprintScales[0], reshaped.FootprintScales[64] = 3, .25
	data, err = json.Marshal(reshaped)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err = validateState(json.RawMessage(strings.Replace(source, "MOUNTAIN", string(data), 1)))
	if err != nil || !strings.Contains(string(normalized), string(data)) {
		t.Fatalf("山面笔刷、轮廓与四个编号位置无法完整保存: %v", err)
	}
	refined := mountain
	refined.FootprintSampleAngles = []float64{0, .004, .008, .014}
	refined.FootprintScales = []float64{1, 1.2, 1.55, 1}
	data, err = json.Marshal(refined)
	if err != nil {
		t.Fatal(err)
	}
	withLegacy := strings.TrimSuffix(string(data), "}") + `,"footprintRanges":[0.2,0.4,0.2,0.2]}`
	normalized, err = validateState(json.RawMessage(strings.Replace(source, "MOUNTAIN", withLegacy, 1)))
	if err != nil || !strings.Contains(string(normalized), string(data)) || strings.Contains(string(normalized), "footprintRanges") {
		t.Fatalf("应保留轮廓采样并丢弃旧的编辑范围: %v", err)
	}
	for _, brush := range []terrainMountainBrush{
		{Radius: 0, Height: 32, Chunks: []terrainHeightChunk{brushChunk}},
		{Radius: 8, Height: 32, Chunks: []terrainHeightChunk{brushChunk, brushChunk}},
		{Radius: 8, Height: 32, Chunks: []terrainHeightChunk{{Encoding: "delta-rle-v1", Data: "AQ=="}}},
	} {
		invalid := mountain
		invalid.Brush = &brush
		if validateTerrainMountains([]terrainMountain{invalid}) == nil {
			t.Fatal("接受了无效山面笔划", brush)
		}
	}
	for _, angles := range [][]float64{{}, {0, 0, 0}, {0, 0, 0, 0, 0}, {0, 0, math.Pi/4 + .001, 0}, {-math.Pi/4 - .001, 0, 0, 0}, {0, math.NaN(), 0, 0}} {
		invalid := mountain
		invalid.FootprintAngles = angles
		if validateTerrainMountains([]terrainMountain{invalid}) == nil {
			t.Fatalf("接受无效的山体编号位置: %v", angles)
		}
	}
	for _, scales := range [][]float64{{}, {1}, {3.01, 1, 1, 1, 1, 1, 1, 1}, {1, 1, 1, 1, 1, 1, 1, .24}} {
		invalid := mountain
		invalid.FootprintScales = scales
		if validateTerrainMountains([]terrainMountain{invalid}) == nil {
			t.Fatalf("接受了无效的山脚轮廓: %v", scales)
		}
	}
	for _, angles := range [][]float64{{}, {0, .008}, {0, .008, .004, .014}, {0, .004, .008, 2 * math.Pi}} {
		invalid := refined
		invalid.FootprintSampleAngles = angles
		if validateTerrainMountains([]terrainMountain{invalid}) == nil {
			t.Fatalf("接受了无效的山脚轮廓采样角: %v", angles)
		}
	}
	for _, height := range []float64{math.NaN(), math.Inf(1), 1000.01, -1} {
		invalid := mountain
		invalid.Height = height
		if validateTerrainMountains([]terrainMountain{invalid}) == nil {
			t.Fatalf("接受非法山高 %v", height)
		}
	}
	if validateTerrainMountains([]terrainMountain{mountain, mountain}) == nil {
		t.Fatal("接受重复山地身份")
	}
	mountain.Branches[0].Points[1].X = 4
	if validateTerrainMountains([]terrainMountain{mountain}) == nil {
		t.Fatal("接受越界山脊")
	}
	styled := terrainMountain{Id: "snow", Version: 1, Center: []float64{0, 0}, Height: .72, Radius: .5, Seed: 1867,
		Sediment: 1, Grass: 1, Gravel: .4, Erosion: 1, Material: "blue-snow", Profile: "alpine", Branches: []terrainMountainBranch{}}
	if err := validateTerrainMountains([]terrainMountain{styled}); err != nil {
		t.Fatalf("合法雪峰参数被拒绝: %v", err)
	}
	styled.Texture = "alpine-rock"
	if err := validateTerrainMountains([]terrainMountain{styled}); err != nil {
		t.Fatalf("雪峰无法使用青石纹理: %v", err)
	}
	styled.Texture = "unknown"
	if validateTerrainMountains([]terrainMountain{styled}) == nil {
		t.Fatal("接受非法山体纹理")
	}
	styled.Texture = ""
	styled.Material = "unknown"
	if validateTerrainMountains([]terrainMountain{styled}) == nil {
		t.Fatal("接受非法山体材质")
	}
	styled.Material = "blue-snow"
	styled.Profile = "unknown"
	if validateTerrainMountains([]terrainMountain{styled}) == nil {
		t.Fatal("接受非法山峰形态")
	}
}

// 岩台参数经严格解码与规范化后完整保留，并与山脊共用身份和容量校验。
func TestMountainLedgeState(t *testing.T) {
	const ledge = `{"id":"ledge","x":0.4,"z":-0.2,"height":0.5,"radius":0.2,"aspect":0.8,"rotation":0.7,"grass":0}`
	const source = `{"platforms":[{"id":"p1","kind":"platform","materialId":"grass","transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[64,1,64]},"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]},"mountains":[{"id":"mountain","version":1,"center":[0,0],"height":8,"radius":8,"rotation":0,"seed":1867,"branches":[{"id":"ridge","innerSteepness":0.8,"points":[{"id":"root","x":0.2,"z":0,"height":0.6,"width":0.35},{"id":"tip","x":1,"z":0.5,"height":0.7,"width":0.3}]}],"ledges":LEDGES,"sediment":1,"grass":1,"gravel":0.4,"erosion":1}]}],"objects":[]}`
	stateWithLedges := func(ledges string) json.RawMessage {
		return json.RawMessage(strings.Replace(source, "LEDGES", ledges, 1))
	}
	normalized, err := validateState(stateWithLedges("[" + ledge + "]"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(normalized), `"ledges":[`+ledge+`]`) {
		t.Fatalf("岩台参数丢失: %s", normalized)
	}
	if _, err := validateState(normalized); err != nil {
		t.Fatalf("无法重新读取已保存的岩台: %v", err)
	}

	ledges := make([]string, 13)
	for i := range ledges {
		ledges[i] = strings.Replace(ledge, `"id":"ledge"`, fmt.Sprintf(`"id":"ledge-%d"`, i), 1)
	}
	for _, value := range []string{
		`[]`,
		"[" + strings.Replace(ledge, `"grass":0`, `"grass":2`, 1) + "]",
		"[" + strings.Join(ledges[:12], ",") + "]",
		`[{"id":"low","x":-4,"z":-4,"height":0.01,"radius":0.04,"aspect":0.4,"rotation":` + fmt.Sprint(-math.Pi*8) + `},` +
			`{"id":"high","x":4,"z":4,"height":1.25,"radius":0.65,"aspect":1,"rotation":` + fmt.Sprint(math.Pi*8) + `}]`,
	} {
		if _, err := validateState(stateWithLedges(value)); err != nil {
			t.Fatalf("拒绝合法岩台: %v", err)
		}
	}

	for _, test := range []struct {
		name   string
		ledges string
	}{
		{"over capacity", "[" + strings.Join(ledges, ",") + "]"},
		{"duplicate identity", "[" + ledge + "," + ledge + "]"},
		{"branch identity conflict", "[" + strings.Replace(ledge, `"ledge"`, `"ridge"`, 1) + "]"},
		{"node identity conflict", "[" + strings.Replace(ledge, `"ledge"`, `"root"`, 1) + "]"},
		{"empty identity", "[" + strings.Replace(ledge, `"ledge"`, `""`, 1) + "]"},
		{"invalid collection", `{}`},
		{"invalid x", "[" + strings.Replace(ledge, `"x":0.4`, `"x":-4.01`, 1) + "]"},
		{"invalid z", "[" + strings.Replace(ledge, `"z":-0.2`, `"z":4.01`, 1) + "]"},
		{"height too low", "[" + strings.Replace(ledge, `"height":0.5`, `"height":0`, 1) + "]"},
		{"height too high", "[" + strings.Replace(ledge, `"height":0.5`, `"height":1.26`, 1) + "]"},
		{"radius too small", "[" + strings.Replace(ledge, `"radius":0.2`, `"radius":0.03`, 1) + "]"},
		{"radius too large", "[" + strings.Replace(ledge, `"radius":0.2`, `"radius":0.66`, 1) + "]"},
		{"aspect too small", "[" + strings.Replace(ledge, `"aspect":0.8`, `"aspect":0.39`, 1) + "]"},
		{"aspect too large", "[" + strings.Replace(ledge, `"aspect":0.8`, `"aspect":1.01`, 1) + "]"},
		{"invalid rotation", "[" + strings.Replace(ledge, `"rotation":0.7`, `"rotation":26`, 1) + "]"},
		{"grass too low", "[" + strings.Replace(ledge, `"grass":0`, `"grass":-0.1`, 1) + "]"},
		{"grass too high", "[" + strings.Replace(ledge, `"grass":0`, `"grass":2.1`, 1) + "]"},
		{"nonfinite height", "[" + strings.Replace(ledge, `"height":0.5`, `"height":1e999`, 1) + "]"},
		{"unknown field", "[" + strings.Replace(ledge, `"aspect":0.8`, `"aspect":0.8,"unknownField":1`, 1) + "]"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := validateState(stateWithLedges(test.ledges)); !bizerr.IsKind(err, bizerr.KindParameter) {
				t.Fatalf("期望参数错误，得到 %v", err)
			}
		})
	}
}

// 洞室与既有岩台一起保存，严格校验容量、有限参数和跨部位身份。
func TestMountainCaveState(t *testing.T) {
	cave := terrainMountainCave{Id: "cave", X: .4, Z: -.3, Height: .45, Radius: .18, Aspect: .8, Depth: .5, Rotation: .7, Pitch: .25, Texture: "mountain", FloorTexture: "loess"}
	mountain := terrainMountain{Id: "mountain", Version: 1, Center: []float64{0, 0}, Height: 8, Radius: 8, Seed: 1867,
		Branches: []terrainMountainBranch{}, Caves: []terrainMountainCave{cave},
		Ledges:   []terrainMountainLedge{{Id: "ledge", X: .4, Z: -.3, Height: .45, Radius: .25, Aspect: .8}},
		Sediment: 1, Grass: 1, Gravel: .4, Erosion: 1}
	data, err := json.Marshal(mountain)
	if err != nil {
		t.Fatal(err)
	}
	source := `{"platforms":[{"id":"p1","kind":"platform","materialId":"grass","transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[64,1,64]},"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]},"mountains":[MOUNTAIN]}],"objects":[]}`
	normalized, err := validateState(json.RawMessage(strings.Replace(source, "MOUNTAIN", string(data), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(normalized), `"caves":[`) || !strings.Contains(string(normalized), `"ledges":[`) {
		t.Fatalf("洞室或原岩台参数丢失: %s", normalized)
	}
	if _, err := validateState(normalized); err != nil {
		t.Fatalf("山洞无法重新读取: %v", err)
	}
	if !strings.Contains(string(normalized), `"texture":"mountain"`) || !strings.Contains(string(normalized), `"floorTexture":"loess"`) {
		t.Fatalf("山洞纹理设置丢失: %s", normalized)
	}
	for _, texture := range []string{"plain", "limestone", "mountain", "loess", "grass", "wood", "steel", "marble"} {
		state := strings.Replace(string(normalized), `"texture":"mountain"`, `"texture":"`+texture+`"`, 1)
		state = strings.Replace(state, `"floorTexture":"loess"`, `"floorTexture":"`+texture+`"`, 1)
		result, err := validateState(json.RawMessage(state))
		if err != nil || !strings.Contains(string(result), `"texture":"`+texture+`"`) || !strings.Contains(string(result), `"floorTexture":"`+texture+`"`) {
			t.Fatalf("公共纹理 %q 无法在洞壁和洞底往返: %v", texture, err)
		}
	}
	for name, change := range map[string]func(*terrainMountainCave){
		"empty id":      func(c *terrainMountainCave) { c.Id = "" },
		"ledge id":      func(c *terrainMountainCave) { c.Id = "ledge" },
		"nonfinite":     func(c *terrainMountainCave) { c.Radius = math.NaN() },
		"small radius":  func(c *terrainMountainCave) { c.Radius = .03 },
		"large aspect":  func(c *terrainMountainCave) { c.Aspect = 1.6 },
		"depth":         func(c *terrainMountainCave) { c.Depth = 0 },
		"pitch":         func(c *terrainMountainCave) { c.Pitch = math.Pi },
		"position":      func(c *terrainMountainCave) { c.X = 4.1 },
		"wall texture":  func(c *terrainMountainCave) { c.Texture = "missing" },
		"floor texture": func(c *terrainMountainCave) { c.FloorTexture = "missing" },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := cave
			change(&invalid)
			copy := mountain
			copy.Caves = []terrainMountainCave{invalid}
			if err := validateTerrainMountains([]terrainMountain{copy}); !bizerr.IsKind(err, bizerr.KindParameter) {
				t.Fatalf("应拒绝损坏洞室，得到 %v", err)
			}
		})
	}
	mountain.Caves = make([]terrainMountainCave, 9)
	for i := range mountain.Caves {
		mountain.Caves[i] = cave
		mountain.Caves[i].Id = fmt.Sprintf("cave-%d", i)
	}
	if validateTerrainMountains([]terrainMountain{mountain}) == nil {
		t.Fatal("接受超出容量的洞室")
	}
}

// 三维截面可折返、可独立改宽，严格往返后保持路径与总长，拒绝超量或损坏节点。
func TestMountainCavePathState(t *testing.T) {
	path := []terrainMountainCaveNode{{Id: "a", Z: .2, Width: 1}, {Id: "b", X: .2, Y: .1, Z: .4, Width: .6}, {Id: "c", X: .5, Y: .2, Z: .3, Width: 2}}
	height := .9
	path[1].Height = &height
	length, previous := 0.0, terrainMountainCaveNode{}
	for _, p := range path {
		length += math.Sqrt(math.Pow(p.X-previous.X, 2) + math.Pow(p.Y-previous.Y, 2) + math.Pow(p.Z-previous.Z, 2))
		previous = p
	}
	cave := terrainMountainCave{Id: "cave", Height: .5, Radius: .1, Aspect: .8, Depth: length, Path: path}
	mountain := terrainMountain{Id: "mountain", Version: 1, Center: []float64{0, 0}, Height: 8, Radius: 8, Seed: 1867,
		Branches: []terrainMountainBranch{}, Caves: []terrainMountainCave{cave}, Sediment: 1, Grass: 1, Gravel: .4, Erosion: 1}
	data, err := json.Marshal(mountain)
	if err != nil {
		t.Fatal(err)
	}
	source := `{"platforms":[{"id":"p1","kind":"platform","materialId":"grass","transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[64,1,64]},"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]},"mountains":[MOUNTAIN]}],"objects":[]}`
	normalized, err := validateState(json.RawMessage(strings.Replace(source, "MOUNTAIN", string(data), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(normalized), `"path":[`) || !strings.Contains(string(normalized), `"width":2`) {
		t.Fatalf("通道截面丢失: %s", normalized)
	}
	if _, err := validateState(normalized); err != nil {
		t.Fatalf("无法重新读取通道: %v", err)
	}
	for name, change := range map[string]func(*terrainMountainCave){
		"empty":      func(c *terrainMountainCave) { c.Path = []terrainMountainCaveNode{} },
		"too many":   func(c *terrainMountainCave) { c.Path = append(c.Path, append(c.Path, c.Path...)...) },
		"width":      func(c *terrainMountainCave) { c.Path[1].Width = 0 },
		"height":     func(c *terrainMountainCave) { invalid := 0.0; c.Path[1].Height = &invalid },
		"position":   func(c *terrainMountainCave) { c.Path[1].Y = 4.1 },
		"nonfinite":  func(c *terrainMountainCave) { c.Path[1].X = math.NaN() },
		"duplicate":  func(c *terrainMountainCave) { c.Path[1].Id = c.Path[0].Id },
		"coincident": func(c *terrainMountainCave) { c.Path[1] = c.Path[0]; c.Path[1].Id = "other" },
		"depth":      func(c *terrainMountainCave) { c.Depth = .1 },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := cave
			invalid.Path = append([]terrainMountainCaveNode{}, cave.Path...)
			change(&invalid)
			copy := mountain
			copy.Caves = []terrainMountainCave{invalid}
			if err := validateTerrainMountains([]terrainMountain{copy}); !bizerr.IsKind(err, bizerr.KindParameter) {
				t.Fatalf("应拒绝损坏路径，得到 %v", err)
			}
		})
	}
}
