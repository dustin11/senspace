package terrain

import (
	"encoding/json"
	"math"

	"senspace/pkg/bizerr"
)

// 湖盆保存在平台局部坐标内。湖床网格与可蓄水范围从这些参数重建。
type terrainLake struct {
	Version  int       `json:"version"`
	Id       string    `json:"id"`
	Center   []float64 `json:"center"`
	Rotation float64   `json:"rotation"`
	Radius   float64   `json:"radius"`
	Width    float64   `json:"width"`
	Depth    float64   `json:"depth"`
	// 内圈占岸线半径的比例，缺省时由湖形采用原有比例。
	InnerRatio *float64 `json:"innerRatio,omitempty"`
	// 岸线控制点按角度排列；缺省时使用种子岸线。
	Shoreline []terrainLakeShorePoint `json:"shoreline,omitempty"`
	// 细化后的角度与岸线控制点一一对应。
	ShorelineSampleAngles []float64 `json:"shorelineSampleAngles,omitempty"`
	// 四个岸线编号在各自分区内的偏角。
	ShoreAngles []float64 `json:"shoreAngles,omitempty"`
	// 接受旧客户端传来的编辑范围，写入文档前移除。
	LegacyShoreRanges json.RawMessage `json:"shoreRanges,omitempty"`
	// 岩台、洞穴和首次雕刻时中心未开挖地面的高度。
	Ledges     []terrainMountainLedge `json:"ledges,omitempty"`
	Caves      []terrainMountainCave  `json:"caves,omitempty"`
	SculptBase *float64               `json:"sculptBase,omitempty"`
	Seed       int64                  `json:"seed"`
	Geology    string                 `json:"geology"`
}

// 岸线半径、坡度和浅滩宽度以湖盆局部比例保存。
type terrainLakeShorePoint struct {
	RadiusScale float64 `json:"radiusScale"`
	Steepness   float64 `json:"steepness"`
	ShelfRatio  float64 `json:"shelfRatio"`
}

func validateTerrainLakes(lakes []terrainLake) error {
	if len(lakes) > 48 {
		return bizerr.Parameter("每个平台最多容纳 48 个湖盆")
	}
	ids := make(map[string]struct{}, len(lakes))
	within := func(v, min, max float64) bool { return v >= min && v <= max }
	for _, lake := range lakes {
		if err := validateTerrainRecordId(lake.Id, ids); err != nil {
			return err
		}
		if lake.Version != 1 || len(lake.Center) != 2 || !within(lake.Center[0], -10000, 10000) ||
			!within(lake.Center[1], -10000, 10000) || !within(lake.Rotation, -math.Pi, math.Pi) ||
			!within(lake.Radius, .8, 64) || !within(lake.Width, .8, 64) || !within(lake.Depth, .15, 24) ||
			(lake.InnerRatio != nil && !within(*lake.InnerRatio, .15, .85)) ||
			(lake.SculptBase != nil && !within(*lake.SculptBase, -10000, 10000)) ||
			lake.Seed < 0 || lake.Seed > 2147483647 || (lake.Geology != "sediment" && lake.Geology != "bedrock") {
			return bizerr.Parameter("湖盆地质或形态参数无效")
		}
		if lake.ShorelineSampleAngles == nil && len(lake.Shoreline) != 0 && len(lake.Shoreline) != 8 && len(lake.Shoreline) != 128 {
			return bizerr.Parameter("湖盆岸线采样数量无效")
		}
		if lake.ShoreAngles != nil && len(lake.ShoreAngles) != 4 {
			return bizerr.Parameter("湖盆岸线需要四个编号")
		}
		for _, angle := range lake.ShoreAngles {
			if !within(angle, -math.Pi/4, math.Pi/4) {
				return bizerr.Parameter("湖盆岸线编号位置超出分区")
			}
		}
		if lake.ShorelineSampleAngles != nil && !validTerrainContourSampleAngles(lake.ShorelineSampleAngles, len(lake.Shoreline)) {
			return bizerr.Parameter("湖盆岸线采样角无效")
		}
		for _, point := range lake.Shoreline {
			if !within(point.RadiusScale, minTerrainContourScale, maxTerrainContourScale) || !within(point.Steepness, .65, 1.6) || !within(point.ShelfRatio, 0, .45) {
				return bizerr.Parameter("湖盆岸线控制点参数无效")
			}
		}
		if err := validateTerrainSculpt(lake.Ledges, lake.Caves, make(map[string]struct{})); err != nil {
			return err
		}
	}
	return nil
}
