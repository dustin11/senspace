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

func TestValidateTerrainPlatformEnvironmentRainbowAndSunShafts(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	b := func(v bool) *bool { return &v }
	valid := &terrainPlatformEnvironment{
		SkyZenith:  "#6c89a6",
		SkyHorizon: "#f2dfbe",
		Rainbow: &terrainPlatformSkyRainbow{
			Enabled:   b(true),
			Azimuth:   f(-2.0),
			Elevation: f(0.35),
			Radius:    f(0.55),
			Width:     f(0.05),
			Intensity: f(0.45),
		},
		SunShafts: &terrainPlatformSunShafts{
			Enabled:   b(true),
			Color:     "#fff0c4",
			Azimuth:   f(-0.9),
			Elevation: f(0.58),
			Spread:    f(0.56),
			Intensity: f(0.42),
		},
	}
	if err := validateTerrainPlatformEnvironment(valid); err != nil {
		t.Fatalf("合法彩虹与光束环境应通过校验: %v", err)
	}
	invalidCases := []*terrainPlatformEnvironment{
		{SkyZenith: "#6c89a6", SkyHorizon: "#f2dfbe", Rainbow: &terrainPlatformSkyRainbow{Radius: f(2.0)}},
		{SkyZenith: "#6c89a6", SkyHorizon: "#f2dfbe", Rainbow: &terrainPlatformSkyRainbow{Width: f(0.5)}},
		{SkyZenith: "#6c89a6", SkyHorizon: "#f2dfbe", Rainbow: &terrainPlatformSkyRainbow{Intensity: f(1.5)}},
		{SkyZenith: "#6c89a6", SkyHorizon: "#f2dfbe", SunShafts: &terrainPlatformSunShafts{Color: "gold"}},
		{SkyZenith: "#6c89a6", SkyHorizon: "#f2dfbe", SunShafts: &terrainPlatformSunShafts{Elevation: f(0.01)}},
		{SkyZenith: "#6c89a6", SkyHorizon: "#f2dfbe", SunShafts: &terrainPlatformSunShafts{Spread: f(2.2)}},
	}
	for i, tc := range invalidCases {
		if err := validateTerrainPlatformEnvironment(tc); err == nil {
			t.Fatalf("非法环境用例 #%d 预期被拒绝却通过了", i)
		}
	}
}

func TestValidateTerrainPlatformNpcPlacements(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	valid := []terrainPlatformNpcPlacement{
		{
			Id:            "npc-guqin",
			AppearanceId:  "g:m:immortal-guqin",
			DisplayName:   "抚琴仙女",
			LocalPosition: []float64{2.5, 4.0, -3.0},
			Yaw:           f(1.2),
			Posture:       "sit",
			Behavior:      "play-guqin",
			SeatObjectId:  "stool-1",
			PropObjectId:  "guqin-1",
			Params:        map[string]float64{"tempo": 1.0},
		},
		{
			Id:            "npc-stroll",
			AppearanceId:  "g:m:immortal-lotus",
			LocalPosition: []float64{-4, 1, 2},
			Posture:       "stand",
			Behavior:      "stroll",
			PatrolPath:    [][]float64{{-4, 1, 2}, {4, 1, 2}},
		},
	}
	if err := validateTerrainPlatformNpcPlacements(valid); err != nil {
		t.Fatalf("合法平台 NPC 布置应通过校验: %v", err)
	}
	invalidCases := [][]terrainPlatformNpcPlacement{
		{{Id: "bad-key", AppearanceId: "c2:m:immortal", LocalPosition: []float64{0, 0, 0}}},
		{{Id: "dup", AppearanceId: "g:m:girl", LocalPosition: []float64{0, 0, 0}}, {Id: "dup", AppearanceId: "g:m:girl", LocalPosition: []float64{1, 0, 0}}},
		{{Id: "bad-pos", AppearanceId: "g:m:girl", LocalPosition: []float64{0, 0}}},
		{{Id: "bad-posture", AppearanceId: "g:m:girl", LocalPosition: []float64{0, 0, 0}, Posture: "fly"}},
		{{Id: "bad-behavior", AppearanceId: "g:m:girl", LocalPosition: []float64{0, 0, 0}, Behavior: "BAD_BEHAVIOR"}},
		{{Id: "bad-patrol", AppearanceId: "g:m:girl", LocalPosition: []float64{0, 0, 0}, PatrolPath: [][]float64{{0, 0}}}},
	}
	for i, tc := range invalidCases {
		if err := validateTerrainPlatformNpcPlacements(tc); err == nil {
			t.Fatalf("非法平台 NPC 用例 #%d 预期被拒绝却通过了", i)
		}
	}
}
