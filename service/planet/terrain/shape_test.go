package terrain

import (
	"encoding/json"
	"strings"
	"testing"
)

// 好运匣只接受内置奖项。保留空奖池以及百分之一精度的概率。
func TestStarbellPool(t *testing.T) {
	shape := &terrainShape{Version: 1, Parameters: map[string]float64{"width": 1, "height": 1, "depth": 1, "bevel": 0, "smooth": 1},
		Style: terrainShapeStyle{Color: "#ffffff", Emissive: "#000000", Opacity: 1, Roughness: .4}}
	for _, pool := range []map[string]int{{}, {"Jeep": 1, "ClassicalLamp": 9998, "FishTank": 1}, {"Jeep": 10000, "FishTank": 10000}} {
		if pool["Jeep"] == 10000 {
			shape.StarbellPrices = map[string]int{"Jeep": 0, "FishTank": 999999}
		}
		shape.Starbell = &pool
		if err := validateTerrainShape("shape-box", shape); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(shape)
		if err != nil {
			t.Fatal(err)
		}
		raw := `{"platforms":[],"objects":[{"id":"clock-bell","kind":"object","presetId":"shape-box","variantSeed":0,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1.04,1.28,0.6]},"shape":` + string(data) + `}]}`
		saved, err := validateState(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(saved), `"starbell":`) {
			t.Fatal("地形存档丢失好运匣配置")
		}
		var doc struct {
			Objects []struct {
				Shape terrainShape `json:"shape"`
			} `json:"objects"`
		}
		if err = json.Unmarshal(saved, &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Objects) != 1 {
			t.Fatal("好运匣未保存")
		}
		restored := doc.Objects[0].Shape
		if shape.StarbellPrices != nil {
			if n, ok := restored.StarbellPrices["Jeep"]; !ok || n != 0 || restored.StarbellPrices["FishTank"] != 999999 {
				t.Fatal("参考价未正确保存")
			}
		}
		if restored.Starbell == nil || (*restored.Starbell)["Jeep"] != pool["Jeep"] {
			t.Fatal("好运匣配置丢失")
		}
	}
	shape.Starbell = nil
	if validateTerrainShape("shape-box", shape) == nil {
		t.Fatal("普通木柜不可配置参考价")
	}
	pool := map[string]int{"Jeep": 1}
	shape.Starbell = &pool
	for _, prices := range []map[string]int{{"Jeep": -1}, {"Jeep": 1000000}, {"unknown": 1}} {
		shape.StarbellPrices = prices
		if validateTerrainShape("shape-box", shape) == nil {
			t.Fatalf("错误地接受了参考价 %v", prices)
		}
	}
	shape.StarbellPrices = nil
	for _, pool := range []map[string]int{{"Jeep": 10001}, {"Jeep": -1}, {"unknown": 1}} {
		shape.Starbell = &pool
		if validateTerrainShape("shape-box", shape) == nil {
			t.Fatalf("错误地接受了奖池 %v", pool)
		}
	}
}

// 棱脊扩展兼容平面挤出，并拒绝会产生翻面或交叠的参数组合。
func TestRidgedExtrusion(t *testing.T) {
	shape := &terrainShape{Version: 1, Parameters: map[string]float64{"depth": .1, "bevel": 0},
		Profile: [][]float64{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}},
		Style:   terrainShapeStyle{Color: "#ffffff", Emissive: "#000000", Opacity: 1, Roughness: .4}}
	if err := validateTerrainShape("shape-extrude", shape); err != nil {
		t.Fatal(err)
	}
	shape.Parameters["ridge"] = .2
	shape.Parameters["mirror"] = 1
	if err := validateTerrainShape("shape-extrude", shape); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(shape)
	if err != nil {
		t.Fatal(err)
	}
	var restored terrainShape
	if err = json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Parameters["ridge"] != .2 {
		t.Fatal("棱脊参数丢失")
	}
	if restored.Parameters["mirror"] != 1 {
		t.Fatal("挤出镜像参数丢失")
	}
	shape.Parameters["bevel"] = .02
	if validateTerrainShape("shape-extrude", shape) == nil {
		t.Fatal("倒角与棱脊不能同时使用")
	}
	shape.Parameters["bevel"] = 0
	shape.Holes = [][][]float64{{{-.1, -.1}, {.1, -.1}, {0, .1}}}
	if validateTerrainShape("shape-extrude", shape) == nil {
		t.Fatal("棱脊不能带孔")
	}
	shape.Holes = nil
	shape.Profile = [][]float64{{0, 0}, {1, 0}, {.3, .3}, {0, 1}}
	if validateTerrainShape("shape-extrude", shape) == nil {
		t.Fatal("棱脊不能使用凹轮廓")
	}
}

// 声明式展台、公共外壳、音乐步盘和铺装叠加层在服务端校验与重编码中完整保留并拒绝越界配置。
func TestDeclarativeShapeCapabilities(t *testing.T) {
	offsetX := 0.25
	yaw := -0.57
	baseHz := 329.63
	polyUnits := -2.0
	shape := &terrainShape{
		Version: 1,
		Parameters: map[string]float64{
			"radius": 6.25, "height": 0.04, "topRadius": 6.25, "sides": 32,
		},
		Style:           terrainShapeStyle{Color: "#c8a47e", Emissive: "#000000", Opacity: 1, Roughness: 0.76},
		SupportObjectID: "deck-1",
		RoomShell:       true,
		Showcase: []terrainShowcaseSlot{
			{Plugin: "Jeep", OffsetX: &offsetX, Width: 0.95, Height: 0.5, Depth: 0.6, Yaw: &yaw},
		},
		MusicalDial: &terrainMusicalDial{
			Radius: 6.25, Orbit: 5.05, KeyRadius: 0.72,
			Tones: []float64{0, 2, 4, 5, 7, 9, 11, 12}, BaseHz: &baseHz,
			FaceTextureKey: "continents/1001/data/dial-face",
			LitTextureKey:  "continents/1001/data/dial-lit",
		},
		SurfaceOverlay: &terrainSurfaceOverlay{
			TextureKey: "continents/1001/data/boards",
			Mesh: terrainSurfaceOverlayMesh{
				Positions: []float64{0, 0, 0, 1, 0, 0, 0, 0, 1},
				UVs:       []float64{0, 0, 1, 0, 0, 1},
				Indices:   []int{0, 1, 2},
			},
			PolygonOffsetUnits: &polyUnits,
			AnchorObjectID:     "deck-1",
			AnchorOffset:       []float64{0, -0.2, -8.5},
		},
	}
	if err := validateTerrainShape("shape-prism", shape); err != nil {
		t.Fatalf("合法声明式扩展被误拒: %v", err)
	}
	data, err := json.Marshal(shape)
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"platforms":[],"objects":[{"id":"dial-1","kind":"object","presetId":"shape-prism","variantSeed":0,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"shape":` + string(data) + `}]}`
	saved, err := validateState(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("validateState 失败: %v", err)
	}
	for _, field := range []string{`"roomShell":true`, `"showcase":[`, `"musicalDial":{`, `"surfaceOverlay":{`, `"supportObjectId":"deck-1"`} {
		if !strings.Contains(string(saved), field) {
			t.Fatalf("保存后丢失声明式字段 %s: %s", field, string(saved))
		}
	}
	// 非法展品插件名与越界叠加索引应被拒绝。
	badShowcase := *shape
	badShowcase.Showcase = []terrainShowcaseSlot{{Plugin: "../evil", Width: 1, Height: 1, Depth: 1}}
	if validateTerrainShape("shape-prism", &badShowcase) == nil {
		t.Fatal("非法展台插件名应被拒绝")
	}
	badOverlay := *shape
	badOverlay.SurfaceOverlay = &terrainSurfaceOverlay{
		TextureKey: "k",
		Mesh:       terrainSurfaceOverlayMesh{Positions: []float64{0, 0, 0, 1, 0, 0, 0, 0, 1}, UVs: []float64{0, 0, 1, 0, 0, 1}, Indices: []int{0, 1, 99}},
	}
	if validateTerrainShape("shape-prism", &badOverlay) == nil {
		t.Fatal("越界铺装索引应被拒绝")
	}
}

// 球体细分参数可选，默认形状及显式低细分都可保存。
func TestRoundShapeSides(t *testing.T) {
	for _, id := range []string{"shape-dome", "shape-capsule", "shape-lathe"} {
		p := map[string]float64{"radius": .2, "height": .6}
		if id == "shape-dome" {
			p = map[string]float64{"radius": .2, "cut": 180, "wall": 0}
		}
		if id == "shape-lathe" {
			p = map[string]float64{"arc": 360}
		}
		shape := &terrainShape{Version: 1, Parameters: p,
			Style: terrainShapeStyle{Color: "#ffffff", Emissive: "#000000", Opacity: 1}}
		if id == "shape-lathe" {
			shape.Profile = [][]float64{{0, -.5}, {.4, 0}, {0, .5}}
		}
		if err := validateTerrainShape(id, shape); err != nil {
			t.Fatal(err)
		}
		if p["sides"] != 32 {
			t.Fatal("细分默认值不一致")
		}
		p["sides"] = 11
		if err := validateTerrainShape(id, shape); err != nil {
			t.Fatal(err)
		}
		for _, invalid := range []float64{5, 11.5, 65} {
			p["sides"] = invalid
			if validateTerrainShape(id, shape) == nil {
				t.Fatal("非法细分通过")
			}
		}
	}
}

// 新形状和旧形状混合发布后，服务端重编码不得丢弃源参数与机构。
func TestShapeStateRoundTrip(t *testing.T) {
	source := `{"platforms":[],"objects":[{"id":"shape-1","kind":"object","presetId":"shape-arc","variantSeed":0,"transform":{"position":[0,6,0],"rotation":[0,0,0],"scale":[1,1,1]},"shape":{"version":1,"name":"U形管","lod":{"important":true,"fixed":0},"parameters":{"radius":0.6,"tube":0.1,"wall":0.025,"start":0,"arc":180,"left":0.6,"right":0.6},"style":{"color":"#223344","roughness":0.5,"metalness":0.2,"opacity":1,"emissive":"#000000"},"rig":{"id":"joint-a","kind":"hinge","pivot":[0,0,0],"axis":[0,1,0],"min":-90,"max":90,"value":0,"keys":[{"time":0,"value":0},{"time":2,"value":60}]},"modifiers":[{"kind":"taper","amount":0.1}]}},{"id":"old-box","kind":"object","presetId":"box","variantSeed":0,"transform":{"position":[2,6,0],"rotation":[0,0,0],"scale":[1,1,1]}}]}`
	result, err := validateState(json.RawMessage(source))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"lod":{"important":true,"fixed":0}`, `"shape"`, `"wall":0.025`, `"rig"`, `"keys"`, `"modifiers"`, `"presetId":"box"`} {
		if !strings.Contains(string(result), field) {
			t.Fatalf("源字段丢失: %s", field)
		}
	}
	for _, mutation := range []string{
		strings.Replace(source, `"fixed":0`, `"fixed":3`, 1),
		strings.Replace(source, `"fixed":0`, `"fixed":1.5`, 1),
		strings.Replace(source, `"wall":0.025`, `"wall":0.2`, 1),
		strings.Replace(source, `"arc":180`, `"arc":0`, 1),
		strings.Replace(source, `"amount":0.1`, `"amount":-1`, 1),
		strings.Replace(source, `"axis":[0,1,0]`, `"axis":[0,0,0]`, 1),
		strings.Replace(source, `"time":2`, `"time":0`, 1),
	} {
		if _, err := validateState(json.RawMessage(mutation)); err == nil {
			t.Fatal("非法形状通过了发布校验")
		}
	}
}

// 场景和预制体的内墙方向经过发布、压缩和再次保存后仍一致。
func TestShapeInteriorFaceRoundTrip(t *testing.T) {
	const transform = `{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}`
	const style = `{"color":"#ffffff","roughness":0.5,"metalness":0,"opacity":1,"emissive":"#000000"}`
	const box = `"presetId":"shape-box","transform":` + transform + `,"shape":{"version":1,"interiorFace":"-x","parameters":{"width":1,"height":2,"depth":0.1,"bevel":0,"smooth":1},"style":` + style + `}`
	const wall = `"presetId":"shape-extrude","transform":` + transform + `,"shape":{"version":1,"interiorFace":"edge","profile":[[0,0],[2,0],[2,1],[0,1]],"parameters":{"depth":0.16,"bevel":0},"style":` + style + `}`
	const source = `{"platforms":[],"objects":[{"id":"wall","kind":"object",` + box + `}],"prefabs":[{"id":"house","kind":"prefab","name":"小屋","parts":[{` + wall + `}]}]}`
	state, err := validateState(json.RawMessage(source))
	if err != nil {
		t.Fatal(err)
	}
	block, err := packValidatedTerrainObjects(state)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := validateState(block)
	if err != nil {
		t.Fatal(err)
	}
	restored, packed, err := expandTerrainObjectBlock(saved)
	if err != nil || !packed {
		t.Fatal(packed, err)
	}
	for _, data := range []json.RawMessage{state, restored} {
		if !strings.Contains(string(data), `"interiorFace":"-x"`) || !strings.Contains(string(data), `"interiorFace":"edge"`) {
			t.Fatalf("内墙方向丢失 %s", data)
		}
	}
	for _, sign := range []string{"", "-"} {
		legacy := strings.Replace(source, `"interiorFace":"edge"`, `"name":"村舍侧墙","interiorFace":"`+sign+`x"`, 1)
		migrated, err := validateState(json.RawMessage(legacy))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(migrated), `"interiorFace":"`+sign+`z"`) {
			t.Fatalf("村舍侧墙内墙方向转换错误 %s", migrated)
		}
	}
	for _, invalid := range []string{
		strings.Replace(source, `"-x"`, `"edge"`, 1),
		strings.Replace(source, `"edge"`, `"x"`, 1),
		strings.Replace(source, `"edge"`, `""`, 1),
		strings.Replace(source, `"interiorFace"`, `"unknownFace"`, 1),
	} {
		if _, err := validateState(json.RawMessage(invalid)); err == nil {
			t.Fatal("非法内墙方向或未知字段通过了发布校验")
		}
	}
}

// 场景物件和预制体均保留棱面采样及中景细分，重存后不丢失可选字段。
func TestShapeSamplingAndMiddleSegments(t *testing.T) {
	const shape = `{"version":1,"sampling":"SAMPLING","lod":{"middleSegments":SEGMENTS},"parameters":{"radius":1,"height":1,"topRadius":0.5,"sides":6},"style":{"color":"#ffffff","roughness":0.5,"metalness":0,"opacity":1,"emissive":"#000000"}}`
	const source = `{"platforms":[],"objects":[{"id":"prism","kind":"object","presetId":"shape-prism","variantSeed":0,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"shape":SHAPE}],"prefabs":[{"id":"prefab","kind":"prefab","name":"棱台","parts":[{"presetId":"shape-prism","variantSeed":0,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"shape":SHAPE}],"vegetationPatches":[],"vegetationCoverageLayers":[]}]}`
	for _, sampling := range []string{"faceted", "smooth"} {
		for _, segments := range []string{"16", "24"} {
			t.Run(sampling+segments, func(t *testing.T) {
				shapeJSON := strings.NewReplacer("SAMPLING", sampling, "SEGMENTS", segments).Replace(shape)
				state := json.RawMessage(strings.ReplaceAll(source, "SHAPE", shapeJSON))
				normalized, err := validateState(state)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Count(string(normalized), `"sampling":"`+sampling+`"`) != 2 ||
					strings.Count(string(normalized), `"middleSegments":`+segments) != 2 {
					t.Fatalf("场景或预制体字段丢失: %s", normalized)
				}
				if _, err := validateState(normalized); err != nil {
					t.Fatalf("无法重新保存: %v", err)
				}
			})
		}
	}
	for _, test := range []struct {
		name     string
		sampling string
		segments string
	}{
		{"invalid sampling", "rounded", "16"},
		{"invalid segments", "smooth", "8"},
		{"fractional segments", "smooth", "16.5"},
		{"zero segments", "smooth", "0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			shapeJSON := strings.NewReplacer("SAMPLING", test.sampling, "SEGMENTS", test.segments).Replace(shape)
			if _, err := validateState(json.RawMessage(strings.ReplaceAll(source, "SHAPE", shapeJSON))); err == nil {
				t.Fatal("非法采样参数通过校验")
			}
		})
	}
}

// 场景和收藏预制体都经过真实存档编解码，遮蔽值在两次保存之间保持一致。
func TestShapeUVOcclusionRoundTrip(t *testing.T) {
	const grid = `[[0,255],[55,128]]`
	const shape = `{"version":1,"parameters":{"arc":360,"sides":16},"profile":[[0,0],[1,0],[0,1]],"uvOcclusion":GRID,"style":{"color":"#ffffff","roughness":0.4,"metalness":0.7,"opacity":1,"emissive":"#000000"}}`
	const part = `"presetId":"shape-lathe","variantSeed":0,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"shape":` + shape
	const state = `{"platforms":[],"objects":[{"id":"ring","kind":"object",` + part + `}],"prefabs":[{"id":"prefab","kind":"prefab","name":"金环","parts":[{` + part + `}],"vegetationPatches":[],"vegetationCoverageLayers":[]}]}`
	normalized := json.RawMessage(strings.ReplaceAll(state, "GRID", grid))
	for i := 0; i < 2; i++ {
		var err error
		normalized, err = validateState(normalized)
		if err != nil || strings.Count(string(normalized), `"uvOcclusion":`+grid) != 2 {
			t.Fatalf("遮蔽未在两种源中保留: %v", err)
		}
	}
	for _, invalid := range []string{`[]`, `[[0,1],[1]]`, `[[0,1],[1,-1]]`, `[[0,1],[1,256]]`, `[[0,1],[1,0.5]]`} {
		if _, err := validateState(json.RawMessage(strings.ReplaceAll(state, "GRID", invalid))); err == nil {
			t.Fatalf("非法 UV 遮蔽通过校验: %s", invalid)
		}
	}
}

// 网格校验阻止越界索引；轮廓点数量和数值受预算限制。
func TestShapeMeshAndBudget(t *testing.T) {
	valid := &terrainShapeMesh{Positions: []float64{0, 0, 0, 1, 0, 0, 0, 1, 0}, Indices: []int{0, 1, 2}}
	if err := validateTerrainShapeMesh(valid); err != nil {
		t.Fatal(err)
	}
	valid.Indices[2] = 9
	if err := validateTerrainShapeMesh(valid); err == nil {
		t.Fatal("越界索引未被拒绝")
	}
	if validShapePoints([][]float64{{0, 0}, {1, 0}, {0, 1}}, 2, 3) != true {
		t.Fatal("有效轮廓被拒绝")
	}
	if validShapePoints(make([][]float64, 129), 2, 3) {
		t.Fatal("过多控制点未被拒绝")
	}
}

// 与编辑器一致地拒绝无法生成有效孔洞或路径的存档。
func TestShapeTopologyValidation(t *testing.T) {
	outer := [][]float64{{-2, -2}, {2, -2}, {2, 2}, {-2, 2}}
	hole := [][]float64{{-.5, -.5}, {.5, -.5}, {.5, .5}, {-.5, .5}}
	if err := validateShapePolygon(outer, [][][]float64{hole}); err != nil {
		t.Fatal(err)
	}
	invalid := [][][]float64{
		{{-1, -1}, {1, 1}, {-1, 1}, {1, -1}},
		{{0, 0}, {1, 0}, {2, 0}},
		{{0, 0}, {0, 0}, {1, 1}},
	}
	for _, ring := range invalid {
		if validateShapePolygon(ring, nil) == nil {
			t.Fatal("非法轮廓通过")
		}
	}
	if validateShapePolygon(hole, [][][]float64{outer}) == nil {
		t.Fatal("外置孔洞通过")
	}
	if validateShapePolygon(outer, [][][]float64{hole, hole}) == nil {
		t.Fatal("重叠孔洞通过")
	}
	for _, path := range [][][]float64{{{0, 0, 0}, {0, 0, 0}}, {{0, 0, 0}, {1, 0, 0}, {0, 0, 0}}} {
		if validateShapePath(path) == nil {
			t.Fatal("退化路径通过")
		}
	}
	if err := validateShapePath([][]float64{{0, 0, 0}, {1, 0, 0}, {1, 1, 0}}); err != nil {
		t.Fatal(err)
	}
}

// 放样体保存后保留每层变宽、变深和偏移，并执行与前端一致的预算校验。
func TestLoftSections(t *testing.T) {
	shape := &terrainShape{Version: 1,
		Parameters: map[string]float64{"sides": 16, "roundness": 2, "arc": 180, "start": -90, "smooth": 0, "mirror": 1},
		Sections: []terrainShapeSection{
			{Y: -1, Width: 0, Depth: 0},
			{Y: 0, Width: .5, Depth: .3, OffsetX: .1, OffsetZ: .2},
			{Y: 1, Width: .2, Depth: .1},
		},
		Style: terrainShapeStyle{Color: "#ffffff", Emissive: "#000000", Opacity: 1},
	}
	if err := validateTerrainShape("shape-loft", shape); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(shape)
	if err != nil {
		t.Fatal(err)
	}
	source := `{"platforms":[],"objects":[{"id":"loft","kind":"object","presetId":"shape-loft","variantSeed":0,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"shape":` + string(encoded) + `}]}`
	result, err := validateState(json.RawMessage(source))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result), `"offsetX":0.1,"offsetZ":0.2`) {
		t.Fatal("放样截面在发布时丢失")
	}
	if !strings.Contains(string(result), `"mirror":1`) {
		t.Fatal("放样镜像参数在保存时丢失")
	}
	for _, mutation := range []string{
		strings.Replace(string(encoded), `"y":0`, `"y":-1`, 1),
		strings.Replace(string(encoded), `"width":0.5`, `"width":0`, 1),
		strings.Replace(string(encoded), `"sides":16`, `"sides":33`, 1),
		strings.Replace(string(encoded), `"smooth":0`, `"smooth":2`, 1),
		strings.Replace(string(encoded), `"mirror":1`, `"mirror":0.5`, 1),
		strings.Replace(string(encoded), `"mirror":1`, `"mirror":2`, 1),
	} {
		var invalid terrainShape
		if err := json.Unmarshal([]byte(mutation), &invalid); err != nil {
			t.Fatal(err)
		}
		if validateTerrainShape("shape-loft", &invalid) == nil {
			t.Fatal("非法放样截面通过校验")
		}
	}
	if validateShapeSections(make([]terrainShapeSection, 33)) == nil {
		t.Fatal("超过32层通过校验")
	}
	if validateShapeSections([]terrainShapeSection{{Y: -1}, {Y: 1}}) == nil {
		t.Fatal("无体积放样体通过校验")
	}
}

// 菱形局部弧必须跨角点，单条直边不能组成有效体积。
func TestLoftDiamondArc(t *testing.T) {
	shape := &terrainShape{Version: 1,
		Parameters: map[string]float64{"sides": 8, "roundness": 1, "arc": 70, "start": 10, "smooth": 1},
		Sections:   []terrainShapeSection{{Y: -1, Width: .5, Depth: .3}, {Y: 1, Width: .5, Depth: .3}},
		Style:      terrainShapeStyle{Color: "#ffffff", Emissive: "#000000", Opacity: 1},
	}
	if validateTerrainShape("shape-loft", shape) == nil {
		t.Fatal("菱形单边弧段不能通过校验")
	}
	shape.Parameters["start"] = -10
	if err := validateTerrainShape("shape-loft", shape); err != nil {
		t.Fatal(err)
	}
}

func TestTerrainPrimitiveVariantsRoundTrip(t *testing.T) {
	cases := []struct {
		id, field string
		shape     terrainShape
	}{
		{"shape-box", `"openBottom":1`, terrainShape{
			Parameters: map[string]float64{"width": 1, "height": 2, "depth": 3, "bevel": 0, "smooth": 2, "openBottom": 1},
		}},
		{"shape-pipe", `"openEnds":1`, terrainShape{
			Parameters: map[string]float64{"radius": .25, "height": 1, "sides": 8, "wall": 0, "square": 0, "openEnds": 1},
		}},
		{"shape-sweep", `"path":[[0,0,0],[0,1,0],[1,1,0],[1,1,1]]`, terrainShape{
			Parameters: map[string]float64{"radius": .08, "wall": 0, "square": 0, "aspect": 1, "polyline": 1, "sides": 8},
			Path:       [][]float64{{0, 0, 0}, {0, 1, 0}, {1, 1, 0}, {1, 1, 1}},
		}},
		{"shape-lathe", `"openProfile":1`, terrainShape{
			Parameters: map[string]float64{"arc": 180, "start": 0, "aspect": 1, "sides": 24, "openProfile": 1},
			Profile:    [][]float64{{.2, -.5}, {.5, 0}, {.2, .5}},
		}},
		{"shape-loft", `"loftPoints":[[[0,0,0],[0,1,0]],[[1,0,0],[1,1,1]]]`, terrainShape{
			Parameters: map[string]float64{"sides": 16, "roundness": 2, "arc": 360, "start": 0, "smooth": 1, "mirror": 0},
			LoftPoints: [][][]float64{{{0, 0, 0}, {0, 1, 0}}, {{1, 0, 0}, {1, 1, 1}}},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			tc.shape.Version = 1
			tc.shape.Style = terrainShapeStyle{Color: "#ffffff", Emissive: "#000000", Opacity: 1}
			encoded, err := json.Marshal(tc.shape)
			if err != nil {
				t.Fatal(err)
			}
			document := `{"platforms":[],"objects":[{"id":"variant","kind":"object","presetId":"` + tc.id +
				`","variantSeed":0,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"shape":` + string(encoded) + `}]}`
			saved, err := validateState(json.RawMessage(document))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(saved), tc.field) {
				t.Fatalf("保存后缺少字段 %s", tc.field)
			}
		})
	}
	sweep, loft := cases[2].shape, cases[4].shape
	sweep.Version, loft.Version = 1, 1
	sweep.Style = terrainShapeStyle{Color: "#ffffff", Emissive: "#000000", Opacity: 1}
	loft.Style = sweep.Style
	sweep.Path = append(sweep.Path, []float64{1, 1, 0})
	if validateTerrainShape("shape-sweep", &sweep) == nil {
		t.Fatal("原地折返的空间折线通过校验")
	}
	loft.LoftPoints[1] = append(loft.LoftPoints[1], []float64{2, 1, 0})
	if validateTerrainShape("shape-loft", &loft) == nil {
		t.Fatal("逐点放样各层点数不等通过校验")
	}
}

// 独立悬挂和转轮使用非竖直轴，发布往返必须保留交互标志及当前角度。
func TestInteractiveShapeHinge(t *testing.T) {
	raw := `{"platforms":[],"objects":[{"id":"sign","kind":"object","presetId":"shape-box","variantSeed":0,"transform":{"position":[0,1,0],"rotation":[0,0,0],"scale":[1,1,1]},"shape":{"version":1,"name":"悬挂招牌","parameters":{"width":0.7,"height":0.4,"depth":0.1,"bevel":0,"smooth":1},"style":{"color":"#446655","emissive":"#000000","roughness":0.7,"metalness":0,"opacity":1},"rig":{"id":"joint","kind":"hinge","interactive":true,"pivot":[0,0.47,0],"axis":[0,0,1],"min":0,"max":28,"value":17,"keys":[]}}}]}`
	saved, err := validateState(json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), `"interactive":true`) || !strings.Contains(string(saved), `"value":17`) {
		t.Fatalf("交互姿态在保存时丢失")
	}
	for _, change := range []string{`"kind":"fixed"`, `"kind":"slider"`, `"kind":"hinge","parent":"other"`} {
		if _, err := validateState(json.RawMessage(strings.Replace(raw, `"kind":"hinge"`, change, 1))); err == nil {
			t.Fatalf("子部件或非铰链不应独立接管交互: %s", change)
		}
	}
}
