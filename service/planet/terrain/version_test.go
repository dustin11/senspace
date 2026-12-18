package terrain

import (
	"bytes"
	"encoding/json"
	"testing"

	terrain_domain "senspace/domain/planet/terrain"
)

// 同一份地图经旧版读取、移动、删减、压缩重存，既不能抹掉新字段，也不能恢复已删除的物件。
func TestPreviousSchemaRoundTrip(t *testing.T) {
	const transform = `{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}`
	const hub = `{"id":"landing","shape":{"kind":"circle","radius":1}}`
	const wall = `"presetId":"shape-box","transform":` + transform + `,"roadHub":` + hub + `,"shape":{"version":1,"interiorFace":"-x","parameters":{"width":1,"height":2,"depth":0.1,"bevel":0,"smooth":1},"style":{"color":"#ffffff","roughness":0.5,"metalness":0,"opacity":1,"emissive":"#000000"}}`
	const source = `{
		"addressCounters":{"nextContinentSeq":2,"nextBuildingSeq":3},
		"platforms":[{"id":"p","kind":"platform","theme":{"id":"fairytale","groundPigment":{"pigmentTexture":"pigment"},"waterwaysDataKey":"river"},"materialId":"grass","transform":` + transform + `,"heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]}}],
		"objects":[{"id":"wall","kind":"object",` + wall + `},{"id":"floor","kind":"object","presetId":"box","transform":` + transform + `},{"id":"deleted","kind":"object",` + wall + `}],
		"assemblies":[{"id":"a","name":"花舍","kind":"assembly","memberIds":["wall","floor"],"transform":` + transform + `,"roadHubs":[` + hub + `],"building":{"code":"B002","platformId":"p","signAnchor":{"localPosition":[1,2,3]}}}],
		"prefabs":[{"id":"house","kind":"prefab","name":"小屋","parts":[{` + wall + `}]}]
	}`
	state, err := validateState(json.RawMessage(source))
	if err != nil {
		t.Fatal(err)
	}
	block, err := packValidatedTerrainObjects(state)
	if err != nil {
		t.Fatal(err)
	}
	canonical := mapDocument(terrain_domain.Document{
		SchemaVersion: 10, Revision: 17, StateJson: string(block), ContentHash: "original",
	})
	if canonical.Revision != 17 || canonical.SchemaVersion != 11 || canonical.ContentHash != "original" || !bytes.Equal(canonical.State, block) {
		t.Fatal("格式升级改写了原始压缩数据、版本摘要或修订号")
	}
	canonical, err = terrainResponseWithObjects(canonical)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := DocumentForSchema(canonical, 10)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.SchemaVersion != 10 || legacy.Revision != canonical.Revision || legacy.ContentHash != canonical.ContentHash {
		t.Fatal("兼容读取版本错误")
	}
	var base, edited terrainState
	if err := json.Unmarshal(canonical.State, &base); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(legacy.State, &edited); err != nil {
		t.Fatal(err)
	}
	fields := []string{"interiorFace", "roadHub", "groundPigment", "waterwaysDataKey", "signAnchor"}
	for _, field := range fields {
		if bytes.Contains(legacy.State, []byte(field)) || !bytes.Contains(canonical.State, []byte(field)) {
			t.Fatalf("字段 %s 未隔离", field)
		}
	}
	edited.Objects = []terrainObject{edited.Objects[1], edited.Objects[0]}
	edited.Objects[1].Transform.Position[0] = 7
	submitted, err := json.Marshal(edited)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := packValidatedTerrainObjects(submitted)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []json.RawMessage{submitted, packed} {
		result, err := validateStateWithBase(input, &base)
		if err != nil {
			t.Fatal(err)
		}
		result, _, err = expandTerrainObjectBlock(result)
		if err != nil {
			t.Fatal(err)
		}
		var saved terrainState
		if err := json.Unmarshal(result, &saved); err != nil {
			t.Fatal(err)
		}
		if len(saved.Objects) != 2 || saved.Objects[0].RoadHub != nil || saved.Objects[1].Id != "wall" ||
			saved.Objects[1].Transform.Position[0] != 7 || saved.Objects[1].RoadHub == nil ||
			saved.Objects[1].Shape.InteriorFace == nil || *saved.Objects[1].Shape.InteriorFace != "-x" {
			t.Fatal("物件按 ID 合并失败")
		}
		if saved.AddressCounters == nil || saved.Platforms[0].Theme.GroundPigment == nil ||
			saved.Platforms[0].Theme.WaterwaysDataKey != "river" || len(saved.Assemblies[0].RoadHubs) != 1 ||
			saved.Assemblies[0].Building.SignAnchor == nil || saved.Prefabs[0].Parts[0].RoadHub == nil ||
			saved.Prefabs[0].Parts[0].Shape.InteriorFace == nil {
			t.Fatal("兼容保存丢失平台、建筑或预制体字段")
		}
	}
	// 新版有意删除的属性不应被补回。旧协议也必须通过原有严格字段检查。
	plain, err := validateState(submitted)
	if err != nil || bytes.Contains(plain, []byte("interiorFace")) {
		t.Fatal("新版无法移除内墙方向", err)
	}
	if _, err := validateStateWithBase(bytes.Replace(submitted, []byte(`"objects"`), []byte(`"unknown":1,"objects"`), 1), &base); err == nil {
		t.Fatal("旧协议绕过了未知字段校验")
	}
	invalid := "bad"
	base.Objects[0].Shape.InteriorFace = &invalid
	if _, err := validateStateWithBase(submitted, &base); err == nil {
		t.Fatal("补回的属性未参与校验")
	}
}
