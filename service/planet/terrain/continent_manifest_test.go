package terrain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/bizerr"
	"senspace/pkg/setting"
	"senspace/service/planet/snapshot"
)

func TestContinentNamingAndScopedAssetIDs(t *testing.T) {
	for _, bad := range []string{"0", "001", "1000", "-1", " 1", "1 ", "fairytale", "12345678901234567890"} {
		if IsValidContinentID(bad) {
			t.Fatalf("accepted invalid id %q", bad)
		}
		if _, _, _, ok := ParseContinentAssetID("continent:" + bad + ":model:x"); ok {
			t.Fatalf("accepted invalid asset owner %q", bad)
		}
	}
	for _, good := range []string{"1", "999", "1001", "9999999999999999999"} {
		if _, err := ParseContinentID(good); err != nil {
			t.Fatal(err)
		}
	}
	cid, assetType, slug, ok := ParseContinentAssetID("c1001:t:red-dunes")
	if !ok || cid != "1001" || assetType != "tex" || slug != "red-dunes" {
		t.Fatalf("unexpected parse result: cid=%q type=%q slug=%q ok=%v", cid, assetType, slug, ok)
	}

	fullID, normSlug, scope, ownerCID, err := NormalizeScopedAssetID("oasis-arch", AssetKindModel, AssetScopeContinent, "1001")
	if err != nil {
		t.Fatalf("NormalizeScopedAssetID failed: %v", err)
	}
	if fullID != "c1001:m:oasis-arch" || normSlug != "oasis-arch" || scope != AssetScopeContinent || ownerCID != "1001" {
		t.Fatalf("unexpected scoped asset: full=%q slug=%q scope=%q owner=%q", fullID, normSlug, scope, ownerCID)
	}

	// 验证在线大陆辅助资产支持音频、骨骼动画、预览图、碰撞与环境数据包子键。
	for _, tc := range []struct {
		id       string
		raw      []byte
		wantFmt  string
		wantMime string
	}{
		{id: "c1001:s:desert-wind", raw: []byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 0}, wantFmt: "mp3", wantMime: "audio/mpeg"},
		{id: "c1001:co:collisions", raw: []byte(`{"schemaVersion":1,"continentId":"1001"}`), wantFmt: "json", wantMime: "application/json; charset=utf-8"},
		{id: "c1001:e:world-template", raw: []byte(`{"schemaVersion":1,"id":"1001"}`), wantFmt: "json", wantMime: "application/json; charset=utf-8"},
	} {
		gotID, _, gotScope, gotCID, nerr := NormalizeScopedAssetID(tc.id, AssetKindData, AssetScopeContinent, "1001")
		if nerr != nil || gotID != tc.id || gotScope != AssetScopeContinent || gotCID != "1001" {
			t.Fatalf("NormalizeScopedAssetID(%s) = (%q,%q,%q,%v)", tc.id, gotID, gotScope, gotCID, nerr)
		}
		fmtName, mime, derr := detectDataAssetFormat(tc.raw, gotID)
		if derr != nil || fmtName != tc.wantFmt || mime != tc.wantMime {
			t.Fatalf("detectDataAssetFormat(%s) = (%q,%q,%v)", tc.id, fmtName, mime, derr)
		}
	}
	if _, _, derr := detectDataAssetFormat([]byte("not-mp3"), "c1001:s:bad-audio"); derr == nil {
		t.Fatal("非法 MP3 音频应被拒绝")
	}
	// 验证用户/AI 大陆世界模板、菜单分组和地名译名校验。
	goodMeta := UpdateContinentRequest{
		WorldTemplate: &ContinentWorldTemplateMeta{
			Label: "沙漠大陆", ActionLabel: "构建沙漠大陆", Extent: [3]float64{128, 1, 128}, DefaultMaterialId: "sand", PackageDataKey: "world-template",
		},
		PaletteGroups: &[]ContinentPaletteGroupManifest{
			{Label: "沙漠建筑", Items: []ContinentPaletteItemManifest{{Id: "c1001:b:oasis-hall", Label: "绿洲大厅", Construction: true}}},
		},
		SignNames: &map[string]string{"绿洲大厅": "Oasis Hall"},
	}
	if verr := validateUserContinentManifestPatch(1001, goodMeta); verr != nil {
		t.Fatalf("合法用户大陆元数据被误拒: %v", verr)
	}
	badCrossContinent := UpdateContinentRequest{
		PaletteGroups: &[]ContinentPaletteGroupManifest{
			{Label: "越权菜单", Items: []ContinentPaletteItemManifest{{Id: "c1:b:clock", Label: "跨大陆引用", Construction: true}}},
		},
	}
	if verr := validateUserContinentManifestPatch(1001, badCrossContinent); verr == nil {
		t.Fatal("跨大陆菜单项应被拒绝")
	}
}

func TestExtractReferencedAssetIDs_SharedAndContinentScoped(t *testing.T) {
	raw := []byte(`{
		"platforms": [{
			"materialId": "c1:t:pasture",
			"surfaceBlend": {
				"base": "g:dt:shared-sand",
				"steep": { "materialId": "c1001:t:red-cliff" }
			}
		}],
		"objects": [
			{ "presetId": "c1:m:clock-face" },
			{ "presetId": "c1001:m:oasis-arch", "materialId": "g:dt:shared-sand" },
			{ "presetId": "rock" }
		]
	}`)
	ids := ExtractReferencedAssetIDsFromTerrainJSON(raw)
	want := []string{
		"c1001:m:oasis-arch",
		"c1001:t:red-cliff",
		"c1:m:clock-face",
		"c1:t:pasture",
		"g:dt:shared-sand",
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

func useTestContinents(t *testing.T) {
	old := lookupContinent
	t.Cleanup(func() { lookupContinent = old })
	lookupContinent = func(id uint64) (*terrain_domain.Continent, error) {
		if id == 1 {
			official := terrain_domain.OfficialContinent()
			return &official, nil
		}
		if id == 1001 || id == 1002 {
			return &terrain_domain.Continent{Id: id, Origin: "user", Status: "published", Visibility: "public", Revision: 1}, nil
		}
		return nil, bizerr.NotFound("")
	}
}

func TestContinentManifestAndFileAccess_FairytaleAndSecondContinentIsolation(t *testing.T) {
	useTestContinents(t)
	tmpRoot := t.TempDir()
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = tmpRoot
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	// 1. 构造 1 号官方童话大陆包（fairytale）
	fairytaleRoot := filepath.Join(tmpRoot, "terrain-continents", "1")
	if _, err := snapshot.WriteRawBinaryAtomic(filepath.Join(fairytaleRoot, "models"), "fairytale-clock-kit.glb", []byte("clock-glb")); err != nil {
		t.Fatalf("write fairytale glb: %v", err)
	}
	if _, err := snapshot.WriteRawBinaryAtomic(filepath.Join(fairytaleRoot, "materials", "pasture"), "basecolor.ktx2", []byte("ktx2-pasture")); err != nil {
		t.Fatalf("write fairytale ktx2: %v", err)
	}
	fairytaleManifest := ContinentAssetManifest{
		SchemaVersion: 1,
		ContinentId:   "1",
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
						LegacyId:   "fairytale-clock-face",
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
				Id:               "c1:t:pasture",
				LegacyTextureSet: "ground-fairytale-pasture",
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

	// 直接按标准编号 1 读取清单与文件（旧别名 storybook 不再映射）
	m, etag, err := GetContinentManifest("1", 0)
	if err != nil {
		t.Fatalf("GetContinentManifest(1) failed: %v", err)
	}
	if m.ContinentId != "1" || etag == "" {
		t.Fatalf("unexpected fairytale manifest: id=%q etag=%q", m.ContinentId, etag)
	}
	pack := m.Packs["fairytale-clock-kit"]
	if pack.Lods[0] != "/api/v1/terrain-continents/1/files/models/fairytale-clock-kit.glb?v=h0" {
		t.Fatalf("unexpected resolved pack URL: %q", pack.Lods[0])
	}
	if _, _, err := GetContinentManifest("storybook", 0); err == nil {
		t.Fatalf("expected legacy storybook alias lookup to fail")
	}

	access, err := ResolveContinentFileAccess("1", "models/fairytale-clock-kit.glb", "h0", 0)
	if err != nil {
		t.Fatalf("ResolveContinentFileAccess failed: %v", err)
	}
	if access.InternalPrefix != "/_internal/terrain-continents/" || access.RelURLPath != "1/models/fairytale-clock-kit.glb" || access.MimeType != "model/gltf-binary" {
		t.Fatalf("unexpected file access: %+v", access)
	}

	// 拒绝路径越界访问
	if _, err := ResolveContinentFileAccess("1", "../secret.txt", "", 0); err == nil {
		t.Fatalf("expected path traversal rejection")
	}

	// 2. 构造 1001 号独立大陆包，验证与 fairytale 完全隔离并存
	desertRoot := filepath.Join(tmpRoot, "terrain-continents", "1001")
	if _, err := snapshot.WriteRawBinaryAtomic(filepath.Join(desertRoot, "models"), "oasis-arch.glb", []byte("oasis-glb")); err != nil {
		t.Fatalf("write desert glb: %v", err)
	}
	desertManifest := ContinentAssetManifest{
		SchemaVersion: 1,
		ContinentId:   "1001",
		Name:          "沙漠绿洲测试大陆",
		Origin:        AssetOriginOfficial,
		Revision:      1,
		Models: map[string]ContinentSingleModelManifest{
			"oasis-arch": {
				Id:          "c1001:m:oasis-arch",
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

	dm, _, err := GetContinentManifest("1001", 0)
	if err != nil {
		t.Fatalf("GetContinentManifest(1001) failed: %v", err)
	}
	if len(dm.Packs) != 0 || dm.Models["oasis-arch"].FileUrl != "/api/v1/terrain-continents/1001/files/models/oasis-arch.glb?v=dh1" {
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
	fullID, slug, scope, cid, err := NormalizeScopedAssetID("scatter-table", AssetKindData, AssetScopeContinent, "1002")
	if err != nil {
		t.Fatalf("expected continent data asset to succeed, got %v", err)
	}
	if fullID != "c1002:d:scatter-table" || slug != "scatter-table" || scope != AssetScopeContinent || cid != "1002" {
		t.Fatalf("unexpected data asset result: %s %s %s %s", fullID, slug, scope, cid)
	}

	if _, _, _, _, err := NormalizeScopedAssetID("scatter-table", AssetKindData, AssetScopeShared, ""); err == nil {
		t.Fatalf("expected shared data asset to be rejected")
	}

	packID, packSlug, packScope, packCid, err := NormalizeScopedAssetID("c1002:p:oasis-kit", AssetKindModel, "", "")
	if err != nil {
		t.Fatalf("expected continent pack model ID to succeed, got %v", err)
	}
	if packID != "c1002:p:oasis-kit" || packSlug != "oasis-kit" || packScope != AssetScopeContinent || packCid != "1002" {
		t.Fatalf("unexpected pack asset result: %s %s %s %s", packID, packSlug, packScope, packCid)
	}
}

func TestAITerrainCatalog_ExcludesStorybookAndIncludesContinentPrivate(t *testing.T) {
	useTestContinents(t)
	tmpRoot := t.TempDir()
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = tmpRoot
	defer func() {
		setting.Config.App.RuntimeRootPath = origRoot
		InvalidateDynamicAssetCache("")
	}()

	desertRoot := filepath.Join(tmpRoot, "terrain-continents", "1002")
	if _, err := snapshot.WriteRawBinaryAtomic(filepath.Join(desertRoot, "models"), "obelisk.glb", []byte("glb")); err != nil {
		t.Fatalf("write desert glb: %v", err)
	}
	manifest := ContinentAssetManifest{
		SchemaVersion: 1,
		ContinentId:   "1002",
		Name:          "AI 沙漠大陆",
		Origin:        AssetOriginOfficial,
		Revision:      1,
		Models: map[string]ContinentSingleModelManifest{
			"obelisk": {
				Id:          "c1002:m:obelisk",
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

	catalog, err := GetAITerrainCatalog("1002", 0)
	if err != nil {
		t.Fatalf("GetAITerrainCatalog failed: %v", err)
	}
	if catalog.SchemaVersion != aiTerrainCatalogSchemaVersion || len(catalog.Primitives) < 10 {
		t.Fatalf("unexpected catalog header/primitives: %+v", catalog)
	}
	for _, mat := range catalog.BuiltinMaterials {
		if strings.HasPrefix(mat, "fairytale-") && mat != "g:t:limewash" && mat != "g:t:oakwood" && mat != "g:t:lightwood" {
			t.Fatalf("expected fairytale-private material %q to be excluded from core AI catalog", mat)
		}
	}
	for _, plant := range catalog.BuiltinPlants {
		if strings.HasPrefix(plant, "fairytale-") {
			t.Fatalf("expected fairytale-private plant %q to be excluded from core AI catalog", plant)
		}
	}
	if catalog.ContinentPrivateAssets == nil || catalog.ContinentPrivateAssets.ContinentId != "1002" {
		t.Fatalf("expected 1002 private manifest in catalog, got %+v", catalog.ContinentPrivateAssets)
	}
	if !IsAllowedObjectPresetID("c1002:m:obelisk") {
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

func TestResolveContinentFileAccess_SymlinkRootAndTrueETagAndManifestBlock(t *testing.T) {
	useTestContinents(t)
	baseDir := t.TempDir()
	realRoot := filepath.Join(baseDir, "real-runtime")
	symRoot := filepath.Join(baseDir, "sym-runtime")
	if err := os.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realRoot, symRoot); err != nil {
		t.Fatalf("create runtime symlink: %v", err)
	}
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = symRoot
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	continentDir := filepath.Join(realRoot, "terrain-continents", "1")
	payload := []byte("glTF-clock-payload-v1")
	if _, err := snapshot.WriteRawBinaryAtomic(filepath.Join(continentDir, "models"), "fairytale-clock-kit.glb", payload); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(continentDir, "manifest.json"), []byte(`{"continentId":"1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// 大陆目录内部符号链接必须被拒绝。
	outsideFile := filepath.Join(baseDir, "secret.glb")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(continentDir, "models", "escape.glb")); err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256(payload)
	trueShort := hex.EncodeToString(sum[:])[:16]
	wantETag := `"continent-file-1-` + trueShort + `"`

	// 1. 运行根目录经软链挂载时，正常文件可访问且匹配真实哈希时下发 immutable。
	access, err := ResolveContinentFileAccess("1", "models/fairytale-clock-kit.glb", trueShort, 0)
	if err != nil {
		t.Fatalf("expected symlinked runtime root to succeed, got %v", err)
	}
	if access.ETag != wantETag || access.CacheControl != "public, max-age=31536000, immutable" {
		t.Fatalf("unexpected verified access: etag=%q cache=%q", access.ETag, access.CacheControl)
	}

	// 2. 伪造 ?v= 参数不得污染 ETag，也不得获得 immutable 缓存。
	forged, err := ResolveContinentFileAccess("1", "models/fairytale-clock-kit.glb", "stale-fake", 0)
	if err != nil {
		t.Fatalf("unexpected error on stale version query: %v", err)
	}
	if forged.ETag != wantETag || forged.CacheControl != "public, max-age=300" {
		t.Fatalf("stale ?v= must not forge ETag or immutable cache: etag=%q cache=%q", forged.ETag, forged.CacheControl)
	}

	// 3. 禁止通过 /files/manifest.json 直接拉取原始磁盘清单。
	if _, err := ResolveContinentFileAccess("1", "manifest.json", "", 0); !bizerr.IsKind(err, bizerr.KindParameter) {
		t.Fatalf("expected 400 blocking raw manifest.json, got %v", err)
	}

	// 4. 大陆目录内部符号链接逃逸必须被拒绝。
	if _, err := ResolveContinentFileAccess("1", "models/escape.glb", "", 0); !bizerr.IsKind(err, bizerr.KindParameter) {
		t.Fatalf("expected 400 rejecting internal symlink escape, got %v", err)
	}
}

func TestGetContinentManifest_OfficialPreservesRegisteredContentHash(t *testing.T) {
	old := lookupContinent
	t.Cleanup(func() { lookupContinent = old })
	const registeredHash = "25c3dd115549aabc7ca69a894acd3555"
	lookupContinent = func(id uint64) (*terrain_domain.Continent, error) {
		if id != 1 {
			return nil, bizerr.NotFound("")
		}
		row := terrain_domain.OfficialContinent()
		row.Revision = 4
		row.ManifestHash = registeredHash
		return &row, nil
	}
	tmpRoot := t.TempDir()
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = tmpRoot
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	root := filepath.Join(tmpRoot, "terrain-continents", "1")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	disk := `{"schemaVersion":1,"continentId":"1","code":"fairytale","name":"童话大陆","origin":"official","revision":4,"contentHash":"` + registeredHash + `","packs":{},"models":{},"materials":{},"data":{}}`
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), []byte(disk), 0o644); err != nil {
		t.Fatal(err)
	}

	m, etag, err := GetContinentManifest("1", 0)
	if err != nil {
		t.Fatalf("GetContinentManifest failed: %v", err)
	}
	if m.ContentHash != registeredHash || etag != `"continent-manifest-1-r4-`+registeredHash+`"` {
		t.Fatalf("official manifest contentHash mismatch: hash=%q etag=%q", m.ContentHash, etag)
	}
}

func TestFairytaleAssetScopeAndLegacyReferences(t *testing.T) {
	legacy := "storybook" + "-"
	for id := range terrainObjectPresetIds {
		if strings.HasPrefix(id, "fairytale-") || strings.HasPrefix(id, legacy) || IsContinentModelPresetID(id) {
			t.Fatalf("大陆模型误入公共白名单 %q", id)
		}
	}
	if !retiredBuildingPresetIds[legacy+"ridges"] {
		t.Fatal("不能识别旧存档中的退役山体")
	}
	if got := normalizeObjectPresetID(legacy + "valley-cat"); got != "c1:m:valley-cat" {
		t.Fatalf("错误的黑猫编号 %q", got)
	}
	for _, slug := range []string{"limewash", "oakwood", "lightwood"} {
		got := normalizeSurfaceMaterialID(legacy + slug)
		if got != "g:t:"+slug || !IsAllowedSurfaceMaterialID(got) {
			t.Fatalf("公共材质不可用 %q", got)
		}
	}
	if !isAllowedContinentFileExt("animals/black-cat.mp3") || detectContinentFileMimeType("animals/black-cat.mp3") != "audio/mpeg" {
		t.Fatal("黑猫音效未按大陆音频处理")
	}
	raw := []byte(`{"platforms":[{"theme":{"groundPigment":{"pigmentTexture":"c1:t:pasture","bankStoneTexture":"c1:t:pebbles","targetMaterialId":"c1:t:linen"}}}],"objects":[{"presetId":"c1:m:valley-cat"}]}`)
	ids := ExtractReferencedAssetIDsFromTerrainJSON(raw)
	if got := strings.Join(ids, ","); got != "c1:m:valley-cat,c1:t:linen,c1:t:pasture,c1:t:pebbles" {
		t.Fatalf("引用扫描结果错误 %s", got)
	}
}

func TestForeignTerrainAssetsByPlatform(t *testing.T) {
	var scene terrainState
	if err := json.Unmarshal([]byte(`{
		"platforms":[
			{"id":"ground","theme":{"id":"1"},"materialId":"c1:t:sand","surfaceBlend":{"base":"continent:2:tex:paint"}},
			{"id":"island","theme":{"id":"2"},"materialId":"g:t:oakwood"},
			{"id":"empty","materialId":"c2:t:grass"}
		],
		"objects":[
			{"platformId":"ground","presetId":"c1:m:clock","materialId":"g:dt:paint"},
			{"platformId":"island","presetId":"continent:1:model:clock","materialId":"c2:t:paint"},
			{"platformId":"island","presetId":"c2:m:clock","materialId":"c1:t:sand"}
		]
	}`), &scene); err != nil {
		t.Fatal(err)
	}
	got := foreignTerrainAssets(&scene)
	if len(got) != 4 || !got["c2:t:paint"] || !got["c2:t:grass"] || !got["c1:m:clock"] || !got["c1:t:sand"] {
		t.Fatalf("错误的跨大陆引用 %v", got)
	}
}

func TestScopedAssetOwnerAndLegacyDynamicIDs(t *testing.T) {
	for _, input := range [][4]string{
		{"c1:m:clock", "model", "continent", "2"},
		{"c1:m:clock", "model", "shared", ""},
		{"c1:b:clock", "model", "continent", "1"},
		{"g:dm:clock", "model", "continent", "2"},
		{"c1:m:clock", "other", "continent", "1"},
	} {
		if _, _, _, _, err := NormalizeScopedAssetID(input[0], input[1], input[2], input[3]); err == nil {
			t.Errorf("错误接受 %v", input)
		}
	}
	full, slug, _, _, err := NormalizeScopedAssetID("dyn-model:girl", AssetKindModel, AssetScopeShared, "")
	if err != nil || full != "g:dm:girl" || slug != "girl" || IsDynamicModelPresetID("g:m:girl") {
		t.Fatalf("公用池与内置资源应分开 %q %v", full, err)
	}
	if url := BuildAssetFileURL("dyn-tex:oakwood", "v1"); url != "/api/v1/terrain-assets/g:dt:oakwood/file?v=v1" {
		t.Errorf("旧资源未输出短键 %s", url)
	}
}
