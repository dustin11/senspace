package terrain

import "testing"

func TestValidateTerrainRivers(t *testing.T) {
	level := -0.1
	margin := 0.6
	riffle := 0.3
	tanOut := [2]float64{6, 2}
	tanIn := [2]float64{5, -2}
	valid := []terrainRiver{
		{
			Version:    1,
			Id:         "river-main",
			CurveMode:  "smooth",
			Geology:    "sediment",
			Seed:       42,
			BankMargin: &margin,
			Riffle:     &riffle,
			Points: []terrainRiverPoint{
				{X: -12, Z: -10, HalfWidth: 2.0, Depth: 1.2, WaterLevel: &level, TangentOut: &tanOut},
				{X: 0, Z: 0, HalfWidth: 2.4, Depth: 1.5, WaterLevel: &level, TangentIn: &tanIn, TangentOut: &tanOut},
				{X: 14, Z: 10, HalfWidth: 2.8, Depth: 1.6, WaterLevel: &level},
			},
		},
		{
			Version:   1,
			Id:        "river-carrier-only",
			CurveMode: "smooth",
			Geology:   "none",
			Seed:      7,
			Points: []terrainRiverPoint{
				{X: -6, Z: 2, HalfWidth: 1.8, Depth: 1.0},
				{X: 6, Z: 2, HalfWidth: 1.8, Depth: 1.0},
			},
		},
	}
	if err := validateTerrainRivers(valid); err != nil {
		t.Fatalf("合法河流应通过校验，实际报错: %v", err)
	}

	// 非法用例：点数不足、退化重合点、地质非法、超宽
	badMargin := 5.0
	badTangent := [2]float64{512, 0}
	invalid := [][]terrainRiver{
		{{Version: 1, Id: "r1", Geology: "sediment", Seed: 1, Points: []terrainRiverPoint{{X: 0, Z: 0, HalfWidth: 1, Depth: 1}}}},
		{{Version: 1, Id: "r2", Geology: "sediment", Seed: 1, Points: []terrainRiverPoint{{X: 0, Z: 0, HalfWidth: 1, Depth: 1}, {X: 0.01, Z: 0, HalfWidth: 1, Depth: 1}}}},
		{{Version: 1, Id: "r3", Geology: "lava", Seed: 1, Points: []terrainRiverPoint{{X: 0, Z: 0, HalfWidth: 1, Depth: 1}, {X: 5, Z: 0, HalfWidth: 1, Depth: 1}}}},
		{{Version: 1, Id: "r4", Geology: "bedrock", Seed: 1, BankMargin: &badMargin, Points: []terrainRiverPoint{{X: 0, Z: 0, HalfWidth: 1, Depth: 1}, {X: 5, Z: 0, HalfWidth: 1, Depth: 1}}}},
		{{Version: 1, Id: "r5", CurveMode: "bezier", Geology: "bedrock", Seed: 1, Points: []terrainRiverPoint{{X: 0, Z: 0, HalfWidth: 1, Depth: 1}, {X: 5, Z: 0, HalfWidth: 1, Depth: 1}}}},
		{{Version: 1, Id: "r6", Geology: "bedrock", Seed: 1, Points: []terrainRiverPoint{{X: 0, Z: 0, HalfWidth: 1, Depth: 1, TangentOut: &badTangent}, {X: 5, Z: 0, HalfWidth: 1, Depth: 1}}}},
	}
	for i, tc := range invalid {
		if err := validateTerrainRivers(tc); err == nil {
			t.Fatalf("非法河流用例 #%d 预期被拒绝却通过了", i)
		}
	}
}
