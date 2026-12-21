package terrain

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func makeBudgetTestObject(id, platformID, roomID string, viaShape bool) terrainObject {
	obj := terrainObject{
		Id:          id,
		Kind:        "object",
		PlatformId:  platformID,
		PresetId:    "rock",
		VariantSeed: 0,
		Transform: terrainTransform{
			Position: []float64{0, 0, 0},
			Rotation: []float64{0, 0, 0},
			Scale:    []float64{1, 1, 1},
		},
	}
	if viaShape {
		obj.PresetId = "shape-box"
		obj.Shape = &terrainShape{
			Name:       "测试家具",
			Parameters: map[string]float64{"width": 1, "height": 1, "depth": 1, "bevel": 0},
			Style: terrainShapeStyle{
				Color:     "#c0b090",
				Roughness: 0.7,
				Metalness: 0.1,
				Opacity:   1,
			},
			RoomID: roomID,
		}
	} else if roomID != "" {
		obj.RoomId = roomID
	}
	return obj
}

func makeBudgetTestPlatform(id string) terrainPlatform {
	return terrainPlatform{
		Id:         id,
		Kind:       "platform",
		MaterialId: "grass",
		Transform: terrainTransform{
			Position: []float64{0, 0, 0},
			Rotation: []float64{0, 0, 0},
			Scale:    []float64{64, 1, 64},
		},
		HeightField: terrainHeightField{
			Version:         2,
			Enabled:         false,
			CellSize:        0.5,
			SamplesPerChunk: 64,
			BaseHeight:      0,
			HeightUnit:      0.005,
			ZeroCode:        32768,
			Chunks:          []terrainHeightChunk{},
		},
	}
}

func TestValidateTerrainObjectBudgetsIsolation(t *testing.T) {
	// 1. 两块大陆各自容纳 5000 件室外外壳（共 10000 件）应通过校验。
	objects := make([]terrainObject, 0, maxObjectsPerPlatform*2+maxObjectsPerRoom)
	for i := 0; i < maxObjectsPerPlatform; i++ {
		objects = append(objects, makeBudgetTestObject(fmt.Sprintf("p1-%d", i), "p1", "", false))
		objects = append(objects, makeBudgetTestObject(fmt.Sprintf("p2-%d", i), "p2", "", false))
	}
	if err := validateTerrainObjectBudgets(objects, nil); err != nil {
		t.Fatalf("双大陆各自 5000 室外件应通过，实际错误: %v", err)
	}

	// 2. 在已满 5000 室外件的 p1 上追加 512 件室内物件（含顶层 roomId 与 shape.roomId）应通过校验。
	roomMemberIDs := make([]string, 0, maxObjectsPerRoom)
	for i := 0; i < maxObjectsPerRoom; i++ {
		id := fmt.Sprintf("r1-%d", i)
		roomMemberIDs = append(roomMemberIDs, id)
		objects = append(objects, makeBudgetTestObject(id, "p1", "main-hall", i%2 == 0))
	}
	assemblies := []terrainAssembly{
		{
			Id:        "asm-1",
			Kind:      "assembly",
			Name:      "测试建筑",
			Transform: terrainTransform{Position: []float64{0, 0, 0}, Rotation: []float64{0, 0, 0}, Scale: []float64{1, 1, 1}},
			MemberIds: roomMemberIDs,
		},
	}
	if err := validateTerrainObjectBudgets(objects, assemblies); err != nil {
		t.Fatalf("室外满额时按房分账 512 室内件应通过，实际错误: %v", err)
	}

	// 3. 同一房间超出 512 件应被拒绝。
	overRoom := append(append([]terrainObject(nil), objects...), makeBudgetTestObject("r1-over", "p1", "main-hall", false))
	overAssemblies := []terrainAssembly{
		{
			Id:        "asm-1",
			Kind:      "assembly",
			Name:      "测试建筑",
			Transform: assemblies[0].Transform,
			MemberIds: append(append([]string(nil), roomMemberIDs...), "r1-over"),
		},
	}
	if err := validateTerrainObjectBudgets(overRoom, overAssemblies); err == nil || !strings.Contains(err.Error(), "单个房间内物件数量超过上限") {
		t.Fatalf("单房间超 512 应返回房间超限错误，实际: %v", err)
	}

	// 4. 单块大陆室外外壳超出 5000 件应被拒绝。
	overPlatform := append(append([]terrainObject(nil), objects...), makeBudgetTestObject("p1-over", "p1", "", false))
	if err := validateTerrainObjectBudgets(overPlatform, assemblies); err == nil || !strings.Contains(err.Error(), "单个大陆室外物件数量超过上限") {
		t.Fatalf("单大陆室外超 5000 应返回大陆超限错误，实际: %v", err)
	}

	// 5. 全星球总数超出 20000 安全总阀应被拒绝。
	overTotal := make([]terrainObject, maxTotalObjects+1)
	for i := range overTotal {
		overTotal[i] = makeBudgetTestObject(fmt.Sprintf("t-%d", i), fmt.Sprintf("p%d", i/maxObjectsPerPlatform), "", false)
	}
	if err := validateTerrainObjectBudgets(overTotal, nil); err == nil || !strings.Contains(err.Error(), "地形物件总数超过安全上限") {
		t.Fatalf("全星球超 20000 应返回安全总阀错误，实际: %v", err)
	}
}

func TestWholeBuildingAssemblyAndPrefabBudget(t *testing.T) {
	state := terrainState{Platforms: []terrainPlatform{makeBudgetTestPlatform("platform")}}
	group := terrainAssembly{Id: "clock", Kind: "assembly", Name: "钟楼及台基"}
	prefab := terrainPrefab{Id: "clock-copy", Kind: "prefab", Name: group.Name}
	for i := 0; i <= maxAssemblyMembers; i++ {
		obj := makeBudgetTestObject(fmt.Sprintf("part-%d", i), "platform", "", false)
		state.Objects = append(state.Objects, obj)
		group.MemberIds = append(group.MemberIds, obj.Id)
		prefab.Parts = append(prefab.Parts, terrainPrefabPart{PresetId: obj.PresetId, Transform: obj.Transform})
	}
	group.Transform = state.Objects[0].Transform
	check := func(members, parts int, reason string) {
		t.Helper()
		state.Assemblies = []terrainAssembly{group}
		state.Assemblies[0].MemberIds = group.MemberIds[:members]
		state.Prefabs = []terrainPrefab{prefab}
		state.Prefabs[0].Parts = prefab.Parts[:parts]
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		_, err = validateState(raw)
		if reason == "" && err != nil {
			t.Fatalf("完整建筑及其预制体应可保存，实际错误 %v", err)
		}
		if reason != "" && (err == nil || !strings.Contains(err.Error(), reason)) {
			t.Fatalf("应拒绝超限的%s，实际错误 %v", reason, err)
		}
	}
	check(maxAssemblyMembers, maxPrefabParts, "")
	check(maxAssemblyMembers+1, maxPrefabParts, "组合体成员数量")
	check(maxAssemblyMembers, maxPrefabParts+1, "预制体部件数量")
}

func TestValidateStateSupportsTopLevelObjectRoomIDAndRejectsInvalid(t *testing.T) {
	validState := terrainState{
		Platforms: []terrainPlatform{makeBudgetTestPlatform("p1")},
		Objects: []terrainObject{
			makeBudgetTestObject("obj-shell", "p1", "", false),
			makeBudgetTestObject("obj-glb-room", "p1", "main-hall", false),
		},
		Assemblies:               []terrainAssembly{},
		Prefabs:                  []terrainPrefab{},
		VegetationPatches:        []terrainVegetationPatch{},
		VegetationCoverageLayers: []terrainVegetationCoverageLayer{},
	}
	raw, err := json.Marshal(validState)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if _, err := validateState(raw); err != nil {
		t.Fatalf("合法顶层 roomId 的 GLB 室内件应通过 validateState: %v", err)
	}

	badState := validState
	badState.Objects = []terrainObject{
		makeBudgetTestObject("obj-bad-room", "p1", "outside", false),
	}
	badRaw, _ := json.Marshal(badState)
	if _, err := validateState(badRaw); err == nil {
		t.Fatal("roomId 为保留字 outside 时应被 validateState 拒绝")
	}

	catalog, err := GetAITerrainCatalog("", 0)
	if err != nil {
		t.Fatalf("GetAITerrainCatalog 失败: %v", err)
	}
	if catalog.Limits.MaxObjectsPerPlatform != maxObjectsPerPlatform ||
		catalog.Limits.MaxObjectsPerRoom != maxObjectsPerRoom ||
		catalog.Limits.MaxTotalObjects != maxTotalObjects {
		t.Fatalf("AI 目录返回的分层预算上限异常: %+v", catalog.Limits)
	}
}
