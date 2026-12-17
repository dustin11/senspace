package road

import (
	"encoding/json"
	"strings"
	"testing"

	address_domain "senspace/domain/planet/address"
)

func TestValidateAndExtractRoadCorridors(t *testing.T) {
	source := `{
		"addressCounters": {"nextRoadSeq": 2},
		"nodes": [
			{"id": "n1", "anchor": {"kind": "surface", "surfaceId": "face-PlanetTerrain:10001", "regionId": "plat-1", "surfacePoint": [0, 0, 0], "normalOffset": 0}, "tangentMode": "auto", "width": 3},
			{"id": "n2", "anchor": {"kind": "surface", "surfaceId": "face-PlanetTerrain:10001", "regionId": "plat-1", "surfacePoint": [20, 0, 0], "normalOffset": 0}, "tangentMode": "auto", "width": 3}
		],
		"edges": [{
			"id": "e1",
			"fromNodeId": "n1",
			"toNodeId": "n2",
			"corridorId": "corr-1",
			"styleId": "asphalt",
			"surfaceMode": "conform",
			"shoulderWidth": 0.6,
			"maxGrade": 0.35,
			"elevationOffset": 0,
			"direction": "both",
			"speedLimit": 18,
			"routeModes": ["ground"]
		}],
		"corridors": [{
			"id": "corr-1",
			"code": "R001",
			"name": "枫叶大道",
			"platformId": "plat-1",
			"platformIds": ["plat-1"]
		}]
	}`

	normalized, err := validateState(json.RawMessage(source))
	if err != nil {
		t.Fatalf("validate road corridors: %v", err)
	}
	entries, err := extractRoadSpatialAddresses(normalized)
	if err != nil {
		t.Fatalf("extract road spatial addresses: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 road entry, got %d", len(entries))
	}
	if entries[0].EntityKind != address_domain.EntityKindRoad || entries[0].EntityUid != "corr-1" || entries[0].Code != "R001" || entries[0].Name != "枫叶大道" || entries[0].ContinentUid != "plat-1" || entries[0].AnchorX != 10 {
		t.Fatalf("unexpected road entry: %+v", entries[0])
	}

	// 重复道路编号必须拒绝。
	dup := strings.Replace(source, `"platformIds": ["plat-1"]`, `"platformIds": ["plat-1"]}, {"id": "corr-2", "code": "r001", "name": "重号路"`, 1)
	if _, err := validateState(json.RawMessage(dup)); err == nil {
		t.Fatal("expected duplicate road code to fail")
	}

	// 超长路名（>32 字符）与超长道路编号（>16 位）必须被拦截。
	overlongRoadName := `{
		"nodes": [],
		"edges": [],
		"corridors": [{"id": "c-1", "code": "R001", "name": "这是一条超过三十二个字符上限的非常非常非常非常长的童话大陆道路名称测试"}]
	}`
	if _, err := validateState(json.RawMessage(overlongRoadName)); err == nil {
		t.Fatal("expected road name > 32 runes to be rejected")
	}

	overlongRoadCode := `{
		"nodes": [],
		"edges": [],
		"corridors": [{"id": "c-1", "code": "R0123456789012345", "name": "草甸石径"}]
	}`
	if _, err := validateState(json.RawMessage(overlongRoadCode)); err == nil {
		t.Fatal("expected road code > 16 chars to be rejected")
	}
}
