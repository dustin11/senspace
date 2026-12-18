package terrain

import (
	"math"
	"regexp"
	"strings"

	"senspace/pkg/bizerr"
)

var terrainRoadHubIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$`)

// terrainRoadHubShape 描述模型自带道路接驳平台的平面轮廓（圆形或圆角矩形）。
type terrainRoadHubShape struct {
	Kind         string   `json:"kind"`
	Radius       *float64 `json:"radius,omitempty"`
	Width        *float64 `json:"width,omitempty"`
	Depth        *float64 `json:"depth,omitempty"`
	Yaw          *float64 `json:"yaw,omitempty"`
	CornerRadius *float64 `json:"cornerRadius,omitempty"`
}

// terrainRoadHub 描述附着在地形物件、预制体部件或组合体上的通用道路接驳平台（模型局部坐标系）。
type terrainRoadHub struct {
	Id            string              `json:"id"`
	LocalCenter   []float64           `json:"localCenter,omitempty"`
	Shape         terrainRoadHubShape `json:"shape"`
	StyleId       string              `json:"styleId,omitempty"`
	SurfaceOffset *float64            `json:"surfaceOffset,omitempty"`
}

func validateTerrainRoadHub(hub *terrainRoadHub) error {
	if hub == nil {
		return nil
	}
	hub.Id = strings.TrimSpace(hub.Id)
	if !terrainRoadHubIDPattern.MatchString(hub.Id) {
		return bizerr.Parameter("模型道路接驳平台 id 无效")
	}
	if len(hub.LocalCenter) > 0 {
		if len(hub.LocalCenter) != 3 {
			return bizerr.Parameter("模型道路接驳平台 localCenter 无效")
		}
		for _, v := range hub.LocalCenter {
			if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 512 {
				return bizerr.Parameter("模型道路接驳平台 localCenter 越界")
			}
		}
	}
	switch hub.Shape.Kind {
	case "circle":
		if hub.Shape.Radius == nil || math.IsNaN(*hub.Shape.Radius) || math.IsInf(*hub.Shape.Radius, 0) ||
			*hub.Shape.Radius < 0.25 || *hub.Shape.Radius > 64 {
			return bizerr.Parameter("模型圆形道路接驳平台半径无效")
		}
		hub.Shape.Width = nil
		hub.Shape.Depth = nil
		hub.Shape.Yaw = nil
		hub.Shape.CornerRadius = nil
	case "rect":
		if hub.Shape.Width == nil || math.IsNaN(*hub.Shape.Width) || math.IsInf(*hub.Shape.Width, 0) ||
			*hub.Shape.Width < 0.5 || *hub.Shape.Width > 128 ||
			hub.Shape.Depth == nil || math.IsNaN(*hub.Shape.Depth) || math.IsInf(*hub.Shape.Depth, 0) ||
			*hub.Shape.Depth < 0.5 || *hub.Shape.Depth > 128 {
			return bizerr.Parameter("模型矩形道路接驳平台尺寸无效")
		}
		if hub.Shape.Yaw != nil && (math.IsNaN(*hub.Shape.Yaw) || math.IsInf(*hub.Shape.Yaw, 0)) {
			return bizerr.Parameter("模型矩形道路接驳平台旋转角无效")
		}
		if hub.Shape.CornerRadius != nil {
			if math.IsNaN(*hub.Shape.CornerRadius) || math.IsInf(*hub.Shape.CornerRadius, 0) || *hub.Shape.CornerRadius < 0 {
				return bizerr.Parameter("模型矩形道路接驳平台圆角无效")
			}
		}
		hub.Shape.Radius = nil
	default:
		return bizerr.Parameter("模型道路接驳平台形状类型无效")
	}
	if hub.StyleId != "" {
		hub.StyleId = normalizeSurfaceMaterialID(hub.StyleId)
		if !IsAllowedSurfaceMaterialID(hub.StyleId) {
			return bizerr.Parameter("模型道路接驳平台材质无效")
		}
	}
	if hub.SurfaceOffset != nil {
		if math.IsNaN(*hub.SurfaceOffset) || math.IsInf(*hub.SurfaceOffset, 0) || math.Abs(*hub.SurfaceOffset) > 2 {
			return bizerr.Parameter("模型道路接驳平台微调高度无效")
		}
	}
	return nil
}

func validateTerrainRoadHubList(hubs []terrainRoadHub) error {
	if len(hubs) > 8 {
		return bizerr.Parameter("单个组合体最多包含 8 个道路接驳平台")
	}
	seen := make(map[string]struct{}, len(hubs))
	for i := range hubs {
		if err := validateTerrainRoadHub(&hubs[i]); err != nil {
			return err
		}
		if _, dup := seen[hubs[i].Id]; dup {
			return bizerr.Parameter("组合体道路接驳平台 id 重复")
		}
		seen[hubs[i].Id] = struct{}{}
	}
	return nil
}
