package terrain

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"senspace/pkg/setting"
	"senspace/service/planet/snapshot"
)

func TestContinentNamingAndScopedAssetIDs(t *testing.T) {
	if got := NormalizeContinentID("  Fairytale "); got != FairytaleContinentID {
		t.Fatalf("expected trimmed lowercase fairytale, got %q", got)
	}
	if got := NormalizeContinentID("storybook"); got == FairytaleContinentID {
		t.Fatalf("legacy storybook alias should be removed, got %q", got)
	}
	if got := NormalizeAnyDynamicAssetID("continent:Fairytale:model:clock-face"); got != "continent:fairytale:model:clock-face" {
		t.Fatalf("expected canonical fairytale asset ID, got %q", got)
	}

	cid, assetType, slug, ok := ParseContinentAssetID("continent:desert-demo:tex:red-dunes")
	if !ok || cid != "desert-demo" || assetType != "tex" || slug != "red-dunes" {
		t.Fatalf("unexpected parse result: cid=%q type=%q slug=%q ok=%v", cid, assetType, slug, ok)
	}

	fullID, normSlug, scope, ownerCID, err := NormalizeScopedAssetID("oasis-arch", AssetKindModel, AssetScopeContinent, "desert-demo")
	if err != nil {
		t.Fatalf("NormalizeScopedAssetID failed: %v", err)
	}
	if fullID != "continent:desert-demo:model:oasis-arch" || normSlug != "oasis-arch" || scope != AssetScopeContinent || ownerCID != "desert-demo" {
		t.Fatalf("unexpected scoped asset: full=%q slug=%q scope=%q owner=%q", fullID, normSlug, scope, ownerCID)
	}
}

func TestExtractReferencedAssetIDs_SharedAndContinentScoped(t *testing.T) {
	raw := []byte(`{
		"platforms": [{
			"materialId": "continent:fairytale:tex:pasture",
			"surfaceBlend": {
				"base": "dyn-tex:shared-sand",
				"steep": { "materialId": "continent:desert-demo:tex:red-cliff" }
			}
		}],
		"objects": [
			{ "presetId": "continent:fairytale:model:clock-face" },
			{ "presetId": "continent:desert-demo:model:oasis-arch", "materialId": "dyn-tex:shared-sand" },
			{ "presetId": "rock" }
		]
	}`)
	ids := ExtractReferencedAssetIDsFromTerrainJSON(raw)
	want := []string{
		"continent:desert-demo:model:oasis-arch",
		"continent:desert-demo:tex:red-cliff",
		"continent:fairytale:model:clock-face",
		"continent:fairytale:tex:pasture",
		"dyn-tex:shared-sand",
	}
	if len(ids) != len(want) {
		t.Fatalf("expected %v, got %v", want, ids)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("mismatch at %d: want %q got %q", i, want[i], ids[i])
		}
	}
}

func TestContinentManifestAndFileAccess_FairytaleAndSecondContinentIsolation(t *testing.T) {
	tmpRoot := t.TempDir()
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = tmpRoot
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	// 1. 构造 1 号官方童话大陆包（fairytale）
	fairytaleRoot := filepath.Join(tmpRoot, "terrain-assets", "continents", "fairytale")
	if _, err := snapshot.WriteRawBinaryAtomic(filepath.Join(fairytaleRoot, "models"), "fairytale-clock-kit.glb", []byte("clock-glb")); err != nil {
		t.Fatalf("write fairytale glb: %v", err)
	}
	if _, err := snapshot.WriteRawBinaryAtomic(filepath.Join(fairytaleRoot, "materials", "pasture"), "basecolor.ktx2", []byte("ktx2-pasture")); err != nil {
		t.Fatalf("write fairytale ktx2: %v", err)
	}
	fairytaleManifest := ContinentAssetManifest{
		SchemaVersion: 1,
		ContinentId:   "fairytale",
		Name:          "童话大陆",
		Origin:        AssetOriginOfficial,
		Revision:      1,
		Packs: map[string]ContinentKitPackManifest{
			"fairytale-clock-kit": {
				PackId:    "fairytale-clock-kit",
				Lods:      [3]string{"models/fairytale-clock-kit.glb", "models/fairytale-clock-kit.glb", "models/fairytale-clock-kit.glb"},
				LodHashes: [3]string{"h0", "h1", "h2"},
				Items: map[string]ContinentKitItemManifest{
					"clock-face": {
						LegacyId:   "storybook-clock-face",
						Origin:     [3]float64{0, -1, 0},
						Size:       [3]float64{2, 2, 0.2},
						LodOffsets: [][3]float64{{0, 0, 0}, {0, 0, 0}, {0, 0, 0}},
						LodHashes:  [3]string{"h0", "h1", "h2"},
					},
				},
			},
		},
		Materials: map[string]ContinentMaterialManifest{
			"pasture": {
				Id:               "continent:fairytale:tex:pasture",
				LegacyTextureSet: "ground-storybook-pasture",
				Format:           "ktx2",
				ContentHash:      "mhash",
				BaseColorUrl:     "materials/pasture/basecolor.ktx2",
				Ktx2Url:          "materials/pasture/basecolor.ktx2",
				Repeat:           true,
				Roughness:        0.92,
			},
		},
	}
	manifestBytes, _ := json.Marshal(fairytaleManifest)
	if err := os.WriteFile(filepath.Join(fairytaleRoot, "manifest.json"), manifestBytes, 0o644); err != nil {
		t.Fatalf("write fairytale manifest: %v", err)
	}

	// 直接按标准标识 fairytale 读取清单与文件（旧别名 storybook 不再映射）
	m, etag, err := GetContinentManifest("fairytale", 0)
	if err != nil {
		t.Fatalf("GetContinentManifest(fairytale) failed: %v", err)
	}
	if m.ContinentId != "fairytale" || etag == "" {
		t.Fatalf("unexpected fairytale manifest: id=%q etag=%q", m.ContinentId, etag)
	}
	pack := m.Packs["fairytale-clock-kit"]
	if pack.Lods[0] != "/api/v1/terrain-continents/fairytale/files/models/fairytale-clock-kit.glb?v=h0" {
		t.Fatalf("unexpected resolved pack URL: %q", pack.Lods[0])
	}
	if _, _, err := GetContinentManifest("storybook", 0); err == nil {
		t.Fatalf("expected legacy storybook alias lookup to fail")
	}

	access, err := ResolveContinentFileAccess("fairytale", "models/fairytale-clock-kit.glb", "h0", 0)
	if err != nil {
		t.Fatalf("ResolveContinentFileAccess failed: %v", err)
	}
	if access.RelURLPath != "continents/fairytale/models/fairytale-clock-kit.glb" || access.MimeType != "model/gltf-binary" {
		t.Fatalf("unexpected file access: %+v", access)
	}

	// 拒绝路径越界访问
	if _, err := ResolveContinentFileAccess("fairytale", "../secret.txt", "", 0); err == nil {
		t.Fatalf("expected path traversal rejection")
	}

	// 2. 构造 2 号独立大陆包（desert-demo），验证与 fairytale 完全隔离并存
	desertRoot := filepath.Join(tmpRoot, "terrain-assets", "continents", "desert-demo")
	if _, err := snapshot.WriteRawBinaryAtomic(filepath.Join(desertRoot, "models"), "oasis-arch.glb", []byte("oasis-glb")); err != nil {
		t.Fatalf("write desert glb: %v", err)
	}
	desertManifest := ContinentAssetManifest{
		SchemaVersion: 1,
		ContinentId:   "desert-demo",
		Name:          "沙漠绿洲测试大陆",
		Origin:        AssetOriginOfficial,
		Revision:      1,
		Models: map[string]ContinentSingleModelManifest{
			"oasis-arch": {
				Id:          "continent:desert-demo:model:oasis-arch",
				Name:        "绿洲石拱",
				Format:      "glb",
				ContentHash: "dh1",
				FileUrl:     "models/oasis-arch.glb",
			},
		},
	}
	desertBytes, _ := json.Marshal(desertManifest)
	if err := os.WriteFile(filepath.Join(desertRoot, "manifest.json"), desertBytes, 0o644); err != nil {
		t.Fatalf("write desert manifest: %v", err)
	}

	dm, _, err := GetContinentManifest("desert-demo", 0)
	if err != nil {
		t.Fatalf("GetContinentManifest(desert-demo) failed: %v", err)
	}
	if len(dm.Packs) != 0 || dm.Models["oasis-arch"].FileUrl != "/api/v1/terrain-continents/desert-demo/files/models/oasis-arch.glb?v=dh1" {
		t.Fatalf("unexpected isolated desert manifest: %+v", dm)
	}
}

func TestSnapshotPruneOldFilesKeepSet_RetainsMultiLodSet(t *testing.T) {
	dir := t.TempDir()
	oldTime := time.Now().Add(-5 * time.Minute)
	files := []string{
		"rock-r1-old.glb",
		"rock-r1-old.lod1.glb",
		"rock-r2-cur.glb",
		"rock-r2-cur.lod1.glb",
		"rock-r2-cur.lod2.glb",
	}
	for _, f := range files {
		full := filepath.Join(dir, f)
		if err := os.WriteFile(full, []byte(f), 0o644); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
		_ = os.Chtimes(full, oldTime, oldTime)
	}
	keep := map[string]struct{}{
		"rock-r2-cur.glb":      {},
		"rock-r2-cur.lod1.glb": {},
		"rock-r2-cur.lod2.glb": {},
	}
	removed := snapshot.PruneOldFilesKeepSet(dir, "rock-r", "", keep, 60*time.Second, 0)
	if removed != 2 {
		t.Fatalf("expected 2 old files pruned, got %d", removed)
	}
	for k := range keep {
		if !snapshot.Exists(filepath.Join(dir, k)) {
			t.Fatalf("expected kept file %s to remain", k)
		}
	}
}

func TestNormalizeScopedAssetID_SupportsDataAndPack(t *testing.T) {
	fullID, slug, scope, cid, err := NormalizeScopedAssetID("scatter-table", AssetKindData, AssetScopeContinent, "desert-ai")
	if err != nil {
		t.Fatalf("expected continent data asset to succeed, got %v", err)
	}
	if fullID != "continent:desert-ai:data:scatter-table" || slug != "scatter-table" || scope != AssetScopeContinent || cid != "desert-ai" {
		t.Fatalf("unexpected data asset result: %s %s %s %s", fullID, slug, scope, cid)
	}

	if _, _, _, _, err := NormalizeScopedAssetID("scatter-table", AssetKindData, AssetScopeShared, ""); err == nil {
		t.Fatalf("expected shared data asset to be rejected")
	}

	packID, packSlug, packScope, packCid, err := NormalizeScopedAssetID("continent:desert-ai:pack:oasis-kit", AssetKindModel, "", "")
	if err != nil {
		t.Fatalf("expected continent pack model ID to succeed, got %v", err)
	}
	if packID != "continent:desert-ai:pack:oasis-kit" || packSlug != "oasis-kit" || packScope != AssetScopeContinent || packCid != "desert-ai" {
		t.Fatalf("unexpected pack asset result: %s %s %s %s", packID, packSlug, packScope, packCid)
	}
}

func TestAITerrainCatalog_ExcludesStorybookAndIncludesContinentPrivate(t *testing.T) {
	tmpRoot := t.TempDir()
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = tmpRoot
	defer func() {
		setting.Config.App.RuntimeRootPath = origRoot
		InvalidateDynamicAssetCache("")
	}()

	desertRoot := filepath.Join(tmpRoot, "terrain-assets", "continents", "desert-ai")
	if _, err := snapshot.WriteRawBinaryAtomic(filepath.Join(desertRoot, "models"), "obelisk.glb", []byte("glb")); err != nil {
		t.Fatalf("write desert glb: %v", err)
	}
	manifest := ContinentAssetManifest{
		SchemaVersion: 1,
		ContinentId:   "desert-ai",
		Name:          "AI 沙漠大陆",
		Origin:        AssetOriginOfficial,
		Revision:      1,
		Models: map[string]ContinentSingleModelManifest{
			"obelisk": {
				Id:          "continent:desert-ai:model:obelisk",
				Name:        "方尖碑",
				Format:      "glb",
				ContentHash: "h1",
				FileUrl:     "models/obelisk.glb",
			},
		},
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(desertRoot, "manifest.json"), raw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	catalog, err := GetAITerrainCatalog("desert-ai", 0)
	if err != nil {
		t.Fatalf("GetAITerrainCatalog failed: %v", err)
	}
	if catalog.SchemaVersion != aiTerrainCatalogSchemaVersion || len(catalog.Primitives) < 10 {
		t.Fatalf("unexpected catalog header/primitives: %+v", catalog)
	}
	for _, mat := range catalog.BuiltinMaterials {
		if strings.HasPrefix(mat, "storybook-") {
			t.Fatalf("expected fairytale-private material %q to be excluded from core AI catalog", mat)
		}
	}
	for _, plant := range catalog.BuiltinPlants {
		if strings.HasPrefix(plant, "storybook-") {
			t.Fatalf("expected fairytale-private plant %q to be excluded from core AI catalog", plant)
		}
	}
	if catalog.ContinentPrivateAssets == nil || catalog.ContinentPrivateAssets.ContinentId != "desert-ai" {
		t.Fatalf("expected desert-ai private manifest in catalog, got %+v", catalog.ContinentPrivateAssets)
	}
	if !IsAllowedObjectPresetID("continent:desert-ai:model:obelisk") {
		t.Fatalf("expected disk continent manifest model ID to pass backend whitelist")
	}
}

func TestOptimizeTextureToKTX2WithMode_LinearNormal(t *testing.T) {
	ktxBin := ResolveKtxExecutable()
	if ktxBin == "" {
		t.Skip("ktx CLI not available in test environment")
	}
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "normal.png")
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 128, G: 128, B: 255, A: 255})
		}
	}
	f, err := os.Create(pngPath)
	if err != nil {
		t.Fatalf("create normal png: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode normal png: %v", err)
	}
	_ = f.Close()

	res, err := OptimizeTextureToKTX2WithMode(ktxBin, pngPath, "png", true)
	if err != nil {
		t.Fatalf("linear normal KTX2 encode failed: %v", err)
	}
	if len(res.Ktx2Bytes) < 64 {
		t.Fatalf("expected valid KTX2 bytes, got %d", len(res.Ktx2Bytes))
	}
}
