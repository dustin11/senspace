package terrain

import (
	"math"

	"senspace/pkg/bizerr"
)

// 通用非破坏河流中心线上的单个控制点（平台局部米制坐标）。
type terrainRiverPoint struct {
	X          float64    `json:"x"`
	Z          float64    `json:"z"`
	HalfWidth  float64    `json:"halfWidth"`
	Depth      float64    `json:"depth"`
	WaterLevel *float64   `json:"waterLevel,omitempty"`
	TangentIn  *[2]float64 `json:"tangentIn,omitempty"`
	TangentOut *[2]float64 `json:"tangentOut,omitempty"`
}

// 平台局部米制非破坏河流定义。
type terrainRiver struct {
	Version    int                 `json:"version"`
	Id         string              `json:"id"`
	Points     []terrainRiverPoint `json:"points"`
	CurveMode  string              `json:"curveMode,omitempty"`
	Geology    string              `json:"geology"`
	BankMargin *float64            `json:"bankMargin,omitempty"`
	Riffle     *float64            `json:"riffle,omitempty"`
	Seed       int64               `json:"seed"`
}

func validateTerrainRivers(rivers []terrainRiver) error {
	if len(rivers) > 16 {
		return bizerr.Parameter("每个平台最多容纳 16 条河流")
	}
	ids := make(map[string]struct{}, len(rivers))
	within := func(v, min, max float64) bool {
		return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= min && v <= max
	}
	validTangent := func(t *[2]float64) bool {
		return t == nil || (within(t[0], -256, 256) && within(t[1], -256, 256))
	}
	for _, river := range rivers {
		if err := validateTerrainRecordId(river.Id, ids); err != nil {
			return err
		}
		if river.Version != 1 ||
			len(river.Points) < 2 || len(river.Points) > 64 ||
			river.Seed < 0 || river.Seed > maxTerrainVariantSeed ||
			(river.CurveMode != "" && river.CurveMode != "smooth" && river.CurveMode != "linear") ||
			(river.Geology != "sediment" && river.Geology != "bedrock" && river.Geology != "none") ||
			(river.BankMargin != nil && !within(*river.BankMargin, 0.15, 2.0)) ||
			(river.Riffle != nil && !within(*river.Riffle, 0, 1)) {
			return bizerr.Parameter("河流参数无效")
		}
		totalLength := 0.0
		for i, pt := range river.Points {
			if !within(pt.X, -10000, 10000) ||
				!within(pt.Z, -10000, 10000) ||
				!within(pt.HalfWidth, 0.4, 32) ||
				!within(pt.Depth, 0.15, 16) ||
				(pt.WaterLevel != nil && !within(*pt.WaterLevel, -10000, 10000)) ||
				!validTangent(pt.TangentIn) ||
				!validTangent(pt.TangentOut) {
				return bizerr.Parameter("河流控制点参数无效")
			}
			if i > 0 {
				totalLength += math.Hypot(pt.X-river.Points[i-1].X, pt.Z-river.Points[i-1].Z)
			}
		}
		if totalLength < 0.25 {
			return bizerr.Parameter("河流有效长度过短")
		}
	}
	return nil
}
