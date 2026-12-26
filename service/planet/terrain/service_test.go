package terrain

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/bizerr"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// 紧凑植株与普通物件使用同一身份引用，发布不能丢失编辑姿态或组合成员。
func TestUnifiedVegetationState(t *testing.T) {
	source := `{
	 "platforms":[{"id":"ground","kind":"platform","materialId":"grass","heightField":{"version":2,"enabled":false,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[]},"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[64,1,64]}}],
	 "objects":[{"id":"single","kind":"object","presetId":"mountain-pine","variantSeed":42,"transform":{"position":[1,0,0],"rotation":[0,0,0],"scale":[1,1,1]}}],
	 "assemblies":[{"id":"pair","kind":"assembly","name":"树组","memberIds":["single","pines#8"],"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}}],
	 "vegetationPatches":[{"id":"pines","kind":"vegetation-patch","presetId":"mountain-pine","categoryId":"trees","seed":7,"surface":{"kind":"terrain","platformId":"ground"},
	 "instances":[{"key":8,"kind":"terrain","localXZ":[0,0],"tangentRotation":0,"normalOffset":0,"scale":[1,1,1],"variantSeed":42,
	 "transform":{"position":[2,0,0],"rotation":[0,0.3,0],"scale":[1,1,1]},"platformId":null,"matrix":[1,0,0,0,0.3,1,0,0,0,0,1,0,2,0,0,1]}]}]}`
	normalized, err := validateState(json.RawMessage(source))
	if err != nil {
		t.Fatalf("validate mixed plants: %v", err)
	}
	var state terrainState
	if err := json.Unmarshal(normalized, &state); err != nil {
		t.Fatal(err)
	}
	instance := state.VegetationPatches[0].Instances[0]
	if instance.Key == nil || *instance.Key != 8 || instance.Transform == nil || instance.Transform.Position[0] != 2 ||
		len(instance.Matrix) != 16 || instance.Matrix[4] != 0.3 || string(instance.PlatformId) != "null" || len(state.Assemblies[0].MemberIds) != 2 {
		t.Fatalf("edited compact identity was changed: %s", normalized)
	}
	for name, invalid := range map[string]string{
		"negative key":      strings.Replace(source, `"key":8`, `"key":-1`, 1),
		"invalid affine":    strings.Replace(source, `0,2,0,0,1]`, `0,2,0,0,2]`, 1),
		"missing transform": strings.Replace(source, `"transform":{"position":[2,0,0],"rotation":[0,0.3,0],"scale":[1,1,1]},`, "", 1),
		"missing platform":  strings.Replace(source, `"platformId":null`, `"platformId":"missing"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := validateState(json.RawMessage(invalid)); err == nil {
				t.Fatal("invalid compact edit accepted")
			}
		})
	}
}

// 覆盖 JSON 压缩、非法输入和记录上限。
func TestValidateState(t *testing.T) {
	t.Run("preserves reference mountain parts and material", func(t *testing.T) {
		for _, presetID := range []string{"rock-jointed-pillar", "mountain-canopy", "mountain-pine", "mountain-tree"} {
			source := strings.ReplaceAll(`{"platforms":[],"objects":[{"id":"rock","kind":"object","presetId":"PRESET","variantSeed":10788,"transform":{"position":[1,2,3],"rotation":[0,0.3,0],"scale":[3,8,4]}}],"prefabs":[{"id":"mountain","kind":"prefab","name":"云栈秋山","parts":[{"presetId":"PRESET","variantSeed":10788,"transform":{"position":[1,2,3],"rotation":[0,0.3,0],"scale":[3,8,4]}}]}]}`, "PRESET", presetID)
			state, err := validateState(json.RawMessage(source))
			if err != nil {
				t.Fatalf("validate %s: %v", presetID, err)
			}
			if strings.Count(string(state), `"presetId":"`+presetID+`"`) != 2 {
				t.Fatalf("lost rock part: %s", state)
			}
			if presetID == "rock-jointed-pillar" {
				source = strings.ReplaceAll(source, `"variantSeed":10788`, `"materialId":"warm-rockscape","variantSeed":10788`)
				state, err = validateState(json.RawMessage(source))
				if err != nil || strings.Count(string(state), `"materialId":"warm-rockscape"`) != 2 {
					t.Fatalf("lost warm stone material: %s, %v", state, err)
				}
			}
		}
	})
	t.Run("compacts a valid state", func(t *testing.T) {
		state, err := validateState(json.RawMessage(`{
			"platforms": [{
				"id":"p1",
				"kind":"platform",
				"materialId":"grass",
				"transform":{
					"position":[0,6,0],
					"rotation":[0,0,0],
					"scale":[5,1,5]
				},
				"heightField": {
					"version":2,
					"enabled":true,
					"baseHeight":0.006,
					"cellSize":0.5,
					"samplesPerChunk":64,
					"heightUnit":0.005,
					"zeroCode":32768,
					"chunks":[{"x":0,"z":0,"encoding":"constant","code":32868}]
				}
			}],
			"objects": [{
				"id":"o1",
				"kind":"object",
				"platformId":"p1",
				"presetId":"box",
				"materialId":"marble",
				"variantSeed":42,
				"transform":{
					"position":[1,6,1],
					"rotation":[0,0.5,0],
					"scale":[1,1,1]
				}
			}]
		}`))
		if err != nil {
			t.Fatalf("validate state: %v", err)
		}
		if strings.Contains(string(state), "\n") {
			t.Fatalf("expected compact JSON, got %q", string(state))
		}
		if !strings.Contains(string(state), `"materialId":"marble"`) {
			t.Fatalf("expected shape material, got %q", string(state))
		}
		if !strings.Contains(string(state), `"platformId":"p1"`) {
			t.Fatalf("expected platform attachment, got %q", string(state))
		}
	})

	t.Run("accepts every existing flower preset", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[{
				"id":"flower-1",
				"kind":"object",
				"presetId":"trumpet-flower",
				"variantSeed":1,
				"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}
			}]
		}`))
		if err != nil {
			t.Fatalf("validate trumpet flower: %v", err)
		}
	})

	t.Run("rejects an unknown platform attachment", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[{
				"id":"o1",
				"kind":"object",
				"platformId":"missing-platform",
				"presetId":"rock",
				"variantSeed":1,
				"transform":{
					"position":[0,0,0],
					"rotation":[0,0,0],
					"scale":[1,1,1]
				}
			}]
		}`))
		if !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})

	t.Run("rejects malformed height chunks", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[]
			"heightField":{
				"version":2,
				"enabled":true,
				"baseHeight":4.7,
				"cellSize":0.5,
				"samplesPerChunk":64,
				"heightUnit":0.005,
				"zeroCode":32768,
				"chunks":[{"x":0,"z":0,"encoding":"delta-rle-v1","data":"AQ=="}]
			}
		}`))
		if !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})

	t.Run("accepts a complete compressed height chunk", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[{
				"id":"p1",
				"kind":"platform",
				"materialId":"grass",
				"transform":{"position":[0,6,0],"rotation":[0,0,0],"scale":[5,1,5]},
				"heightField":{
					"version":2,
					"enabled":true,
					"baseHeight":0.006,
					"cellSize":0.5,
					"samplesPerChunk":64,
					"heightUnit":0.005,
					"zeroCode":32768,
					"chunks":[{"x":0,"z":0,"encoding":"delta-rle-v1","data":"AcgB/x8A"}]
				}
				}],
				"objects":[]
			}`))
		if err != nil {
			t.Fatalf("validate compressed chunk: %v", err)
		}
	})

	t.Run("rejects legacy automatic flat height chunks", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[],
			"heightField":{
				"version":2,
				"enabled":true,
				"baseHeight":4.7,
				"cellSize":0.5,
				"samplesPerChunk":64,
				"heightUnit":0.005,
				"zeroCode":32768,
				"chunks":[{"x":0,"z":0,"encoding":"constant","code":32768}]
			}
		}`))
		if !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})

	t.Run("accepts textures on independent object presets", func(t *testing.T) {
		state, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[{
				"id":"o1",
				"kind":"object",
				"presetId":"tulip-patch",
				"materialId":"marble",
				"variantSeed":1,
				"transform":{
					"position":[0,0,0],
					"rotation":[0,0,0],
					"scale":[1,1,1]
				}
			}]
		}`))
		if err != nil {
			t.Fatalf("validate independent object texture: %v", err)
		}
		if !strings.Contains(string(state), `"materialId":"marble"`) {
			t.Fatalf("expected object texture to persist, got %s", state)
		}
	})

	t.Run("accepts textures on basic shapes and the standalone arch", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[
				{"id":"shape","kind":"object","presetId":"frustum","materialId":"wood","variantSeed":1,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}},
				{"id":"detail","kind":"object","presetId":"arch","materialId":"steel","variantSeed":2,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}}
			]
		}`))
		if err != nil {
			t.Fatalf("validate detailed presets: %v", err)
		}
	})

	t.Run("rejects unknown presets", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[{
				"id":"o1",
				"kind":"object",
				"presetId":"scripted-model",
				"variantSeed":1,
				"transform":{
					"position":[0,0,0],
					"rotation":[0,0,0],
					"scale":[1,1,1]
				}
			}]
		}`))
		if !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})

	t.Run("rejects duplicate ids", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[{
				"id":"same",
				"kind":"platform",
				"materialId":"grass",
				"transform":{
					"position":[0,0,0],
					"rotation":[0,0,0],
					"scale":[1,1,1]
				}
			}],
			"objects":[{
				"id":"same",
				"kind":"object",
				"presetId":"rock",
				"variantSeed":1,
				"transform":{
					"position":[0,0,0],
					"rotation":[0,0,0],
					"scale":[1,1,1]
				}
			}]
		}`))
		if !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})

	t.Run("rejects degenerate transforms", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[{
				"id":"o1",
				"kind":"object",
				"presetId":"rock",
				"variantSeed":1,
				"transform":{
					"position":[0,0,0],
					"rotation":[0,0,0],
					"scale":[1,0,1]
				}
			}]
		}`))
		if !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})

	t.Run("rejects non-object state", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`[]`))
		if !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})

	t.Run("rejects too many platforms", func(t *testing.T) {
		platforms := make([]map[string]string, maxPlatforms+1)
		for index := range platforms {
			platforms[index] = map[string]string{"id": "p"}
		}
		raw, err := json.Marshal(map[string]interface{}{
			"platforms": platforms,
			"objects":   []interface{}{},
		})
		if err != nil {
			t.Fatalf("marshal state: %v", err)
		}
		_, err = validateState(raw)
		if !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})

	t.Run("accepts assemblies and prefabs", func(t *testing.T) {
		state, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[
				{"id":"a","kind":"object","presetId":"box","variantSeed":1,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}},
				{"id":"b","kind":"object","presetId":"cylinder","variantSeed":2,"transform":{"position":[1,0,0],"rotation":[0,0,0],"scale":[1,1,1]}}
			],
			"assemblies":[{"id":"assembly-1","kind":"assembly","name":"凉亭","transform":{"position":[0.5,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"memberIds":["a","b"]}],
			"prefabs":[{"id":"prefab-1","kind":"prefab","name":"凉亭","parts":[{"presetId":"frustum","materialId":"jade","variantSeed":1,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}}]}]
		}`))
		if err != nil {
			t.Fatalf("validate assembly state: %v", err)
		}
		if !strings.Contains(string(state), `"assemblies":[`) || !strings.Contains(string(state), `"prefabs":[`) {
			t.Fatalf("expected v5 collections, got %s", state)
		}
	})

	t.Run("rejects material fields on assemblies", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[
				{"id":"a","kind":"object","presetId":"box","variantSeed":1,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}},
				{"id":"b","kind":"object","presetId":"arch","variantSeed":2,"transform":{"position":[1,0,0],"rotation":[0,0,0],"scale":[1,1,1]}}
			],
			"assemblies":[{"id":"assembly-1","kind":"assembly","name":"组合","materialId":"jade","transform":{"position":[0.5,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"memberIds":["a","b"]}]
		}`))
		if !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected assembly material rejection, got %v", err)
		}
	})

	t.Run("rejects an object in multiple assemblies", func(t *testing.T) {
		_, err := validateState(json.RawMessage(`{
			"platforms":[],
			"objects":[
				{"id":"a","kind":"object","presetId":"box","variantSeed":1,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}},
				{"id":"b","kind":"object","presetId":"box","variantSeed":2,"transform":{"position":[1,0,0],"rotation":[0,0,0],"scale":[1,1,1]}},
				{"id":"c","kind":"object","presetId":"box","variantSeed":3,"transform":{"position":[2,0,0],"rotation":[0,0,0],"scale":[1,1,1]}}
			],
			"assemblies":[
				{"id":"assembly-1","kind":"assembly","name":"一","transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"memberIds":["a","b"]},
				{"id":"assembly-2","kind":"assembly","name":"二","transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"memberIds":["b","c"]}
			],
			"prefabs":[]
		}`))
		if !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})
}

// 围栏配置必须同时命中模型和纹理白名单。
func TestValidateFence(t *testing.T) {
	for _, material := range []string{"brick", "rockscape", "grass"} {
		if err := validateFence(&terrainFence{ModelId: "brick-curb", MaterialId: material}); err != nil {
			t.Fatalf("validate fence %s: %v", material, err)
		}
	}
	for name, fence := range map[string]*terrainFence{
		"model":    {ModelId: "scripted", MaterialId: "brick"},
		"material": {ModelId: "brick-wall", MaterialId: "plastic"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateFence(fence); !bizerr.IsKind(err, bizerr.KindParameter) {
				t.Fatalf("expected parameter error, got %v", err)
			}
		})
	}
}

// 植被发布必须同时校验宿主、分类归属、精确锚点和固定容量遮罩。
func TestValidateVegetationState(t *testing.T) {
	valid := json.RawMessage(`{
		"platforms":[],
		"objects":[{
			"id":"host-1","kind":"object","presetId":"box","variantSeed":1,
			"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}
		}],
		"assemblies":[],"prefabs":[],
		"vegetationPatches":[{
			"id":"patch-1","kind":"vegetation-patch","presetId":"moss-patch",
			"categoryId":"moss-accent","seed":7,
			"surface":{"kind":"object","hostObjectId":"host-1"},
			"instances":[{
				"kind":"mesh","triangleIndex":0,"barycentric":[0.2,0.3,0.5],
				"fallbackLocalPoint":[0.5,0,0],"tangentRotation":0.4,
				"normalOffset":0.01,"scale":[0.8,0.8,0.8],"variantSeed":9
			}]
		}],
		"vegetationCoverageLayers":[{
			"id":"coverage-1","kind":"vegetation-coverage","categoryId":"moss-coverage",
			"surface":{"kind":"object","hostObjectId":"host-1"},"seed":11,
			"projection":"local-triplanar","tiles":[{
				"projectionAxis":"xz","tileX":0,"tileY":0,"resolution":128,
				"encoding":"predict-rle-base64","data":"gIAE/w=="
			}]
		}]
	}`)
	if _, err := validateState(valid); err != nil {
		t.Fatalf("validate vegetation state: %v", err)
	}

	t.Run("preserves mesh coverage facing", func(t *testing.T) {
		withFacing := strings.Replace(string(valid), `"projectionAxis":"xz"`, `"projectionAxis":"xz","projectionFacing":-1`, 1)
		normalized, err := validateState(json.RawMessage(withFacing))
		if err != nil {
			t.Fatalf("validate mesh coverage facing: %v", err)
		}
		if !strings.Contains(string(normalized), `"projectionFacing":-1`) {
			t.Fatal("mesh coverage facing was lost during save")
		}
	})

	t.Run("validates facing and tile identity for scene and prefab coverage", func(t *testing.T) {
		var source terrainState
		if err := json.Unmarshal(valid, &source); err != nil {
			t.Fatal(err)
		}
		positive, negative, invalid := 1, -1, 0
		for _, test := range []struct {
			name      string
			facings   []*int
			wantError bool
		}{
			{"opposite sides", []*int{&positive, &negative}, false},
			{"legacy positive side", []*int{nil}, false},
			{"duplicate side", []*int{&negative, &negative}, true},
			{"implicit and explicit positive side", []*int{nil, &positive}, true},
			{"invalid facing", []*int{&invalid}, true},
		} {
			t.Run(test.name, func(t *testing.T) {
				layer := source.VegetationCoverageLayers[0]
				tile := layer.Tiles[0]
				layer.Tiles = nil
				for _, facing := range test.facings {
					tile.ProjectionFacing = facing
					layer.Tiles = append(layer.Tiles, tile)
				}
				for _, prefab := range []bool{false, true} {
					state := source
					state.VegetationCoverageLayers = []terrainVegetationCoverageLayer{layer}
					if prefab {
						state.VegetationCoverageLayers = nil
						state.Prefabs = []terrainPrefab{{
							Id: "prefab-1", Kind: "prefab", Name: "双面覆盖",
							Parts: []terrainPrefabPart{{PresetId: "box", Transform: source.Objects[0].Transform}},
							VegetationCoverageLayers: []terrainPrefabVegetationCoverage{{
								SurfaceHostPartIndex: 0, CategoryId: layer.CategoryId, Seed: layer.Seed, Tiles: layer.Tiles,
							}},
						}}
					}
					data, err := json.Marshal(state)
					if err != nil {
						t.Fatal(err)
					}
					_, err = validateState(data)
					if (err != nil) != test.wantError || (err != nil && !bizerr.IsKind(err, bizerr.KindParameter)) {
						t.Fatalf("prefab=%t, wantError=%t, got %v", prefab, test.wantError, err)
					}
				}
			})
		}
	})

	t.Run("accepts current brush plants and surface coverage", func(t *testing.T) {
		for category, presets := range map[string][]string{
			"grass":   {"meadow-grass", "blue-fescue", "fountain-grass"},
			"herbs":   {"wood-sorrel"},
			"flowers": {"bluebell", "red-campion", "buttercup", "wood-anemone"},
		} {
			for _, preset := range presets {
				state := strings.ReplaceAll(string(valid), `"presetId":"moss-patch"`, `"presetId":"`+preset+`"`)
				state = strings.ReplaceAll(state, `"categoryId":"moss-accent"`, `"categoryId":"`+category+`"`)
				if _, err := validateState(json.RawMessage(state)); err != nil {
					t.Fatalf("validate %s brush: %v", preset, err)
				}
				if _, exists := terrainObjectPresetIds[preset]; !exists {
					t.Fatalf("%s cannot be saved as an object", preset)
				}
				if _, exists := terrainPlantPresetIds[preset]; !exists {
					t.Fatalf("%s must not host surface attachments", preset)
				}
			}
		}
		for _, category := range []string{"mud-coverage", "sand-coverage"} {
			state := strings.ReplaceAll(string(valid), `"categoryId":"moss-coverage"`, `"categoryId":"`+category+`"`)
			if _, err := validateState(json.RawMessage(state)); err != nil {
				t.Fatalf("validate %s: %v", category, err)
			}
		}
	})

	t.Run("reports unknown fields", func(t *testing.T) {
		invalid := strings.Replace(string(valid), `"projectionAxis":"xz"`, `"projectionAxis":"xz","unknownField":1`, 1)
		_, err := validateState(json.RawMessage(invalid))
		if !bizerr.IsKind(err, bizerr.KindParameter) || !strings.Contains(err.Error(), `unknown field "unknownField"`) {
			t.Fatalf("expected unknown field detail, got %v", err)
		}
	})

	t.Run("rejects category preset mismatch", func(t *testing.T) {
		invalid := strings.Replace(string(valid), `"categoryId":"moss-accent"`, `"categoryId":"flowers"`, 1)
		if _, err := validateState(json.RawMessage(invalid)); !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})

	t.Run("rejects coverage decode length mismatch", func(t *testing.T) {
		invalid := strings.Replace(string(valid), `"data":"gIAE/w=="`, `"data":"Af8="`, 1)
		if _, err := validateState(json.RawMessage(invalid)); !bizerr.IsKind(err, bizerr.KindParameter) {
			t.Fatalf("expected parameter error, got %v", err)
		}
	})
}

// 确保历史文档公开读取时升级为平台自带高度场的结构。
func TestMapLegacyDocument(t *testing.T) {
	response := mapDocument(terrain_domain.Document{
		SchemaVersion: 1,
		Revision:      7,
		StateJson:     `{"platforms":[],"objects":[]}`,
		ContentHash:   strings.Repeat("0", 64),
	})
	if response.SchemaVersion != currentSchemaVersion {
		t.Fatalf("expected schema %d, got %d", currentSchemaVersion, response.SchemaVersion)
	}
	if string(response.State) != `{"assemblies":[],"objects":[],"platforms":[],"prefabs":[],"vegetationCoverageLayers":[],"vegetationPatches":[]}` {
		t.Fatalf("expected clean migrated state, got %s", response.State)
	}
	if response.ContentHash == strings.Repeat("0", 64) {
		t.Fatal("expected migrated state hash")
	}
}

// schema 7 的落叶数据在服务端无需改写字段，只升级信封版本供客户端执行语义迁移。
func TestMapLeafDistributionDocument(t *testing.T) {
	response := mapDocument(terrain_domain.Document{
		SchemaVersion: 7,
		Revision:      10,
		StateJson:     `{"platforms":[],"objects":[],"assemblies":[],"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]}`,
		ContentHash:   strings.Repeat("0", 64),
	})
	if response.SchemaVersion != currentSchemaVersion {
		t.Fatalf("expected schema %d, got %d", currentSchemaVersion, response.SchemaVersion)
	}
	if response.ContentHash == strings.Repeat("0", 64) {
		t.Fatal("expected upgraded state hash")
	}
}

// 确保阶段三初版自动高度场读取时被整体清理。
func TestMapAutomaticHeightFieldDocument(t *testing.T) {
	response := mapDocument(terrain_domain.Document{
		SchemaVersion: 2,
		Revision:      8,
		StateJson: `{
			"platforms":[],
			"objects":[],
			"heightField":{
				"version":1,
				"enabled":true,
				"baseHeight":4.7,
				"cellSize":0.5,
				"samplesPerChunk":64,
				"heightUnit":0.005,
				"zeroCode":32768,
				"chunks":[{"x":0,"z":0,"encoding":"constant","code":32868}]
			}
		}`,
		ContentHash: strings.Repeat("0", 64),
	})
	if string(response.State) != `{"assemblies":[],"objects":[],"platforms":[],"prefabs":[],"vegetationCoverageLayers":[],"vegetationPatches":[]}` {
		t.Fatalf("expected removed unowned height field, got %s", response.State)
	}
	if response.ContentHash == strings.Repeat("0", 64) {
		t.Fatal("expected cleaned state hash")
	}
}

// schema 3 已经属于平台的高度场在增加围栏字段时必须完整保留。
func TestMapHeightFieldDocumentToFenceSchema(t *testing.T) {
	response := mapDocument(terrain_domain.Document{
		SchemaVersion: 3,
		Revision:      9,
		StateJson:     `{"platforms":[{"id":"p1","kind":"platform","materialId":"grass","transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]},"heightField":{"version":2,"enabled":true,"baseHeight":0.006,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[{"x":0,"z":0,"encoding":"constant","code":32868}]}}],"objects":[]}`,
		ContentHash:   strings.Repeat("0", 64),
	})
	if response.SchemaVersion != currentSchemaVersion {
		t.Fatalf("expected schema %d, got %d", currentSchemaVersion, response.SchemaVersion)
	}
	if !strings.Contains(string(response.State), `"code":32868`) {
		t.Fatalf("expected preserved height field, got %s", response.State)
	}
	if response.ContentHash == strings.Repeat("0", 64) {
		t.Fatal("expected migrated state hash")
	}
}

// 发布复用的展开结果必须与以后从数据库重新读出的地形相同，不能把 objects 置空的存储版当作响应。
func TestTerrainPublicationMatchesReadback(t *testing.T) {
	const source = `{"platforms":[],"objects":[{"id":"box1","kind":"object","presetId":"box","variantSeed":1,
		"transform":{"position":[1,2,3],"rotation":[0,0,0],"scale":[1,1,1]}}]}`
	for _, packed := range []bool{false, true} {
		state, _, err := decodeSubmittedTerrainState(json.RawMessage(source))
		if err != nil {
			t.Fatal(err)
		}
		stored, expanded, err := prepareTerrainPublication(&state, packed)
		if err != nil {
			t.Fatal(err)
		}
		row := terrain_domain.Document{SchemaVersion: currentSchemaVersion, ContentHash: "stored", StateJson: string(stored)}
		saved, err := publishedTerrainResponse(row, expanded, packed)
		if err != nil {
			t.Fatal(err)
		}
		reloaded, err := ResponseWithObjects(mapDocument(row))
		if err != nil {
			t.Fatal(err)
		}
		var expected, actual terrainState
		if err := json.Unmarshal(reloaded.State, &expected); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(saved.State, &actual); err != nil {
			t.Fatal(err)
		}
		if len(actual.Objects) != 1 || !reflect.DeepEqual(actual, expected) || saved.ContentHash != reloaded.ContentHash {
			t.Fatalf("发布结果与重新读取不一致，压缩模式 %v", packed)
		}
	}
}

// 在不连接数据库的情况下验证锁查询只取元数据，写入仍携带完整地形，日志不展开大参数。
func TestTerrainPublicationQueries(t *testing.T) {
	db, err := gorm.Open(mysql.New(mysql.Config{SkipInitializeWithVersion: true}), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true, SkipDefaultTransaction: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	var row terrain_domain.Document
	read := lockTerrainMetadata(db, 1001, &row)
	if read.Error != nil {
		t.Fatal(read.Error)
	}
	query := read.Statement.SQL.String()
	if strings.Contains(query, "state_json") || !strings.Contains(query, "content_hash") ||
		!strings.Contains(query, "revision") || !strings.Contains(query, "created_at") || !strings.Contains(query, "FOR UPDATE") {
		t.Fatalf("地形加锁查询不正确 %s", query)
	}
	row.PlanetId, row.StateJson = 1001, `{"platforms":[],"objects":[]}`
	log := terrainWriteLogger{db.Logger}
	write := db.Session(&gorm.Session{Logger: log}).Save(&row)
	if write.Error != nil {
		t.Fatal(write.Error)
	}
	sql, args := log.ParamsFilter(context.Background(), write.Statement.SQL.String(), write.Statement.Vars...)
	if !strings.Contains(sql, "state_json") || len(args) != 0 || len(write.Statement.Vars) == 0 {
		t.Fatalf("地形写入或日志过滤异常 %s", sql)
	}
}

func TestRetiredBuildingFieldScan(t *testing.T) {
	for _, value := range []string{
		`{"objects":[{"presetId":"box"},{"presetId": "wall-window"}]}`,
		`{"name":"白墙赤瓦小屋 · 新"}`,
		`{"presetId":"fairytale-ridges"}`,
	} {
		if !hasRetiredBuildingData(json.RawMessage(value)) {
			t.Fatalf("未检测出历史预设 %s", value)
		}
	}
	if hasRetiredBuildingData(json.RawMessage(`{"name":"wall-window","presetId":"wall-window-new"}`)) {
		t.Fatal("无关名称或预设前缀不应触发迁移")
	}
}

// 确保地形发布只级联本次删除的平台，不影响仍存在的平台。
func TestFindRemovedPlatformIds(t *testing.T) {
	removed, err := findRemovedPlatformIds(
		json.RawMessage(`{"platforms":[{"id":"p1"},{"id":"p2"}],"objects":[]}`),
		[]terrainPlatform{{Id: "p2"}, {Id: "p3"}},
	)
	if err != nil {
		t.Fatalf("find removed platforms: %v", err)
	}
	if len(removed) != 1 {
		t.Fatalf("expected one removed platform, got %v", removed)
	}
	if _, exists := removed["p1"]; !exists {
		t.Fatalf("expected p1 to be removed, got %v", removed)
	}
}

// 发布态迁移移除整栋旧建筑与闲置构件，混合预制体仍能保存。
func TestMapRetiredBuildingDocument(t *testing.T) {
	transform := `{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}`
	state := `{"platforms":[],"objects":[
		{"id":"old-door","kind":"object","presetId":"house-door","interaction":{"hingeAngle":0.8},"variantSeed":1,"transform":` + transform + `},
		{"id":"old-roof","kind":"object","presetId":"house-roof","variantSeed":1,"transform":` + transform + `},
		{"id":"old-base","kind":"object","presetId":"box","variantSeed":1,"transform":` + transform + `},
		{"id":"old-groves","kind":"object","presetId":"fairytale-bank-groves","variantSeed":1,"transform":` + transform + `},
		{"id":"old-stream","kind":"object","presetId":"fairytale-stream","variantSeed":1,"transform":` + transform + `},
		{"id":"arch","kind":"object","presetId":"arch","variantSeed":1,"transform":` + transform + `},
		{"id":"cypress","kind":"object","presetId":"cypress","variantSeed":1,"transform":` + transform + `,
			"surfaceAttachment":{"kind":"simple","hostObjectId":"old-base","localTransform":` + transform + `}}
	],"assemblies":[
		{"id":"old-house","kind":"assembly","name":"模块房屋","memberIds":["old-roof","old-base"],"transform":` + transform + `},
		{"id":"custom","kind":"assembly","name":"模块房屋","memberIds":["arch","old-groves","cypress","old-stream"],"transform":` + transform + `}
	],"prefabs":[{"id":"mixed","kind":"prefab","name":"自建围廊","parts":[
		{"presetId":"pavilion-column","variantSeed":1,"transform":` + transform + `},
		{"presetId":"fairytale-stream","variantSeed":1,"transform":` + transform + `},
		{"presetId":"arch","variantSeed":1,"transform":` + transform + `},
		{"presetId":"cypress","variantSeed":1,"transform":` + transform + `,"surfaceHostPartIndex":2,"surfaceLocalTransform":` + transform + `}
	]}]}`
	response := mapDocument(terrain_domain.Document{
		SchemaVersion: currentSchemaVersion, Revision: 7, ContentHash: "old", StateJson: state,
	})
	if response.ContentHash == "old" || response.Revision != 7 {
		t.Fatalf("迁移摘要或修订号错误：%+v", response)
	}
	normalized, err := validateState(response.State)
	if err != nil {
		t.Fatal(err)
	}
	var migrated terrainState
	if err := json.Unmarshal(normalized, &migrated); err != nil {
		t.Fatal(err)
	}
	if len(migrated.Objects) != 2 || migrated.Objects[0].PresetId != "arch" ||
		migrated.Objects[1].SurfaceAttachment != nil ||
		len(migrated.Assemblies) != 1 || migrated.Assemblies[0].Id != "custom" ||
		len(migrated.Prefabs) != 1 || len(migrated.Prefabs[0].Parts) != 2 ||
		migrated.Prefabs[0].Parts[1].SurfaceHostPartIndex == nil ||
		*migrated.Prefabs[0].Parts[1].SurfaceHostPartIndex != 0 {
		t.Fatalf("撤销旧部件后保留的记录不正确：%s", normalized)
	}
	if _, changed := migrateRetiredTerrainBuildings(response.State); changed {
		t.Fatal("重复读取触发了迁移")
	}
	packed, err := packValidatedTerrainObjects(json.RawMessage(state))
	if err != nil {
		t.Fatal(err)
	}
	packedResponse, err := ResponseWithObjects(mapDocument(terrain_domain.Document{
		SchemaVersion: currentSchemaVersion, Revision: 7, ContentHash: "old", StateJson: string(packed),
	}))
	if err != nil {
		t.Fatal(err)
	}
	packedState, err := validateState(packedResponse.State)
	if err != nil || string(packedState) != string(normalized) {
		t.Fatalf("展开后的迁移结果有差异：%s (%v)", packedState, err)
	}
}

// 旧档升级后仍可通过严格解码，跨端合并不会用旧客户端缺失的字段清掉安装版本。
func TestTerrainInteriorRevision(t *testing.T) {
	const source = `{
		"platforms":[],
		"objects":[
			{"id":"a","kind":"object","presetId":"mountain-pine","variantSeed":42,"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}},
			{"id":"b","kind":"object","presetId":"mountain-pine","variantSeed":43,"transform":{"position":[1,0,0],"rotation":[0,0,0],"scale":[1,1,1]}}
		],
		"assemblies":[{"id":"clock","kind":"assembly","name":"齿轮钟楼","memberIds":["a","b"],
			"interiorRevision":{"bundleHash":"adb36ed104a1110b","fixtureHash":"25cadcc5f10b697e980a5ec0c738b4a0"},
			"transform":{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}}]
	}`
	saved, err := validateState(json.RawMessage(source))
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := decodeStoredTerrainState(saved)
	if err != nil {
		t.Fatal(err)
	}
	group := loaded.Assemblies[0]
	want := terrainInteriorRevision{BundleHash: "adb36ed104a1110b", FixtureHash: "25cadcc5f10b697e980a5ec0c738b4a0"}
	if group.InteriorRevision == nil || *group.InteriorRevision != want {
		t.Fatalf("室内版本未保留: %+v", group.InteriorRevision)
	}
	legacy := group
	legacy.InteriorRevision = nil
	legacy.Name = "我的钟楼"
	merged := mergeTerrainAssembly(group, group, legacy)
	if merged.Name != legacy.Name || merged.InteriorRevision == nil || *merged.InteriorRevision != want {
		t.Fatalf("合并丢失版本或用户编辑: %+v", merged)
	}
	for _, field := range []string{want.BundleHash, want.FixtureHash} {
		if _, err := validateState(json.RawMessage(strings.Replace(source, field, "bad", 1))); err == nil {
			t.Fatalf("接受了无效的室内版本字段 %s", field)
		}
	}
}
