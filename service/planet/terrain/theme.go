package terrain

import (
	"encoding/json"
	"math"
	"regexp"

	"senspace/pkg/bizerr"
)

var (
	validTerrainThemeID       = regexp.MustCompile(`^([a-z][a-z0-9-]{0,63}|[1-9][0-9]{0,18})$`)
	validTerrainThemeParamKey = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,47}$`)
	validTerrainThemeAssetKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)
	validGlobalAvatarKey      = regexp.MustCompile(`^g:m:[a-z][a-z0-9-]{0,47}$`)
	validNpcBehaviorKey       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)
)

const (
	maxTerrainThemeParams          = 32
	maxTerrainSkyStops             = 16
	maxPlatformNpcPlacements       = 64
	maxPlatformNpcPatrolPoints     = 64
	maxPlatformNpcParams           = 16
)

type terrainSkyStop struct {
	Elevation float64
	Color     string
}

func (s *terrainSkyStop) UnmarshalJSON(raw []byte) error {
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil || len(arr) != 2 {
		return bizerr.Parameter("地形天空色标格式必须为 [elevation, color]")
	}
	if err := json.Unmarshal(arr[0], &s.Elevation); err != nil {
		return bizerr.Parameter("地形天空色标高度无效")
	}
	if err := json.Unmarshal(arr[1], &s.Color); err != nil {
		return bizerr.Parameter("地形天空色标颜色无效")
	}
	return nil
}

func (s terrainSkyStop) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{s.Elevation, s.Color})
}

type terrainPlatformSkyRainbow struct {
	Enabled   *bool    `json:"enabled,omitempty"`
	Azimuth   *float64 `json:"azimuth,omitempty"`
	Elevation *float64 `json:"elevation,omitempty"`
	Radius    *float64 `json:"radius,omitempty"`
	Width     *float64 `json:"width,omitempty"`
	Intensity *float64 `json:"intensity,omitempty"`
}

type terrainPlatformSunShafts struct {
	Enabled   *bool    `json:"enabled,omitempty"`
	Color     string   `json:"color,omitempty"`
	Azimuth   *float64 `json:"azimuth,omitempty"`
	Elevation *float64 `json:"elevation,omitempty"`
	Spread    *float64 `json:"spread,omitempty"`
	Intensity *float64 `json:"intensity,omitempty"`
}

type terrainPlatformEnvironment struct {
	SkyZenith         string                      `json:"skyZenith"`
	SkyHorizon        string                      `json:"skyHorizon"`
	SkyStops          []terrainSkyStop            `json:"skyStops,omitempty"`
	SkyProjection     string                      `json:"skyProjection,omitempty"`
	SunHaze           string                      `json:"sunHaze,omitempty"`
	SunHazeStrength   *float64                    `json:"sunHazeStrength,omitempty"`
	SunHazeFalloff    *float64                    `json:"sunHazeFalloff,omitempty"`
	SunAzimuth        *float64                    `json:"sunAzimuth,omitempty"`
	FogColor          string                      `json:"fogColor,omitempty"`
	FogDensity        *float64                    `json:"fogDensity,omitempty"`
	CloudDensity      *float64                    `json:"cloudDensity,omitempty"`
	Rainbow           *terrainPlatformSkyRainbow  `json:"rainbow,omitempty"`
	SunShafts         *terrainPlatformSunShafts   `json:"sunShafts,omitempty"`
	BoundsHalfExtent  []float64                   `json:"boundsHalfExtent,omitempty"`
	BoundsHeightRange []float64                   `json:"boundsHeightRange,omitempty"`
	MaxDistance       *float64                    `json:"maxDistance,omitempty"`
}

type terrainPlatformNpcPlacement struct {
	Id            string             `json:"id"`
	AppearanceId  string             `json:"appearanceId"`
	DisplayName   string             `json:"displayName,omitempty"`
	LocalPosition []float64          `json:"localPosition"`
	Yaw           *float64           `json:"yaw,omitempty"`
	Posture       string             `json:"posture,omitempty"`
	Behavior      string             `json:"behavior,omitempty"`
	PatrolPath    [][]float64        `json:"patrolPath,omitempty"`
	SeatObjectId  string             `json:"seatObjectId,omitempty"`
	PropObjectId  string             `json:"propObjectId,omitempty"`
	Params        map[string]float64 `json:"params,omitempty"`
}

type terrainPlatformGroundPigment struct {
	PigmentTexture   string    `json:"pigmentTexture"`
	BankStoneTexture string    `json:"bankStoneTexture,omitempty"`
	Extent           []float64 `json:"extent,omitempty"`
	TargetMaterialId string    `json:"targetMaterialId,omitempty"`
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
	if len(env.SkyStops) > maxTerrainSkyStops {
		return bizerr.Parameter("地形环境天空色标数量超过上限")
	}
	prevElev := -1.0
	for _, stop := range env.SkyStops {
		if !isFiniteBetween(stop.Elevation, 0, 2) || stop.Elevation < prevElev || !validTerrainHexColor.MatchString(stop.Color) {
			return bizerr.Parameter("地形环境天空色标无效")
		}
		prevElev = stop.Elevation
	}
	if env.SkyProjection != "" && env.SkyProjection != "spherical" && env.SkyProjection != "perspective" {
		return bizerr.Parameter("地形环境天空投影模式无效")
	}
	if env.SunHaze != "" && !validTerrainHexColor.MatchString(env.SunHaze) {
		return bizerr.Parameter("地形环境太阳辉光色值无效")
	}
	if !isValidOptionalRatio(env.SunHazeStrength) {
		return bizerr.Parameter("地形环境太阳辉光强度无效")
	}
	if env.SunHazeFalloff != nil && !isFiniteBetween(*env.SunHazeFalloff, 0, 4) {
		return bizerr.Parameter("地形环境太阳辉光衰减系数无效")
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
	if rb := env.Rainbow; rb != nil {
		if rb.Azimuth != nil && !isFiniteBetween(*rb.Azimuth, -math.Pi*2, math.Pi*2) {
			return bizerr.Parameter("地形环境彩虹方位角无效")
		}
		if rb.Elevation != nil && !isFiniteBetween(*rb.Elevation, -0.5, math.Pi*0.5) {
			return bizerr.Parameter("地形环境彩虹仰角无效")
		}
		if rb.Radius != nil && !isFiniteBetween(*rb.Radius, 0.1, 1.2) {
			return bizerr.Parameter("地形环境彩虹半径无效")
		}
		if rb.Width != nil && !isFiniteBetween(*rb.Width, 0.01, 0.25) {
			return bizerr.Parameter("地形环境彩虹宽度无效")
		}
		if !isValidOptionalRatio(rb.Intensity) {
			return bizerr.Parameter("地形环境彩虹强度无效")
		}
	}
	if sh := env.SunShafts; sh != nil {
		if sh.Color != "" && !validTerrainHexColor.MatchString(sh.Color) {
			return bizerr.Parameter("地形环境光束色值无效")
		}
		if sh.Azimuth != nil && !isFiniteBetween(*sh.Azimuth, -math.Pi*2, math.Pi*2) {
			return bizerr.Parameter("地形环境光束方位角无效")
		}
		if sh.Elevation != nil && !isFiniteBetween(*sh.Elevation, 0.05, 1.4) {
			return bizerr.Parameter("地形环境光束仰角无效")
		}
		if sh.Spread != nil && !isFiniteBetween(*sh.Spread, 0.1, 1.2) {
			return bizerr.Parameter("地形环境光束张角无效")
		}
		if !isValidOptionalRatio(sh.Intensity) {
			return bizerr.Parameter("地形环境光束强度无效")
		}
	}
	if len(env.BoundsHalfExtent) > 0 {
		if len(env.BoundsHalfExtent) != 2 || !isFiniteBetween(env.BoundsHalfExtent[0], 1, 10000) || !isFiniteBetween(env.BoundsHalfExtent[1], 1, 10000) {
			return bizerr.Parameter("地形环境包围范围无效")
		}
	}
	if len(env.BoundsHeightRange) > 0 {
		if len(env.BoundsHeightRange) != 2 ||
			!isFiniteBetween(env.BoundsHeightRange[0], -1000, 10000) ||
			!isFiniteBetween(env.BoundsHeightRange[1], -1000, 10000) ||
			env.BoundsHeightRange[0] >= env.BoundsHeightRange[1] {
			return bizerr.Parameter("地形环境高度范围无效")
		}
	}
	if env.MaxDistance != nil && !isFiniteBetween(*env.MaxDistance, 8, 10000) {
		return bizerr.Parameter("地形环境最大激活距离无效")
	}
	return nil
}

func validateTerrainPlatformGroundPigment(pigment *terrainPlatformGroundPigment) error {
	if pigment == nil {
		return nil
	}
	pigment.PigmentTexture = normalizeSurfaceMaterialID(pigment.PigmentTexture)
	pigment.BankStoneTexture = normalizeSurfaceMaterialID(pigment.BankStoneTexture)
	pigment.TargetMaterialId = normalizeSurfaceMaterialID(pigment.TargetMaterialId)
	if !validTerrainThemeAssetKey.MatchString(pigment.PigmentTexture) {
		return bizerr.Parameter("地形彩绘地表贴图标识无效")
	}
	if pigment.BankStoneTexture != "" && !validTerrainThemeAssetKey.MatchString(pigment.BankStoneTexture) {
		return bizerr.Parameter("地形岸石贴图标识无效")
	}
	if len(pigment.Extent) > 0 {
		if len(pigment.Extent) != 2 || !isFiniteBetween(pigment.Extent[0], 1, 10000) || !isFiniteBetween(pigment.Extent[1], 1, 10000) {
			return bizerr.Parameter("地形彩绘地表跨度无效")
		}
	}
	if pigment.TargetMaterialId != "" && !validTerrainThemeAssetKey.MatchString(pigment.TargetMaterialId) {
		return bizerr.Parameter("地形彩绘目标材质标识无效")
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
	if !validTerrainThemeID.MatchString(theme.Id) || theme.Id == "1000" {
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
	if err := validateTerrainPlatformGroundPigment(theme.GroundPigment); err != nil {
		return err
	}
	if theme.WaterwaysDataKey != "" && !validTerrainThemeAssetKey.MatchString(theme.WaterwaysDataKey) {
		return bizerr.Parameter("地形水道数据包标识无效")
	}
	if err := validateTerrainPlatformDefaultCamera(theme.DefaultCamera); err != nil {
		return err
	}
	return nil
}

// validateTerrainPlatformNpcPlacements 校验平台级全局 NPC 布置声明。
func validateTerrainPlatformNpcPlacements(items []terrainPlatformNpcPlacement) error {
	if len(items) > maxPlatformNpcPlacements {
		return bizerr.Parameter("地形平台NPC布置数量超过上限")
	}
	seen := make(map[string]struct{}, len(items))
	for _, npc := range items {
		if err := validateTerrainRecordId(npc.Id, seen); err != nil {
			return bizerr.Parameter("地形平台NPC标识无效或重复")
		}
		if !validGlobalAvatarKey.MatchString(npc.AppearanceId) {
			return bizerr.Parameter("地形平台NPC仅支持引用全局角色键 g:m:*")
		}
		if len(npc.DisplayName) > 192 || hasDisallowedControlOrBidi(npc.DisplayName) {
			return bizerr.Parameter("地形平台NPC名称无效")
		}
		if !validTerrainVector(npc.LocalPosition, false, 10000) {
			return bizerr.Parameter("地形平台NPC局部坐标无效")
		}
		if npc.Yaw != nil && !isFiniteBetween(*npc.Yaw, -math.Pi*4, math.Pi*4) {
			return bizerr.Parameter("地形平台NPC朝向无效")
		}
		if npc.Posture != "" && npc.Posture != "stand" && npc.Posture != "sit" {
			return bizerr.Parameter("地形平台NPC姿势无效")
		}
		if npc.Behavior != "" && !validNpcBehaviorKey.MatchString(npc.Behavior) {
			return bizerr.Parameter("地形平台NPC行为标识无效")
		}
		if len(npc.PatrolPath) > maxPlatformNpcPatrolPoints {
			return bizerr.Parameter("地形平台NPC巡游路径点数量超过上限")
		}
		for _, pt := range npc.PatrolPath {
			if !validTerrainVector(pt, false, 10000) {
				return bizerr.Parameter("地形平台NPC巡游路径点无效")
			}
		}
		if len(npc.SeatObjectId) > maxRecordIdLength || hasDisallowedControlOrBidi(npc.SeatObjectId) ||
			len(npc.PropObjectId) > maxRecordIdLength || hasDisallowedControlOrBidi(npc.PropObjectId) {
			return bizerr.Parameter("地形平台NPC挂点物件标识无效")
		}
		if len(npc.Params) > maxPlatformNpcParams {
			return bizerr.Parameter("地形平台NPC行为参数数量超过上限")
		}
		for key, val := range npc.Params {
			if !validTerrainThemeParamKey.MatchString(key) || math.IsNaN(val) || math.IsInf(val, 0) || math.Abs(val) > maxTransformComponent {
				return bizerr.Parameter("地形平台NPC行为参数无效")
			}
		}
	}
	return nil
}
