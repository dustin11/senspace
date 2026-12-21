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

func TestTerrainHeightFieldCellSizeOneAndDynamicContinentBounds(t *testing.T) {
	validOneMeter := `{
		"platforms": [{
			"id": "plat-1m",
			"kind": "platform",
			"continentCode": "C02",
			"continentName": "广域1比1大陆",
			"materialId": "grass",
			"transform": {"position": [100, -14, 0], "rotation": [0, 0, 0], "scale": [352, 1, 282]},
			"mountains": [{
				"id": "mtn-tall",
				"version": 1,
				"center": [40, -30],
				"height": 68,
				"radius": 32,
				"rotation": 0,
				"seed": 42,
				"sediment": 1,
				"grass": 1,
				"gravel": 0.4,
				"erosion": 1
			}],
			"heightField": {
				"version": 2,
				"enabled": true,
				"baseHeight": 0.006,
				"cellSize": 1,
				"samplesPerChunk": 64,
				"heightUnit": 0.005,
				"zeroCode": 32768,
				"chunks": [{"x": 0, "z": 0, "encoding": "constant", "code": 32968}],
				"lakes": [{
					"id": "lake-deep",
					"version": 1,
					"center": [-20, 15],
					"radius": 36,
					"width": 28,
					"depth": 22,
					"rotation": 0,
					"geology": "sediment",
					"seed": 77
				}]
			}
		}],
		"objects": [],
		"assemblies": [],
		"prefabs": [],
		"vegetationPatches": [],
		"vegetationCoverageLayers": []
	}`
	normalized, err := validateState(json.RawMessage(validOneMeter))
	if err != nil {
		t.Fatalf("expected cellSize=1 terrain to pass validation, got %v", err)
	}
	metric := strings.Replace(validOneMeter, `"cellSize": 1`, `"cellSize": 1.1`, 1)
	if _, err := validateState(json.RawMessage(metric)); err != nil {
		t.Fatalf("expected cellSize=1.1 terrain to pass validation, got %v", err)
	}
	entries, err := extractTerrainSpatialAddresses(normalized)
	if err != nil {
		t.Fatalf("extractTerrainSpatialAddresses failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 continent entry, got %d", len(entries))
	}
	var bounds struct {
		Min [3]float64 `json:"min"`
		Max [3]float64 `json:"max"`
	}
	if err := json.Unmarshal([]byte(entries[0].BoundsJson), &bounds); err != nil {
		t.Fatalf("unmarshal bounds failed: %v", err)
	}
	// 平台 Y=-14，湖深 22 -> minY <= -38；山高 68 -> maxY >= 60。
	if bounds.Min[1] > -38 {
		t.Fatalf("expected continent minY <= -38 for 22m deep lake, got %v", bounds.Min[1])
	}
	if bounds.Max[1] < 60 {
		t.Fatalf("expected continent maxY >= 60 for 68m mountain, got %v", bounds.Max[1])
	}

	invalidCellSize := `{
		"platforms": [{
			"id": "plat-bad",
			"kind": "platform",
			"materialId": "grass",
			"transform": {"position": [0, 0, 0], "rotation": [0, 0, 0], "scale": [64, 1, 64]},
			"heightField": {"version": 2, "enabled": false, "baseHeight": 0.006, "cellSize": 0.75, "samplesPerChunk": 64, "heightUnit": 0.005, "zeroCode": 32768, "chunks": []}
		}],
		"objects": []
	}`
	if _, err := validateState(json.RawMessage(invalidCellSize)); err == nil {
		t.Fatal("expected unsupported cellSize=0.75 to be rejected")
	}
}
