package terrain

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/setting"
	"senspace/service/planet/snapshot"
)

// buildAssetTestGLB 构造最小合法 glTF 2.0 二进制 GLB（可自定义 JSON 文档）。
func buildAssetTestGLB(t *testing.T, doc interface{}) []byte {
	t.Helper()
	jsonBytes, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal gltf json: %v", err)
	}
	for len(jsonBytes)%4 != 0 {
		jsonBytes = append(jsonBytes, ' ')
	}
	binBytes := make([]byte, 36) // 3 vertices * 3 float32
	totalLen := 12 + 8 + len(jsonBytes) + 8 + len(binBytes)
	out := make([]byte, totalLen)
	binary.LittleEndian.PutUint32(out[0:4], glbMagic)
	binary.LittleEndian.PutUint32(out[4:8], glbVersion2)
	binary.LittleEndian.PutUint32(out[8:12], uint32(totalLen))
	binary.LittleEndian.PutUint32(out[12:16], uint32(len(jsonBytes)))
	binary.LittleEndian.PutUint32(out[16:20], glbChunkJSON)
	copy(out[20:20+len(jsonBytes)], jsonBytes)
	binOff := 20 + len(jsonBytes)
	binary.LittleEndian.PutUint32(out[binOff:binOff+4], uint32(len(binBytes)))
	binary.LittleEndian.PutUint32(out[binOff+4:binOff+8], glbChunkBIN)
	copy(out[binOff+8:], binBytes)
	return out
}

func buildTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.RGBA{R: 210, G: 170, B: 110, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestValidateGLBAsset_ValidAndSecurityBudgets(t *testing.T) {
	validDoc := map[string]interface{}{
		"asset":          map[string]interface{}{"version": "2.0"},
		"extensionsUsed": []string{"EXT_meshopt_compression"},
		"buffers":        []map[string]interface{}{{"byteLength": 36}},
		"accessors": []map[string]interface{}{
			{
				"count": 3,
				"type":  "VEC3",
				"min":   []float64{-1.5, 0.2, -2.0},
				"max":   []float64{1.5, 4.2, 2.0},
			},
		},
		"meshes": []map[string]interface{}{
			{
				"primitives": []map[string]interface{}{
					{
						"attributes": map[string]int{"POSITION": 0},
					},
				},
			},
		},
	}
	insp, err := ValidateGLBAsset(buildAssetTestGLB(t, validDoc), true)
	if err != nil {
		t.Fatalf("expected valid GLB, got err: %v", err)
	}
	if insp.VertexCount != 3 || insp.TriangleCount != 1 {
		t.Fatalf("unexpected mesh stats: %+v", insp)
	}
	if !insp.HasBounds || insp.Bounds[1] != 0 || insp.Bounds[4] != 4 {
		t.Fatalf("expected grounded bounds height=4, got %+v", insp.Bounds)
	}
	if !insp.Collision.SupportSurface || insp.Collision.Size != [3]float64{3, 4, 4} {
		t.Fatalf("unexpected collision descriptor: %+v", insp.Collision)
	}

	t.Run("rejects external buffer URI", func(t *testing.T) {
		bad := map[string]interface{}{
			"asset":     map[string]interface{}{"version": "2.0"},
			"buffers":   []map[string]interface{}{{"byteLength": 36, "uri": "https://evil.example/a.bin"}},
			"accessors": []map[string]interface{}{{"count": 3, "type": "VEC3"}},
			"meshes":    []map[string]interface{}{{"primitives": []map[string]interface{}{{"attributes": map[string]int{"POSITION": 0}}}}},
		}
		if _, err := ValidateGLBAsset(buildAssetTestGLB(t, bad), false); err == nil {
			t.Fatalf("expected error for external buffer URI")
		}
	})

	t.Run("rejects unknown extension", func(t *testing.T) {
		bad := map[string]interface{}{
			"asset":          map[string]interface{}{"version": "2.0"},
			"extensionsUsed": []string{"CUSTOM_script_eval"},
			"accessors":      []map[string]interface{}{{"count": 3, "type": "VEC3"}},
			"meshes":         []map[string]interface{}{{"primitives": []map[string]interface{}{{"attributes": map[string]int{"POSITION": 0}}}}},
		}
		if _, err := ValidateGLBAsset(buildAssetTestGLB(t, bad), false); err == nil {
			t.Fatalf("expected error for unknown extension")
		}
	})

	t.Run("rejects over-budget triangles", func(t *testing.T) {
		bad := map[string]interface{}{
			"asset": map[string]interface{}{"version": "2.0"},
			"accessors": []map[string]interface{}{
				{"count": 1000, "type": "VEC3"},
				{"count": (maxGLBTriangles + 1) * 3, "type": "SCALAR"},
			},
			"meshes": []map[string]interface{}{
				{"primitives": []map[string]interface{}{{"attributes": map[string]int{"POSITION": 0}, "indices": 1}}},
			},
		}
		if _, err := ValidateGLBAsset(buildAssetTestGLB(t, bad), false); err == nil {
			t.Fatalf("expected error for over-budget triangles")
		}
	})
}

func TestValidateTextureAsset_PNGAndKTX2(t *testing.T) {
	pngRaw := buildTestPNG(t, 64, 128)
	insp, err := ValidateTextureAsset(pngRaw)
	if err != nil {
		t.Fatalf("expected valid PNG, got %v", err)
	}
	if insp.Format != "png" || insp.MimeType != "image/png" || insp.Width != 64 || insp.Height != 128 {
		t.Fatalf("unexpected PNG inspection: %+v", insp)
	}

	// KTX2 header magic + 256x256
	ktxRaw := make([]byte, 64)
	copy(ktxRaw[0:12], ktx2Magic)
	binary.LittleEndian.PutUint32(ktxRaw[20:24], 256)
	binary.LittleEndian.PutUint32(ktxRaw[24:28], 256)
	ktxInsp, err := ValidateTextureAsset(ktxRaw)
	if err != nil {
		t.Fatalf("expected valid KTX2, got %v", err)
	}
	if ktxInsp.Format != "ktx2" || ktxInsp.Width != 256 || ktxInsp.Height != 256 {
		t.Fatalf("unexpected KTX2 inspection: %+v", ktxInsp)
	}

	// Reject tiny texture (<16px)
	if _, err := ValidateTextureAsset(buildTestPNG(t, 8, 8)); err == nil {
		t.Fatalf("expected error for 8x8 texture")
	}
}

func TestDynamicWhitelistAcceptsRegisteredAssetsInTerrainState(t *testing.T) {
	origLookup := dynamicAssetExistsLookup
	defer func() {
		dynamicAssetExistsLookup = origLookup
		InvalidateDynamicAssetCache("")
	}()
	InvalidateDynamicAssetCache("")
	dynamicAssetExistsLookup = func(id, kind string) bool {
		return (id == "dyn-model:desert-tent" && kind == AssetKindModel) ||
			(id == "dyn-tex:red-dunes" && kind == AssetKindTexture)
	}

	stateJSON := `{
		"platforms": [{
			"id": "p1",
			"kind": "platform",
			"materialId": "dyn-tex:red-dunes",
			"surfaceBlend": {
				"base": "dyn-tex:red-dunes",
				"steep": { "materialId": "warm-rockscape", "slopeRange": [0.3, 0.7] }
			},
			"transform": { "position": [0, 0, 0], "rotation": [0, 0, 0], "scale": [64, 1, 64] },
			"heightField": { "version": 2, "cellSize": 0.5, "samplesPerChunk": 64, "heightUnit": 0.005, "zeroCode": 32768, "enabled": false, "chunks": [] }
		}],
		"objects": [{
			"id": "o1",
			"kind": "object",
			"presetId": "dyn-model:desert-tent",
			"platformId": "p1",
			"materialId": "dyn-tex:red-dunes",
			"variantSeed": 1,
			"transform": { "position": [2, 0, 2], "rotation": [0, 0, 0], "scale": [1, 1, 1] }
		}],
		"assemblies": [],
		"prefabs": [],
		"vegetationPatches": [],
		"vegetationCoverageLayers": []
	}`
	if _, err := validateState(json.RawMessage(stateJSON)); err != nil {
		t.Fatalf("expected dynamic model & texture in terrain state to pass, got %v", err)
	}

	// Unregistered dynamic asset must be rejected.
	badJSON := `{
		"platforms": [{
			"id": "p1",
			"kind": "platform",
			"materialId": "dyn-tex:not-registered",
			"transform": { "position": [0, 0, 0], "rotation": [0, 0, 0], "scale": [64, 1, 64] },
			"heightField": { "version": 2, "cellSize": 0.5, "samplesPerChunk": 64, "heightUnit": 0.005, "zeroCode": 32768, "enabled": false, "chunks": [] }
		}],
		"objects": [],
		"assemblies": [],
		"prefabs": [],
		"vegetationPatches": [],
		"vegetationCoverageLayers": []
	}`
	if _, err := validateState(json.RawMessage(badJSON)); err == nil {
		t.Fatalf("expected unregistered dynamic texture to be rejected")
	}
}

func TestResolveAssetFileAccessFromRow(t *testing.T) {
	tmpRoot := t.TempDir()
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = tmpRoot
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	dir := filepath.Join(tmpRoot, "terrain-assets", "model", "desert-tent")
	fileName := "desert-tent-r1-abcdef1234567890.glb"
	if _, err := snapshot.WriteRawBinaryAtomic(dir, fileName, []byte("glTF-fake")); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	row := terrain_domain.Asset{
		Id:          "dyn-model:desert-tent",
		Kind:        AssetKindModel,
		Status:      AssetStatusReady,
		Format:      "glb",
		MimeType:    "model/gltf-binary",
		ContentHash: "abcdef1234567890",
		FilePath:    "model/desert-tent/" + fileName,
		Revision:    1,
	}
	access, err := resolveAssetFileAccessFromRow(row, "abcdef1234567890", "", "")
	if err != nil {
		t.Fatalf("resolve access: %v", err)
	}
	if access.CacheControl != "public, max-age=31536000, immutable" {
		t.Fatalf("expected immutable cache control, got %s", access.CacheControl)
	}
	if access.RelURLPath != "model/desert-tent/"+fileName {
		t.Fatalf("unexpected rel path: %s", access.RelURLPath)
	}
	if _, err := os.Stat(access.FullPath); err != nil {
		t.Fatalf("expected file on disk: %v", err)
	}
}

func TestPruneExactAssetVersions(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-time.Hour)
	names := []string{"oak-r1-1234567890abcdef.glb", "oak-r2-1234567890abcdef.lod1.glb", "oak-red-r1-1234567890abcdef.glb", "oak-r1-r1-1234567890abcdef.glb", "oak-r3-1234567890abcdef.glb", "oak-r4-1234567890abcdef.normal.uastc.ktx2", "oak-readme.txt"}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("test"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneAssetVersions(dir, "oak", 3, map[string]bool{names[4]: true}); err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		if snapshot.Exists(filepath.Join(dir, name)) != (i >= 2) {
			t.Fatalf("清理结果异常 %s", name)
		}
	}
	if err := pruneAssetVersions(dir, "oak", 0, nil); err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		if snapshot.Exists(filepath.Join(dir, name)) != (i == 2 || i == 3 || i == 6) {
			t.Fatalf("删除后残留或误删 %s", name)
		}
	}
}
