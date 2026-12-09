package terrain

import (
	"math"
	"regexp"

	"senspace/pkg/bizerr"
)

var (
	validTerrainThemeID       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	validTerrainThemeParamKey = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,47}$`)
)

const maxTerrainThemeParams = 32

type terrainPlatformEnvironment struct {
	SkyZenith       string   `json:"skyZenith"`
	SkyHorizon      string   `json:"skyHorizon"`
	SunHaze         string   `json:"sunHaze,omitempty"`
	SunHazeStrength *float64 `json:"sunHazeStrength,omitempty"`
	SunAzimuth      *float64 `json:"sunAzimuth,omitempty"`
	FogColor        string   `json:"fogColor,omitempty"`
	FogDensity      *float64 `json:"fogDensity,omitempty"`
	CloudDensity    *float64 `json:"cloudDensity,omitempty"`
}

type terrainPlatformDefaultCamera struct {
	Eye      []float64 `json:"eye"`
	Target   []float64 `json:"target"`
	Duration *float64  `json:"duration,omitempty"`
}

func validateTerrainPlatformEnvironment(env *terrainPlatformEnvironment) error {
	if env == nil {
		return nil
	}
	if !validTerrainHexColor.MatchString(env.SkyZenith) || !validTerrainHexColor.MatchString(env.SkyHorizon) {
		return bizerr.Parameter("地形环境天色配置无效")
	}
	if env.SunHaze != "" && !validTerrainHexColor.MatchString(env.SunHaze) {
		return bizerr.Parameter("地形环境太阳辉光色值无效")
	}
	if !isValidOptionalRatio(env.SunHazeStrength) {
		return bizerr.Parameter("地形环境太阳辉光强度无效")
	}
	if env.SunAzimuth != nil && !isFiniteBetween(*env.SunAzimuth, -math.Pi*2, math.Pi*2) {
		return bizerr.Parameter("地形环境太阳方位角无效")
	}
	if env.FogColor != "" && !validTerrainHexColor.MatchString(env.FogColor) {
		return bizerr.Parameter("地形环境雾色无效")
	}
	if env.FogDensity != nil && !isFiniteBetween(*env.FogDensity, 0, 0.05) {
		return bizerr.Parameter("地形环境雾浓度无效")
	}
	if !isValidOptionalRatio(env.CloudDensity) {
		return bizerr.Parameter("地形环境云层密度无效")
	}
	return nil
}

func validateTerrainPlatformDefaultCamera(cam *terrainPlatformDefaultCamera) error {
	if cam == nil {
		return nil
	}
	if !validTerrainVector(cam.Eye, false, 10000) || !validTerrainVector(cam.Target, false, 10000) {
		return bizerr.Parameter("地形推荐机位坐标无效")
	}
	if cam.Duration != nil && !isFiniteBetween(*cam.Duration, 100, 5000) {
		return bizerr.Parameter("地形推荐机位过渡时长无效")
	}
	return nil
}

// validateTerrainPlatformTheme 校验通用平台主题扩展配置。
func validateTerrainPlatformTheme(theme *terrainPlatformTheme) error {
	if theme == nil {
		return nil
	}
	if !validTerrainThemeID.MatchString(theme.Id) {
		return bizerr.Parameter("地形平台主题标识无效")
	}
	if p := theme.Placement; p != nil {
		if len(p.Center) != 2 ||
			math.IsNaN(p.Center[0]) || math.IsInf(p.Center[0], 0) || math.Abs(p.Center[0]) > 10000 ||
			math.IsNaN(p.Center[1]) || math.IsInf(p.Center[1], 0) || math.Abs(p.Center[1]) > 10000 ||
			math.IsNaN(p.Scale) || math.IsInf(p.Scale, 0) || p.Scale < 0.22 || p.Scale > 1 {
			return bizerr.Parameter("地形平台主题安装标架无效")
		}
	}
	if len(theme.Params) > maxTerrainThemeParams {
		return bizerr.Parameter("地形平台主题参数数量超过上限")
	}
	for key, val := range theme.Params {
		if !validTerrainThemeParamKey.MatchString(key) || math.IsNaN(val) || math.IsInf(val, 0) || math.Abs(val) > maxTransformComponent {
			return bizerr.Parameter("地形平台主题参数无效")
		}
	}
	if err := validateTerrainPlatformEnvironment(theme.Environment); err != nil {
		return err
	}
	if err := validateTerrainPlatformDefaultCamera(theme.DefaultCamera); err != nil {
		return err
	}
	return nil
}
