package terrain

import "testing"

func TestValidateTerrainRivers(t *testing.T) {
	level := -0.1
	margin := 0.6
	riffle := 0.3
	valid := []terrainRiver{
		{
			Version: 1,
			Id:      "river-main",
			Geology: "sediment",
			Seed:    42,
			BankMargin: &margin,
			Riffle:     &riffle,
			Points: []terrainRiverPoint{
				{X: -12, Z: -10, HalfWidth: 2.0, Depth: 1.2, WaterLevel: &level},
				{X: 0, Z: 0, HalfWidth: 2.4, Depth: 1.5, WaterLevel: &level},
				{X: 14, Z: 10, HalfWidth: 2.8, Depth: 1.6, WaterLevel: &level},
			},
		},
	}
	if err := validateTerrainRivers(valid); err != nil {
		t.Fatalf("合法河流应通过校验，实际报错: %v", err)
	}

	// 非法用例：点数不足、退化重合点、地质非法、超宽
	badMargin := 5.0
	invalid := [][]terrainRiver{
		{{Version: 1, Id: "r1", Geology: "sediment", Seed: 1, Points: []terrainRiverPoint{{X: 0, Z: 0, HalfWidth: 1, Depth: 1}}}},
		{{Version: 1, Id: "r2", Geology: "sediment", Seed: 1, Points: []terrainRiverPoint{{X: 0, Z: 0, HalfWidth: 1, Depth: 1}, {X: 0.01, Z: 0, HalfWidth: 1, Depth: 1}}}},
		{{Version: 1, Id: "r3", Geology: "lava", Seed: 1, Points: []terrainRiverPoint{{X: 0, Z: 0, HalfWidth: 1, Depth: 1}, {X: 5, Z: 0, HalfWidth: 1, Depth: 1}}}},
		{{Version: 1, Id: "r4", Geology: "bedrock", Seed: 1, BankMargin: &badMargin, Points: []terrainRiverPoint{{X: 0, Z: 0, HalfWidth: 1, Depth: 1}, {X: 5, Z: 0, HalfWidth: 1, Depth: 1}}}},
	}
	for i, tc := range invalid {
		if err := validateTerrainRivers(tc); err == nil {
			t.Fatalf("非法河流用例 #%d 预期被拒绝却通过了", i)
		}
	}
}
