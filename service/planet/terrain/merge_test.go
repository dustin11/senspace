package terrain

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"senspace/pkg/setting"
	"senspace/service/planet/snapshot"
)

func TestSnapshotHistoryRetentionAndLoadByRevision(t *testing.T) {
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = t.TempDir()
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	planetID := 10001
	baseTime := time.Now().Add(-2 * time.Hour)
	for rev := int64(1); rev <= 22; rev++ {
		state := fmt.Sprintf(
			`{"platforms":[{"id":"p1","kind":"platform","materialId":"grass","transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[10,1,10]},"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]}}],"objects":[{"id":"obj-%d","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":{"position":[%d,0,0],"rotation":[0,0,0],"scale":[1,1,1]}}],"assemblies":[],"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]}`,
			rev, rev,
		)
		doc := &DocumentResponse{
			SchemaVersion: currentSchemaVersion,
			Revision:      rev,
			UpdatedAt:     baseTime.Add(time.Duration(rev) * time.Minute).UTC().Format(time.RFC3339Nano),
			ContentHash:   fmt.Sprintf("hash-%02d", rev),
			State:         json.RawMessage(state),
		}
		if err := WritePublishedSnapshot(planetID, doc); err != nil {
			t.Fatalf("write r%d snapshot: %v", rev, err)
		}
		// 让文件修改时间与修订递增顺序一致，便于稳定验证保留窗口。
		fullPath := filepath.Join(terrainSnapshotDir(planetID), SnapshotFileName(doc.SchemaVersion, doc.Revision, doc.ContentHash))
		ts := baseTime.Add(time.Duration(rev) * time.Minute)
		if err := os.Chtimes(fullPath, ts, ts); err != nil {
			t.Fatalf("chtimes r%d: %v", rev, err)
		}
	}

	// 超过 20 份的最老版本（r1、r2）应被清理，r3..r22 应完整保留。
	for _, oldRev := range []int64{1, 2} {
		if _, found, err := LoadPublishedSnapshotStateByRevision(planetID, oldRev); err != nil || found {
			t.Fatalf("期望超出保留份数的 r%d 已清理，got found=%v err=%v", oldRev, found, err)
		}
	}
	for rev := int64(3); rev <= 22; rev++ {
		st, found, err := LoadPublishedSnapshotStateByRevision(planetID, rev)
		if err != nil || !found {
			t.Fatalf("期望读取到历史快照 r%d，got found=%v err=%v", rev, found, err)
		}
		if len(st.Objects) != 1 || st.Objects[0].Id != fmt.Sprintf("obj-%d", rev) {
			t.Fatalf("r%d 快照内容不匹配: %+v", rev, st.Objects)
		}
	}

	// 验证含旧版退役字段（如 storybook）且使用 objectBlock 压缩的 V10 快照可无损解码。
	packedRaw, err := packValidatedTerrainObjects(json.RawMessage(`{"platforms":[{"id":"p2","kind":"platform","materialId":"grass","transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[10,1,10]},"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]}}],"objects":[{"id":"legacy-obj","kind":"object","platformId":"p2","presetId":"box","variantSeed":1,"transform":{"position":[1,2,3],"rotation":[0,0,0],"scale":[1,1,1]}}],"assemblies":[],"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	// 注入旧版平台的退役字段 storybook，确保历史快照解码不被严格字段拦截。
	var packedMap map[string]any
	if err := json.Unmarshal(packedRaw, &packedMap); err != nil {
		t.Fatal(err)
	}
	packedMap["platforms"].([]any)[0].(map[string]any)["storybook"] = map[string]any{"center": []float64{0, 0}, "scale": 1}
	legacyBytes, err := json.Marshal(packedMap)
	if err != nil {
		t.Fatal(err)
	}
	legacyDoc := &DocumentResponse{
		SchemaVersion: PreviousSchemaVersion,
		Revision:      16,
		UpdatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		ContentHash:   "legacy16",
		State:         legacyBytes,
	}
	if _, err := snapshot.WriteAPIResponseGzipAtomic(
		terrainSnapshotDir(planetID+1),
		SnapshotFileName(legacyDoc.SchemaVersion, legacyDoc.Revision, legacyDoc.ContentHash),
		legacyDoc,
	); err != nil {
		t.Fatal(err)
	}
	legacyState, found, err := LoadPublishedSnapshotStateByRevision(planetID+1, 16)
	if err != nil || !found {
		t.Fatalf("加载旧版 V10 压缩快照失败: found=%v err=%v", found, err)
	}
	if len(legacyState.Objects) != 1 || legacyState.Objects[0].Id != "legacy-obj" {
		t.Fatalf("旧版 V10 快照解压物件失败: %+v", legacyState.Objects)
	}
	// 确保 r1 不会错误前缀匹配到 r16。
	if _, found1, err1 := LoadPublishedSnapshotStateByRevision(planetID+1, 1); err1 != nil || found1 {
		t.Fatalf("r1 不应误匹配 r16: found=%v err=%v", found1, err1)
	}
}

func TestMergeTerrainStates_PreservesBothClientEditsAndServerUpgrades(t *testing.T) {
	const tf0 = `{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}`
	const tfMoved = `{"position":[9,2,3],"rotation":[0,0,0],"scale":[1,1,1]}`
	const tfPlat = `{"position":[0,0,0],"rotation":[0,0,0],"scale":[80,1,80]}`

	// 基准 r16：平台尚未升级 theme/continentCode，组合体尚无 building/signAnchor，物件无 roadHub。
	baseJSON := `{
		"platforms":[{
			"id":"p1","kind":"platform","materialId":"grass","transform":` + tfPlat + `,
			"heightField":{"version":2,"enabled":true,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[{"x":0,"z":0,"encoding":"constant","code":32868}]}
		}],
		"objects":[
			{"id":"o-keep","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"o-move","kind":"object","platformId":"p1","presetId":"box","variantSeed":2,"transform":` + tf0 + `},
			{"id":"o-del-by-client","kind":"object","platformId":"p1","presetId":"box","variantSeed":3,"transform":` + tf0 + `},
			{"id":"o-del-by-server","kind":"object","platformId":"p1","presetId":"box","variantSeed":4,"transform":` + tf0 + `}
		],
		"assemblies":[{
			"id":"asm-1","kind":"assembly","name":"旧风车屋","transform":` + tf0 + `,
			"memberIds":["o-keep","o-move","o-del-by-client"]
		}],
		"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]
	}`

	// 服务端 r19：升级平台为童话大陆（theme/groundPigment/waterwaysDataKey/continentCode）、加 addressCounters、
	// 给 o-move 补 roadHub、新增玻璃物件 o-glass-server 并并入 asm-1、重命名 asm-1 并补 building/signAnchor、
	// 删除 o-del-by-server、在高度块 (1,0) 做了服务端修改。
	currentJSON := `{
		"addressCounters":{"nextContinentSeq":2,"nextBuildingSeq":43},
		"platforms":[{
			"id":"p1","kind":"platform","continentCode":"C01","continentName":"童话大陆","materialId":"grass","transform":` + tfPlat + `,
			"theme":{"id":"fairytale","placement":{"center":[0,0],"scale":1},"groundPigment":{"pigmentTexture":"ground-storybook-pasture"},"waterwaysDataKey":"waterways"},
			"heightField":{"version":2,"enabled":true,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[{"x":0,"z":0,"encoding":"constant","code":32868},{"x":1,"z":0,"encoding":"constant","code":32800}]}
		}],
		"objects":[
			{"id":"o-keep","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"o-move","kind":"object","platformId":"p1","presetId":"box","variantSeed":2,"transform":` + tf0 + `,"roadHub":{"id":"deck","shape":{"kind":"circle","radius":1.2}}},
			{"id":"o-del-by-client","kind":"object","platformId":"p1","presetId":"box","variantSeed":3,"transform":` + tf0 + `},
			{"id":"o-glass-server","kind":"object","platformId":"p1","presetId":"box","variantSeed":5,"transform":` + tf0 + `}
		],
		"assemblies":[{
			"id":"asm-1","kind":"assembly","name":"树上风车屋","transform":` + tf0 + `,
			"memberIds":["o-keep","o-move","o-del-by-client","o-glass-server"],
			"building":{"code":"B004","platformId":"p1","signAnchor":{"localPosition":[0,3,1]}}
		}],
		"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]
	}`

	// 客户端基于 r16 的脏草稿：移动了 o-move、删除了 o-del-by-client、新增了 o-added-by-client 并加入 asm-1、
	// 在高度块 (-1,0) 做了雕刻，且完全没有 V11 的 theme/building/roadHub/addressCounters 字段。
	submittedJSON := `{
		"platforms":[{
			"id":"p1","kind":"platform","materialId":"grass","transform":` + tfPlat + `,
			"heightField":{"version":2,"enabled":true,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[{"x":0,"z":0,"encoding":"constant","code":32868},{"x":-1,"z":0,"encoding":"constant","code":32900}]}
		}],
		"objects":[
			{"id":"o-keep","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"o-move","kind":"object","platformId":"p1","presetId":"box","variantSeed":2,"transform":` + tfMoved + `},
			{"id":"o-del-by-server","kind":"object","platformId":"p1","presetId":"box","variantSeed":4,"transform":` + tf0 + `},
			{"id":"o-added-by-client","kind":"object","platformId":"p1","presetId":"box","variantSeed":6,"transform":` + tfMoved + `}
		],
		"assemblies":[{
			"id":"asm-1","kind":"assembly","name":"旧风车屋","transform":` + tf0 + `,
			"memberIds":["o-keep","o-move","o-added-by-client"]
		}],
		"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]
	}`

	base, err := decodeStoredTerrainState(json.RawMessage(baseJSON))
	if err != nil {
		t.Fatal(err)
	}
	current, err := decodeStoredTerrainState(json.RawMessage(currentJSON))
	if err != nil {
		t.Fatal(err)
	}
	submitted, packed, err := decodeSubmittedTerrainState(json.RawMessage(submittedJSON))
	if err != nil {
		t.Fatal(err)
	}

	merged := mergeTerrainStates(base, current, &submitted)
	restoreV11Fields(merged, current)
	normalized, err := validateDecodedTerrainState(merged, packed)
	if err != nil {
		t.Fatalf("合并后的地形状态校验失败: %v", err)
	}

	var result terrainState
	if err := json.Unmarshal(normalized, &result); err != nil {
		t.Fatal(err)
	}

	// 1. 校验地址发号器保留服务端新值。
	if result.AddressCounters == nil || result.AddressCounters.NextBuildingSeq != 43 {
		t.Fatalf("addressCounters 未保留: %+v", result.AddressCounters)
	}
	// 2. 校验平台同时保留服务端升级的 theme/continentCode/高度块(1,0) 与客户端雕刻的高度块(-1,0)。
	p := result.Platforms[0]
	if p.ContinentCode != "C01" || p.ContinentName != "童话大陆" || p.Theme == nil || p.Theme.Id != "fairytale" ||
		p.Theme.GroundPigment == nil || p.Theme.WaterwaysDataKey != "waterways" {
		t.Fatalf("平台服务端升级属性丢失: %+v", p)
	}
	if len(p.HeightField.Chunks) != 3 {
		t.Fatalf("期望合并后有 3 个高度块（0:0、1:0、-1:0），got %+v", p.HeightField.Chunks)
	}
	// 3. 校验物件集合：o-keep、o-move（新位置+服务端roadHub）、o-glass-server、o-added-by-client；
	//    o-del-by-client（客户端删除）与 o-del-by-server（服务端删除且客户端未动）均不复活。
	objByID := make(map[string]terrainObject, len(result.Objects))
	for _, o := range result.Objects {
		objByID[o.Id] = o
	}
	if len(objByID) != 4 {
		t.Fatalf("期望合并后 4 个物件，got %d (%+v)", len(objByID), objByID)
	}
	if _, exists := objByID["o-del-by-client"]; exists {
		t.Fatal("客户端删除的物件被复活")
	}
	if _, exists := objByID["o-del-by-server"]; exists {
		t.Fatal("服务端删除且客户端未改动的物件被复活")
	}
	if _, exists := objByID["o-glass-server"]; !exists {
		t.Fatal("服务端新增物件丢失")
	}
	if _, exists := objByID["o-added-by-client"]; !exists {
		t.Fatal("客户端新增物件丢失")
	}
	moved := objByID["o-move"]
	if moved.Transform.Position[0] != 9 || moved.RoadHub == nil || moved.RoadHub.Id != "deck" {
		t.Fatalf("同一物件的客户端姿态修改与服务端 roadHub 未同时保留: %+v", moved)
	}
	// 4. 校验组合体：名称、building/signAnchor 保留服务端升级；memberIds 含双方新增且去掉客户端删除。
	if len(result.Assemblies) != 1 {
		t.Fatalf("期望 1 个组合体，got %d", len(result.Assemblies))
	}
	asm := result.Assemblies[0]
	if asm.Name != "树上风车屋" || asm.Building == nil || asm.Building.Code != "B004" || asm.Building.SignAnchor == nil {
		t.Fatalf("组合体服务端元数据丢失: %+v", asm)
	}
	expectedMembers := map[string]bool{
		"o-keep":            true,
		"o-move":            true,
		"o-glass-server":    true,
		"o-added-by-client": true,
	}
	if len(asm.MemberIds) != len(expectedMembers) {
		t.Fatalf("组合体成员合并异常: %+v", asm.MemberIds)
	}
	for _, id := range asm.MemberIds {
		if !expectedMembers[id] {
			t.Fatalf("组合体包含意外成员 %s: %+v", id, asm.MemberIds)
		}
	}
}

func TestMergeTerrainStates_PartialClientThemeAndCollidingBuildingCodes(t *testing.T) {
	const tf0 = `{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}`
	const tfPlat = `{"position":[0,0,0],"rotation":[0,0,0],"scale":[80,1,80]}`

	base := &terrainState{
		Platforms: []terrainPlatform{{
			Id: "p1", Kind: "platform", MaterialId: "grass",
			Transform: terrainTransform{Position: []float64{0, 0, 0}, Rotation: []float64{0, 0, 0}, Scale: []float64{80, 1, 80}},
			HeightField: terrainHeightField{
				Version: 2, Enabled: false, BaseHeight: 0.006, CellSize: 0.5, SamplesPerChunk: 64, HeightUnit: 0.005, ZeroCode: 32768,
				Chunks: []terrainHeightChunk{},
			},
		}},
		Objects: []terrainObject{
			{Id: "a1", Kind: "object", PlatformId: "p1", PresetId: "box", VariantSeed: 1, Transform: terrainTransform{Position: []float64{0, 0, 0}, Rotation: []float64{0, 0, 0}, Scale: []float64{1, 1, 1}}},
			{Id: "a2", Kind: "object", PlatformId: "p1", PresetId: "box", VariantSeed: 1, Transform: terrainTransform{Position: []float64{1, 0, 0}, Rotation: []float64{0, 0, 0}, Scale: []float64{1, 1, 1}}},
			{Id: "b1", Kind: "object", PlatformId: "p1", PresetId: "box", VariantSeed: 1, Transform: terrainTransform{Position: []float64{2, 0, 0}, Rotation: []float64{0, 0, 0}, Scale: []float64{1, 1, 1}}},
			{Id: "b2", Kind: "object", PlatformId: "p1", PresetId: "box", VariantSeed: 1, Transform: terrainTransform{Position: []float64{3, 0, 0}, Rotation: []float64{0, 0, 0}, Scale: []float64{1, 1, 1}}},
		},
	}

	currentJSON := `{
		"addressCounters":{"nextContinentSeq":2,"nextBuildingSeq":2},
		"platforms":[{
			"id":"p1","kind":"platform","materialId":"grass","transform":` + tfPlat + `,
			"theme":{"id":"fairytale","placement":{"center":[0,0],"scale":1},"groundPigment":{"pigmentTexture":"ground-storybook-pasture"},"waterwaysDataKey":"waterways"},
			"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]}
		}],
		"objects":[
			{"id":"a1","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"a2","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"b1","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"b2","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `}
		],
		"assemblies":[{
			"id":"asm-server","kind":"assembly","name":"服务端建筑","transform":` + tf0 + `,
			"memberIds":["a1","a2"],
			"building":{"code":"B001","platformId":"p1"}
		}],
		"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]
	}`

	// 客户端也有 fairytale 主题但缺少 v11 子字段，且离线新建了同样编号 B001 的另一栋建筑。
	submittedJSON := `{
		"addressCounters":{"nextContinentSeq":1,"nextBuildingSeq":2},
		"platforms":[{
			"id":"p1","kind":"platform","materialId":"grass","transform":` + tfPlat + `,
			"theme":{"id":"fairytale","placement":{"center":[0,0],"scale":1}},
			"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]}
		}],
		"objects":[
			{"id":"a1","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"a2","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"b1","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"b2","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `}
		],
		"assemblies":[{
			"id":"asm-client","kind":"assembly","name":"客户端建筑","transform":` + tf0 + `,
			"memberIds":["b1","b2"],
			"building":{"code":"B001","platformId":"p1"}
		}],
		"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]
	}`

	current, err := decodeStoredTerrainState(json.RawMessage(currentJSON))
	if err != nil {
		t.Fatal(err)
	}
	submitted, packed, err := decodeSubmittedTerrainState(json.RawMessage(submittedJSON))
	if err != nil {
		t.Fatal(err)
	}

	merged := mergeTerrainStates(base, current, &submitted)
	normalized, err := validateDecodedTerrainState(merged, packed)
	if err != nil {
		t.Fatalf("部分主题与建筑撞号合并应自动合法化，got err=%v", err)
	}
	var result terrainState
	if err := json.Unmarshal(normalized, &result); err != nil {
		t.Fatal(err)
	}
	theme := result.Platforms[0].Theme
	if theme == nil || theme.GroundPigment == nil || theme.WaterwaysDataKey != "waterways" {
		t.Fatalf("客户端不完整主题不应抹除服务端新主题子字段: %+v", theme)
	}
	if len(result.Assemblies) != 2 {
		t.Fatalf("期望保留两栋建筑，got %d", len(result.Assemblies))
	}
	if result.Assemblies[0].Building.Code == result.Assemblies[1].Building.Code {
		t.Fatalf("撞号建筑编号应已自动顺延: %s vs %s", result.Assemblies[0].Building.Code, result.Assemblies[1].Building.Code)
	}
}

func TestMergeTerrainStates_CleansDanglingRefsAndCrossAssemblyMoves(t *testing.T) {
	const tf0 = `{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}`
	const tfPlat = `{"position":[0,0,0],"rotation":[0,0,0],"scale":[40,1,40]}`

	baseJSON := `{
		"platforms":[
			{"id":"p1","kind":"platform","materialId":"grass","transform":` + tfPlat + `,"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]}},
			{"id":"p2","kind":"platform","materialId":"grass","transform":` + tfPlat + `,"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]}}
		],
		"objects":[
			{"id":"o1","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"o2","kind":"object","platformId":"p1","presetId":"box","variantSeed":2,"transform":` + tf0 + `},
			{"id":"o3","kind":"object","platformId":"p1","presetId":"box","variantSeed":3,"transform":` + tf0 + `},
			{"id":"o4","kind":"object","platformId":"p1","presetId":"box","variantSeed":4,"transform":` + tf0 + `}
		],
		"assemblies":[
			{"id":"asm-1","kind":"assembly","name":"旧组1","transform":` + tf0 + `,"memberIds":["o1","o2","o3"]}
		],
		"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]
	}`

	// 服务端在 p2 上新增了物件，同时把 asm-1 改名为“新组1”。
	currentJSON := `{
		"platforms":[
			{"id":"p1","kind":"platform","materialId":"grass","transform":` + tfPlat + `,"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]}},
			{"id":"p2","kind":"platform","materialId":"grass","transform":` + tfPlat + `,"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]}}
		],
		"objects":[
			{"id":"o1","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"o2","kind":"object","platformId":"p1","presetId":"box","variantSeed":2,"transform":` + tf0 + `},
			{"id":"o3","kind":"object","platformId":"p1","presetId":"box","variantSeed":3,"transform":` + tf0 + `},
			{"id":"o4","kind":"object","platformId":"p1","presetId":"box","variantSeed":4,"transform":` + tf0 + `},
			{"id":"o-server-p2","kind":"object","platformId":"p2","presetId":"box","variantSeed":5,"transform":` + tf0 + `}
		],
		"assemblies":[
			{"id":"asm-1","kind":"assembly","name":"新组1","transform":` + tf0 + `,"memberIds":["o1","o2","o3"]}
		],
		"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]
	}`

	// 客户端删除了 p2，并把 o3 从 asm-1 移入新建的 asm-2（与 o4 组成）。
	submittedJSON := `{
		"platforms":[
			{"id":"p1","kind":"platform","materialId":"grass","transform":` + tfPlat + `,"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]}}
		],
		"objects":[
			{"id":"o1","kind":"object","platformId":"p1","presetId":"box","variantSeed":1,"transform":` + tf0 + `},
			{"id":"o2","kind":"object","platformId":"p1","presetId":"box","variantSeed":2,"transform":` + tf0 + `},
			{"id":"o3","kind":"object","platformId":"p1","presetId":"box","variantSeed":3,"transform":` + tf0 + `},
			{"id":"o4","kind":"object","platformId":"p1","presetId":"box","variantSeed":4,"transform":` + tf0 + `}
		],
		"assemblies":[
			{"id":"asm-1","kind":"assembly","name":"旧组1","transform":` + tf0 + `,"memberIds":["o1","o2"]},
			{"id":"asm-2","kind":"assembly","name":"新组2","transform":` + tf0 + `,"memberIds":["o3","o4"]}
		],
		"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]
	}`

	base, err := decodeStoredTerrainState(json.RawMessage(baseJSON))
	if err != nil {
		t.Fatal(err)
	}
	current, err := decodeStoredTerrainState(json.RawMessage(currentJSON))
	if err != nil {
		t.Fatal(err)
	}
	submitted, packed, err := decodeSubmittedTerrainState(json.RawMessage(submittedJSON))
	if err != nil {
		t.Fatal(err)
	}

	merged := mergeTerrainStates(base, current, &submitted)
	normalized, err := validateDecodedTerrainState(merged, packed)
	if err != nil {
		t.Fatalf("悬空引用与跨组合体成员迁移合并校验失败: %v", err)
	}
	var result terrainState
	if err := json.Unmarshal(normalized, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Platforms) != 1 || result.Platforms[0].Id != "p1" {
		t.Fatalf("期望仅保留 p1，got %+v", result.Platforms)
	}
	if len(result.Objects) != 4 {
		t.Fatalf("期望悬空于已删平台 p2 的物件被清理，仅剩 4 个物件，got %d", len(result.Objects))
	}
	if len(result.Assemblies) != 2 || result.Assemblies[0].Name != "新组1" || len(result.Assemblies[0].MemberIds) != 2 || len(result.Assemblies[1].MemberIds) != 2 {
		t.Fatalf("组合体跨组迁移结果不符: %+v", result.Assemblies)
	}
}

func TestMergeTerrainStates_PreservesServerThemeRenameOverBareLegacyTheme(t *testing.T) {
	base := &terrainState{
		Platforms: []terrainPlatform{{
			Id: "p1", Kind: "platform", MaterialId: "grass",
			Transform: terrainTransform{Position: []float64{0, 0, 0}, Rotation: []float64{0, 0, 0}, Scale: []float64{80, 1, 80}},
			HeightField: terrainHeightField{
				Version: 2, Enabled: false, BaseHeight: 0.006, CellSize: 0.5, SamplesPerChunk: 64, HeightUnit: 0.005, ZeroCode: 32768,
				Chunks: []terrainHeightChunk{},
			},
		}},
	}
	current := &terrainState{
		Platforms: []terrainPlatform{{
			Id: "p1", Kind: "platform", ContinentCode: "C01", ContinentName: "童话大陆", MaterialId: "grass",
			Transform: terrainTransform{Position: []float64{0, 0, 0}, Rotation: []float64{0, 0, 0}, Scale: []float64{80, 1, 80}},
			Theme: &terrainPlatformTheme{
				Id:               "fairytale",
				Placement:        &terrainValleyPlacement{Center: []float64{0, 0}, Scale: 1},
				GroundPigment:    &terrainPlatformGroundPigment{PigmentTexture: "ground-storybook-pasture"},
				WaterwaysDataKey: "waterways",
			},
			HeightField: terrainHeightField{
				Version: 2, Enabled: false, BaseHeight: 0.006, CellSize: 0.5, SamplesPerChunk: 64, HeightUnit: 0.005, ZeroCode: 32768,
				Chunks: []terrainHeightChunk{},
			},
		}},
	}
	// 客户端旧草稿仅带无子配置的旧标识与相同落点。
	submitted := &terrainState{
		Platforms: []terrainPlatform{{
			Id: "p1", Kind: "platform", MaterialId: "grass",
			Transform: terrainTransform{Position: []float64{0, 0, 0}, Rotation: []float64{0, 0, 0}, Scale: []float64{80, 1, 80}},
			Theme: &terrainPlatformTheme{
				Id:        "legacy-valley",
				Placement: &terrainValleyPlacement{Center: []float64{0, 0}, Scale: 1},
			},
			HeightField: terrainHeightField{
				Version: 2, Enabled: false, BaseHeight: 0.006, CellSize: 0.5, SamplesPerChunk: 64, HeightUnit: 0.005, ZeroCode: 32768,
				Chunks: []terrainHeightChunk{},
			},
		}},
	}

	merged := mergeTerrainStates(base, current, submitted)
	theme := merged.Platforms[0].Theme
	if theme == nil || theme.Id != "fairytale" || theme.GroundPigment == nil || theme.WaterwaysDataKey != "waterways" {
		t.Fatalf("客户端旧草稿精简标识不应覆盖服务端升级后的完整声明式主题: %+v", theme)
	}
}

