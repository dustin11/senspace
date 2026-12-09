package terrain

import "testing"

func TestValidateTerrainPlatformTheme(t *testing.T) {
	valid := &terrainPlatformTheme{
		Id:        "desert-oasis",
		Placement: &terrainValleyPlacement{Center: []float64{12, -8}, Scale: 0.8},
		Params:    map[string]float64{"fogDensity": 0.25},
	}
	if err := validateTerrainPlatformTheme(valid); err != nil {
		t.Fatalf("合法主题应通过校验，实际报错: %v", err)
	}
	if err := validateTerrainPlatformTheme(nil); err != nil {
		t.Fatalf("nil 主题应通过校验，实际报错: %v", err)
	}

	invalidCases := []*terrainPlatformTheme{
		{Id: "INVALID_UPPER"},
		{Id: "../escape"},
		{Id: "desert", Placement: &terrainValleyPlacement{Center: []float64{1}, Scale: 0.8}},
		{Id: "desert", Placement: &terrainValleyPlacement{Center: []float64{0, 0}, Scale: 0.1}},
		{Id: "desert", Params: map[string]float64{"bad key": 1}},
	}
	for i, tc := range invalidCases {
		if err := validateTerrainPlatformTheme(tc); err == nil {
			t.Fatalf("非法主题用例 #%d 预期被拒绝却通过了", i)
		}
	}
}
