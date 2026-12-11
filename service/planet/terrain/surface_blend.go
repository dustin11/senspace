package terrain

import (
	"math"
	"regexp"

	"senspace/pkg/bizerr"
)

var validTerrainHexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

type terrainSurfaceBlendBand struct {
	MaterialId string    `json:"materialId"`
	Range      []float64 `json:"range"`
	Strength   *float64  `json:"strength,omitempty"`
}

type terrainSurfaceBlendSteep struct {
	MaterialId string    `json:"materialId"`
	SlopeRange []float64 `json:"slopeRange"`
	Strata     *float64  `json:"strata,omitempty"`
	Strength   *float64  `json:"strength,omitempty"`
}

type terrainSurfaceBlendWaterEdge struct {
	MaterialId          string   `json:"materialId"`
	BandWidth           float64  `json:"bandWidth"`
	MaxHeightAboveWater *float64 `json:"maxHeightAboveWater,omitempty"`
	Strength            *float64 `json:"strength,omitempty"`
}

type terrainSurfaceBlendShadeTint struct {
	Sun      string   `json:"sun"`
	Shadow   string   `json:"shadow"`
	Strength *float64 `json:"strength,omitempty"`
}

type terrainSurfaceBlendWindRipple struct {
	Direction  float64 `json:"direction"`
	Wavelength float64 `json:"wavelength"`
	Strength   float64 `json:"strength"`
}

type terrainSurfaceBlendSparkle struct {
	Density  float64 `json:"density"`
	Strength float64 `json:"strength"`
}

// terrainSurfaceBlend 描述通用参数化地表分层混色（坡度露岩、高度分层、水边绿洲、阳阴坡、风纹与微粒闪烁）。
type terrainSurfaceBlend struct {
	Base       string                         `json:"base,omitempty"`
	Steep      *terrainSurfaceBlendSteep      `json:"steep,omitempty"`
	Highland   *terrainSurfaceBlendBand       `json:"highland,omitempty"`
	Lowland    *terrainSurfaceBlendBand       `json:"lowland,omitempty"`
	WaterEdge  *terrainSurfaceBlendWaterEdge  `json:"waterEdge,omitempty"`
	ShadeTint  *terrainSurfaceBlendShadeTint  `json:"shadeTint,omitempty"`
	WindRipple *terrainSurfaceBlendWindRipple `json:"windRipple,omitempty"`
	Sparkle    *terrainSurfaceBlendSparkle    `json:"sparkle,omitempty"`
}

func isValidOptionalRatio(v *float64) bool {
	if v == nil {
		return true
	}
	return !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= 0 && *v <= 1
}

func isFiniteBetween(v, minVal, maxVal float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= minVal && v <= maxVal
}

func validateSurfaceBlendBand(band *terrainSurfaceBlendBand) error {
	if band == nil {
		return nil
	}
	band.MaterialId = normalizeSurfaceMaterialID(band.MaterialId)
	if !IsAllowedSurfaceMaterialID(band.MaterialId) {
		return bizerr.Parameter("地表混色高度层材质无效")
	}
	if len(band.Range) != 2 ||
		!isFiniteBetween(band.Range[0], -1000, 1000) ||
		!isFiniteBetween(band.Range[1], -1000, 1000) ||
		band.Range[0] >= band.Range[1] {
		return bizerr.Parameter("地表混色高度区间无效")
	}
	if !isValidOptionalRatio(band.Strength) {
		return bizerr.Parameter("地表混色高度层强度无效")
	}
	return nil
}

// validateTerrainSurfaceBlend 校验通用地表分层混色配置。
func validateTerrainSurfaceBlend(blend *terrainSurfaceBlend) error {
	if blend == nil {
		return nil
	}
	if blend.Base != "" {
		blend.Base = normalizeSurfaceMaterialID(blend.Base)
		if !IsAllowedSurfaceMaterialID(blend.Base) {
			return bizerr.Parameter("地表混色基础材质无效")
		}
	}
	if s := blend.Steep; s != nil {
		s.MaterialId = normalizeSurfaceMaterialID(s.MaterialId)
		if !IsAllowedSurfaceMaterialID(s.MaterialId) {
			return bizerr.Parameter("地表混色陡坡材质无效")
		}
		if len(s.SlopeRange) != 2 ||
			!isFiniteBetween(s.SlopeRange[0], 0, 1) ||
			!isFiniteBetween(s.SlopeRange[1], 0, 1) ||
			s.SlopeRange[0] >= s.SlopeRange[1] {
			return bizerr.Parameter("地表混色陡坡区间无效")
		}
		if !isValidOptionalRatio(s.Strata) || !isValidOptionalRatio(s.Strength) {
			return bizerr.Parameter("地表混色陡坡参数无效")
		}
	}
	if err := validateSurfaceBlendBand(blend.Highland); err != nil {
		return err
	}
	if err := validateSurfaceBlendBand(blend.Lowland); err != nil {
		return err
	}
	if w := blend.WaterEdge; w != nil {
		w.MaterialId = normalizeSurfaceMaterialID(w.MaterialId)
		if !IsAllowedSurfaceMaterialID(w.MaterialId) {
			return bizerr.Parameter("地表混色水边材质无效")
		}
		if !isFiniteBetween(w.BandWidth, 0.2, 64) {
			return bizerr.Parameter("地表混色水边带宽无效")
		}
		if w.MaxHeightAboveWater != nil && !isFiniteBetween(*w.MaxHeightAboveWater, 0, 32) {
			return bizerr.Parameter("地表混色水边高度阈值无效")
		}
		if !isValidOptionalRatio(w.Strength) {
			return bizerr.Parameter("地表混色水边强度无效")
		}
	}
	if t := blend.ShadeTint; t != nil {
		if !validTerrainHexColor.MatchString(t.Sun) || !validTerrainHexColor.MatchString(t.Shadow) {
			return bizerr.Parameter("地表混色阳阴坡色值无效")
		}
		if !isValidOptionalRatio(t.Strength) {
			return bizerr.Parameter("地表混色阳阴坡强度无效")
		}
	}
	if r := blend.WindRipple; r != nil {
		if !isFiniteBetween(r.Direction, -math.Pi*2, math.Pi*2) ||
			!isFiniteBetween(r.Wavelength, 0.15, 20) ||
			!isFiniteBetween(r.Strength, 0, 1) {
			return bizerr.Parameter("地表混色风纹参数无效")
		}
	}
	if sp := blend.Sparkle; sp != nil {
		if !isFiniteBetween(sp.Density, 1, 80) || !isFiniteBetween(sp.Strength, 0, 1) {
			return bizerr.Parameter("地表混色微粒闪烁参数无效")
		}
	}
	return nil
}
