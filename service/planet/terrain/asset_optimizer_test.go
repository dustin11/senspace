package terrain

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/setting"
	"senspace/service/planet/snapshot"
)

// buildTestGridGLB 构造真实可渲染的高面数波浪地形网格 GLB（segments × segments × 2 三角面），用于实测 gltfpack 减面。
func buildTestGridGLB(t *testing.T, segments int) []byte {
	t.Helper()
	vertsPerSide := segments + 1
	vertCount := vertsPerSide * vertsPerSide
	posBytes := make([]byte, vertCount*12)
	minX, minY, minZ := math.Inf(1), math.Inf(1), math.Inf(1)
	maxX, maxY, maxZ := math.Inf(-1), math.Inf(-1), math.Inf(-1)

	for z := 0; z < vertsPerSide; z++ {
		for x := 0; x < vertsPerSide; x++ {
			fx := float32(x)/float32(segments)*4.0 - 2.0
			fz := float32(z)/float32(segments)*4.0 - 2.0
			fy := float32(0.4*math.Sin(float64(fx)*1.5)*math.Cos(float64(fz)*1.5) + 0.5)
			idx := (z*vertsPerSide + x) * 12
			binary.LittleEndian.PutUint32(posBytes[idx:idx+4], math.Float32bits(fx))
			binary.LittleEndian.PutUint32(posBytes[idx+4:idx+8], math.Float32bits(fy))
			binary.LittleEndian.PutUint32(posBytes[idx+8:idx+12], math.Float32bits(fz))
			minX = math.Min(minX, float64(fx))
			minY = math.Min(minY, float64(fy))
			minZ = math.Min(minZ, float64(fz))
			maxX = math.Max(maxX, float64(fx))
			maxY = math.Max(maxY, float64(fy))
			maxZ = math.Max(maxZ, float64(fz))
		}
	}

	triCount := segments * segments * 2
	indexCount := triCount * 3
	idxBytes := make([]byte, indexCount*4)
	w := 0
	for z := 0; z < segments; z++ {
		for x := 0; x < segments; x++ {
			v0 := uint32(z*vertsPerSide + x)
			v1 := uint32(z*vertsPerSide + x + 1)
			v2 := uint32((z+1)*vertsPerSide + x)
			v3 := uint32((z+1)*vertsPerSide + x + 1)
			for _, v := range []uint32{v0, v2, v1, v1, v2, v3} {
				binary.LittleEndian.PutUint32(idxBytes[w:w+4], v)
				w += 4
			}
		}
	}

	binBytes := append(posBytes, idxBytes...)
	for len(binBytes)%4 != 0 {
		binBytes = append(binBytes, 0)
	}

	doc := map[string]interface{}{
		"asset": map[string]interface{}{"version": "2.0"},
		"scene": 0,
		"scenes": []map[string]interface{}{
			{"nodes": []int{0}},
		},
		"nodes": []map[string]interface{}{
			{"name": "terrain-prop", "mesh": 0},
		},
		"buffers": []map[string]interface{}{
			{"byteLength": len(binBytes)},
		},
		"bufferViews": []map[string]interface{}{
			{"buffer": 0, "byteOffset": 0, "byteLength": len(posBytes), "target": 34962},
			{"buffer": 0, "byteOffset": len(posBytes), "byteLength": len(idxBytes), "target": 34963},
		},
		"accessors": []map[string]interface{}{
			{
				"bufferView":    0,
				"componentType": 5126,
				"count":         vertCount,
				"type":          "VEC3",
				"min":           []float64{minX, minY, minZ},
				"max":           []float64{maxX, maxY, maxZ},
			},
			{
				"bufferView":    1,
				"componentType": 5125,
				"count":         indexCount,
				"type":          "SCALAR",
			},
		},
		"meshes": []map[string]interface{}{
			{
				"name": "body",
				"primitives": []map[string]interface{}{
					{
						"attributes": map[string]int{"POSITION": 0},
						"indices":    1,
					},
				},
			},
		},
	}

	jsonBytes, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal grid gltf: %v", err)
	}
	for len(jsonBytes)%4 != 0 {
		jsonBytes = append(jsonBytes, ' ')
	}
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

func TestOptimizeModelGLB_RealGltfpackDecimationAndSmallModelProtection(t *testing.T) {
	gltfpackBin := ResolveGltfpackExecutable()
	if gltfpackBin == "" {
		t.Skip("gltfpack not available in environment")
	}

	t.Run("high-poly mesh generates meshopt LOD0 + decimated LOD1 and LOD2", func(t *testing.T) {
		raw := buildTestGridGLB(t, 40) // 40*40*2 = 3200 triangles
		srcPath := filepath.Join(t.TempDir(), "highpoly.glb")
		if err := os.WriteFile(srcPath, raw, 0o644); err != nil {
			t.Fatalf("write src glb: %v", err)
		}
		res, err := OptimizeModelGLB(gltfpackBin, srcPath, 3200)
		if err != nil {
			t.Fatalf("OptimizeModelGLB failed: %v", err)
		}
		if len(res.Lod0Bytes) == 0 || len(res.Lod0Bytes) >= len(raw) {
			t.Fatalf("expected compressed LOD0 smaller than raw (%d >= %d)", len(res.Lod0Bytes), len(raw))
		}
		if !res.Decimated || len(res.Lod1Bytes) == 0 || len(res.Lod2Bytes) == 0 {
			t.Fatalf("expected LOD1 and LOD2 decimated binaries, got %+v", res)
		}
		if !(res.Lod2Triangles < res.Lod1Triangles && res.Lod1Triangles < 3200) {
			t.Fatalf("expected strict triangle reduction LOD2(%d) < LOD1(%d) < LOD0(3200)", res.Lod2Triangles, res.Lod1Triangles)
		}
		if res.CollisionMesh == nil || len(res.CollisionMesh.Indices) < 3 {
			t.Fatalf("expected visual collision mesh extracted from high-poly GLB")
		}
		colTris := len(res.CollisionMesh.Indices) / 3
		if colTris > defaultMaxCollisionMeshTriangles || colTris >= 3200 {
			t.Fatalf("expected simplified collision mesh tris in (0, %d], got %d", defaultMaxCollisionMeshTriangles, colTris)
		}
		t.Logf("gltfpack real result: raw=%dB -> LOD0=%dB (%d tris), LOD1=%dB (%d tris), LOD2=%dB (%d tris), collision=%d tris",
			len(raw), len(res.Lod0Bytes), res.Lod0Triangles, len(res.Lod1Bytes), res.Lod1Triangles, len(res.Lod2Bytes), res.Lod2Triangles, colTris)
	})

	t.Run("small handcrafted mesh skips decimation", func(t *testing.T) {
		raw := buildTestGridGLB(t, 6) // 72 triangles < 1500
		srcPath := filepath.Join(t.TempDir(), "lowpoly.glb")
		if err := os.WriteFile(srcPath, raw, 0o644); err != nil {
			t.Fatalf("write lowpoly glb: %v", err)
		}
		res, err := OptimizeModelGLB(gltfpackBin, srcPath, 72)
		if err != nil {
			t.Fatalf("OptimizeModelGLB lowpoly failed: %v", err)
		}
		if res.Decimated || len(res.Lod1Bytes) != 0 || len(res.Lod2Bytes) != 0 {
			t.Fatalf("expected small mesh to skip decimation, got lod1=%d lod2=%d", len(res.Lod1Bytes), len(res.Lod2Bytes))
		}
		if res.CollisionMesh == nil || len(res.CollisionMesh.Indices)/3 != 72 {
			t.Fatalf("expected exact 72-tri collision mesh for lowpoly GLB, got %+v", res.CollisionMesh)
		}
		insp, verr := ValidateGLBAsset(raw, true)
		if verr != nil {
			t.Fatalf("ValidateGLBAsset lowpoly failed: %v", verr)
		}
		if insp.Collision.Kind != "mesh" || insp.Collision.Mesh == nil || len(insp.Collision.Mesh.Indices)/3 != 72 || !insp.Collision.Mesh.Landable {
			t.Fatalf("expected synchronous lowpoly visual collision mesh on validate, got %+v", insp.Collision)
		}
	})
}

func TestOptimizeTextureToKTX2_RealKtxEncoding(t *testing.T) {
	ktxBin := ResolveKtxExecutable()
	if ktxBin == "" {
		t.Skip("ktx CLI not available in environment")
	}
	pngRaw := buildTestPNG(t, 64, 64)
	srcPath := filepath.Join(t.TempDir(), "albedo.png")
	if err := os.WriteFile(srcPath, pngRaw, 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	res, err := OptimizeTextureToKTX2(ktxBin, srcPath, "png")
	if err != nil {
		t.Fatalf("OptimizeTextureToKTX2 failed: %v", err)
	}
	if res.Skipped || len(res.Ktx2Bytes) < 64 {
		t.Fatalf("expected valid KTX2 output, got skipped=%v len=%d", res.Skipped, len(res.Ktx2Bytes))
	}
	insp, err := ValidateTextureAsset(res.Ktx2Bytes)
	if err != nil || insp.Format != "ktx2" || insp.Width != 64 || insp.Height != 64 {
		t.Fatalf("invalid KTX2 output inspection: %+v err=%v", insp, err)
	}
	t.Logf("ktx real result: png=%dB -> ktx2(UASTC+Zstd+mipmaps)=%dB (%dx%d)", len(pngRaw), len(res.Ktx2Bytes), insp.Width, insp.Height)
}

func TestResolveAssetVariantFileAccess_LodAndKtx2(t *testing.T) {
	tmpRoot := t.TempDir()
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = tmpRoot
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	modelDir := filepath.Join(tmpRoot, "terrain-assets", "model", "desert-rock")
	_, _ = snapshot.WriteRawBinaryAtomic(modelDir, "desert-rock-r1-h1.glb", []byte("lod0"))
	_, _ = snapshot.WriteRawBinaryAtomic(modelDir, "desert-rock-r1-h1.lod1.glb", []byte("lod1"))
	_, _ = snapshot.WriteRawBinaryAtomic(modelDir, "desert-rock-r1-h1.lod2.glb", []byte("lod2"))

	modelRow := terrain_domain.Asset{
		Id:           "dyn-model:desert-rock",
		Kind:         AssetKindModel,
		Status:       AssetStatusReady,
		Format:       "glb",
		MimeType:     "model/gltf-binary",
		ContentHash:  "h1",
		FilePath:     "model/desert-rock/desert-rock-r1-h1.glb",
		Lod1FilePath: "model/desert-rock/desert-rock-r1-h1.lod1.glb",
		Lod2FilePath: "model/desert-rock/desert-rock-r1-h1.lod2.glb",
		Revision:     1,
	}
	a1, err := resolveAssetFileAccessFromRow(modelRow, "h1", "1", "")
	if err != nil || a1.RelURLPath != modelRow.Lod1FilePath {
		t.Fatalf("expected LOD1 path, got %+v err=%v", a1, err)
	}
	a2, err := resolveAssetFileAccessFromRow(modelRow, "h1", "2", "")
	if err != nil || a2.RelURLPath != modelRow.Lod2FilePath {
		t.Fatalf("expected LOD2 path, got %+v err=%v", a2, err)
	}

	texDir := filepath.Join(tmpRoot, "terrain-assets", "texture", "red-sand")
	_, _ = snapshot.WriteRawBinaryAtomic(texDir, "red-sand-r1-h2.png", []byte("png"))
	_, _ = snapshot.WriteRawBinaryAtomic(texDir, "red-sand-r1-h2.uastc.ktx2", []byte("ktx2"))
	texRow := terrain_domain.Asset{
		Id:           "dyn-tex:red-sand",
		Kind:         AssetKindTexture,
		Status:       AssetStatusReady,
		Format:       "png",
		MimeType:     "image/png",
		ContentHash:  "h2",
		FilePath:     "texture/red-sand/red-sand-r1-h2.png",
		Ktx2FilePath: "texture/red-sand/red-sand-r1-h2.uastc.ktx2",
		Revision:     1,
	}
	ak, err := resolveAssetFileAccessFromRow(texRow, "h2", "", "ktx2")
	if err != nil || ak.RelURLPath != texRow.Ktx2FilePath || ak.MimeType != "image/ktx2" {
		t.Fatalf("expected KTX2 path & image/ktx2 mime, got %+v err=%v", ak, err)
	}
}
