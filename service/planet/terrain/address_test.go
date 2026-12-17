package terrain

import (
	"encoding/json"
	"strings"
	"testing"

	address_domain "senspace/domain/planet/address"
)

func TestValidateAndExtractTerrainSpatialAddresses(t *testing.T) {
	source := `{
		"addressCounters": {"nextContinentSeq": 2, "nextBuildingSeq": 2},
		"platforms": [{
			"id": "plat-1",
			"kind": "platform",
			"continentCode": "C01",
			"continentName": "童话大陆",
			"materialId": "grass",
			"transform": {"position": [10, 0, -20], "rotation": [0, 0, 0], "scale": [64, 1, 64]},
			"heightField": {"version": 2, "enabled": false, "baseHeight": 0.006, "cellSize": 0.5, "samplesPerChunk": 64, "heightUnit": 0.005, "zeroCode": 32768, "chunks": []}
		}],
		"objects": [
			{"id": "obj-1", "kind": "object", "platformId": "plat-1", "presetId": "box", "variantSeed": 1, "transform": {"position": [12, 1, -18], "rotation": [0, 0, 0], "scale": [4, 0.2, 4]}},
			{"id": "obj-2", "kind": "object", "platformId": "plat-1", "presetId": "box", "variantSeed": 2, "transform": {"position": [12, 4, -18], "rotation": [0, 0, 0], "scale": [4, 0.2, 4]}}
		],
		"assemblies": [{
			"id": "asm-house-1",
			"kind": "assembly",
			"name": "自建木屋",
			"transform": {"position": [12, 1, -18], "rotation": [0, 0, 0], "scale": [1, 1, 1]},
			"memberIds": ["obj-1", "obj-2"],
			"building": {
				"code": "B001",
				"platformId": "plat-1",
				"streetCorridorId": "road-corr-1",
				"entryPoint": [0, 0.5, 2],
				"rooms": [{
					"uid": "room-uid-101",
					"code": "101",
					"name": "客厅",
					"floor": 1,
					"min": [-2, 0, -2],
					"max": [2, 3, 2]
				}]
			}
		}],
		"prefabs": [],
		"vegetationPatches": [],
		"vegetationCoverageLayers": []
	}`

	normalized, err := validateState(json.RawMessage(source))
	if err != nil {
		t.Fatalf("validate terrain spatial addresses: %v", err)
	}
	entries, err := extractTerrainSpatialAddresses(normalized)
	if err != nil {
		t.Fatalf("extract terrain spatial addresses: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries (continent+building+room), got %d", len(entries))
	}
	if entries[0].EntityKind != address_domain.EntityKindContinent || entries[0].Code != "C01" || entries[0].Name != "童话大陆" {
		t.Fatalf("unexpected continent entry: %+v", entries[0])
	}
	if entries[1].EntityKind != address_domain.EntityKindBuilding || entries[1].Code != "B001" || entries[1].RoadUid != "road-corr-1" {
		t.Fatalf("unexpected building entry: %+v", entries[1])
	}
	if entries[2].EntityKind != address_domain.EntityKindRoom || entries[2].EntityUid != "room-uid-101" || entries[2].ParentUid != "asm-house-1" || entries[2].Code != "101" || entries[2].Floor != 1 {
		t.Fatalf("unexpected room entry: %+v", entries[2])
	}

	// 非法情况：重复建筑编号、房间号 outside、无效包围盒。
	invalidRoomCode := strings.Replace(source, `"code": "101"`, `"code": "outside"`, 1)
	if _, err := validateState(json.RawMessage(invalidRoomCode)); err == nil {
		t.Fatal("expected room code 'outside' to be rejected")
	}
	invalidBox := strings.Replace(source, `"max": [2, 3, 2]`, `"max": [-3, 3, 2]`, 1)
	if _, err := validateState(json.RawMessage(invalidBox)); err == nil {
		t.Fatal("expected inverted room box to be rejected")
	}

	// 超长名称（>32 字符）与超长编号（>16 位）必须被拦截。
	overlongName := `{
		"platforms": [{
			"id": "plat-1",
			"kind": "platform",
			"continentCode": "C01",
			"continentName": "童话大陆超长名称测试童话大陆超长名称测试童话大陆超长名称测试童话大陆超长名称",
			"materialId": "grass",
			"transform": {"position": [0, 0, 0], "rotation": [0, 0, 0], "scale": [32, 1, 32]},
			"heightField": {"version": 2, "enabled": false, "baseHeight": 0.006, "cellSize": 0.5, "samplesPerChunk": 64, "heightUnit": 0.005, "zeroCode": 32768, "chunks": []}
		}],
		"objects": [],
		"assemblies": [],
		"prefabs": [],
		"vegetationPatches": [],
		"vegetationCoverageLayers": []
	}`
	if _, err := validateState(json.RawMessage(overlongName)); err == nil {
		t.Fatal("expected continentName > 32 runes to be rejected")
	}

	overlongCode := `{
		"platforms": [{
			"id": "plat-1",
			"kind": "platform",
			"continentCode": "C0123456789012345",
			"materialId": "grass",
			"transform": {"position": [0, 0, 0], "rotation": [0, 0, 0], "scale": [32, 1, 32]},
			"heightField": {"version": 2, "enabled": false, "baseHeight": 0.006, "cellSize": 0.5, "samplesPerChunk": 64, "heightUnit": 0.005, "zeroCode": 32768, "chunks": []}
		}],
		"objects": [],
		"assemblies": [],
		"prefabs": [],
		"vegetationPatches": [],
		"vegetationCoverageLayers": []
	}`
	if _, err := validateState(json.RawMessage(overlongCode)); err == nil {
		t.Fatal("expected continentCode > 16 chars to be rejected")
	}
}
