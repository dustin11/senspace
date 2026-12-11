package terrain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateSurfaceBlendAndEnvironmentDesertOasis(t *testing.T) {
	desertState := `{
		"platforms": [{
			"id": "desert-plat",
			"kind": "platform",
			"materialId": "sand",
			"theme": {
				"id": "desert-oasis",
				"environment": {
					"skyZenith": "#2f7ac7",
					"skyHorizon": "#f5d7a3",
					"sunHaze": "#ffe7b5",
					"sunHazeStrength": 0.42,
					"sunAzimuth": 0.85,
					"fogColor": "#ebd1a7",
					"fogDensity": 0.008,
					"cloudDensity": 0.15
				},
				"defaultCamera": {
					"eye": [0, 26, 46],
					"target": [0, 2, 0],
					"duration": 750
				}
			},
			"surfaceBlend": {
				"base": "sand",
				"steep": { "materialId": "warm-rockscape", "slopeRange": [0.22, 0.52], "strata": 0.65, "strength": 0.95 },
				"highland": { "materialId": "loess", "range": [8.0, 16.0], "strength": 0.5 },
				"lowland": { "materialId": "yellow-stone", "range": [-2.0, 1.4], "strength": 0.75 },
				"waterEdge": { "materialId": "grass", "bandWidth": 6.5, "maxHeightAboveWater": 1.4, "strength": 0.9 },
				"shadeTint": { "sun": "#f2cf94", "shadow": "#b8764a", "strength": 0.35 },
				"windRipple": { "direction": 0.45, "wavelength": 1.4, "strength": 0.4 },
				"sparkle": { "density": 32, "strength": 0.3 }
			},
			"transform": { "position": [0, 0, 0], "rotation": [0, 0, 0], "scale": [64, 1, 64] },
			"heightField": {
				"version": 2,
				"enabled": true,
				"baseHeight": 0.006,
				"cellSize": 0.5,
				"samplesPerChunk": 64,
				"heightUnit": 0.005,
				"zeroCode": 32768,
				"chunks": [{ "x": 0, "z": 0, "encoding": "constant", "code": 32800 }]
			}
		}],
		"objects": [],
		"assemblies": [],
		"prefabs": [],
		"vegetationPatches": [],
		"vegetationCoverageLayers": []
	}`

	normalized, err := validateState(json.RawMessage(desertState))
	if err != nil {
		t.Fatalf("desert oasis surfaceBlend + environment should be valid: %v", err)
	}
	for _, token := range []string{`"surfaceBlend"`, `"warm-rockscape"`, `"yellow-stone"`, `"windRipple"`, `"sparkle"`, `"skyHorizon":"#f5d7a3"`, `"defaultCamera"`} {
		if !strings.Contains(string(normalized), token) {
			t.Fatalf("expected %s preserved in normalized state: %s", token, normalized)
		}
	}

	// 已更名的黄石材质应在旧存档读入时映射到规范 ID。
	legacyState := strings.Replace(desertState, `"yellow-stone"`, `"yellow-pebble"`, 1)
	migrated, err := validateState(json.RawMessage(legacyState))
	if err != nil {
		t.Fatalf("legacy material aliases should normalize cleanly: %v", err)
	}
	if !strings.Contains(string(migrated), `"yellow-stone"`) || strings.Contains(string(migrated), `"yellow-pebble"`) {
		t.Fatalf("expected legacy yellow-pebble rewritten to yellow-stone: %s", migrated)
	}

	invalidCases := map[string]string{
		"bad steep material":  strings.Replace(desertState, `"warm-rockscape"`, `"not-a-material"`, 1),
		"inverted slopeRange": strings.Replace(desertState, `[0.22, 0.52]`, `[0.6, 0.2]`, 1),
		"inverted heightBand": strings.Replace(desertState, `[-2.0, 1.4]`, `[5.0, 1.4]`, 1),
		"bad shade hex":       strings.Replace(desertState, `"#f2cf94"`, `"gold"`, 1),
		"bad ripple wave":     strings.Replace(desertState, `"wavelength": 1.4`, `"wavelength": 0.01`, 1),
		"bad sparkle density": strings.Replace(desertState, `"density": 32`, `"density": 500`, 1),
		"bad fog density":     strings.Replace(desertState, `"fogDensity": 0.008`, `"fogDensity": 0.9`, 1),
		"bad camera duration": strings.Replace(desertState, `"duration": 750`, `"duration": 99999`, 1),
	}
	for name, body := range invalidCases {
		t.Run(name, func(t *testing.T) {
			if _, err := validateState(json.RawMessage(body)); err == nil {
				t.Fatalf("expected validation error for %s", name)
			}
		})
	}
}
