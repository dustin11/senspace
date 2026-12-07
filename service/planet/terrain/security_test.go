package terrain

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"senspace/domain"
	"senspace/pkg/app/security"
	"senspace/pkg/bizerr"
)

func buildTestGLB(t *testing.T, jsonBody string, binChunk []byte, trailing []byte) []byte {
	t.Helper()
	jsonBytes := []byte(jsonBody)
	for len(jsonBytes)%4 != 0 {
		jsonBytes = append(jsonBytes, ' ')
	}
	var binPadded []byte
	if binChunk != nil {
		binPadded = append([]byte(nil), binChunk...)
		for len(binPadded)%4 != 0 {
			binPadded = append(binPadded, 0)
		}
	}
	totalLen := 12 + 8 + len(jsonBytes)
	if binChunk != nil {
		totalLen += 8 + len(binPadded)
	}
	totalLen += len(trailing)

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, glbMagicHeader)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(totalLen))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(jsonBytes)))
	_ = binary.Write(&buf, binary.LittleEndian, glbChunkTypeJSON)
	buf.Write(jsonBytes)
	if binChunk != nil {
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(binPadded)))
		_ = binary.Write(&buf, binary.LittleEndian, glbChunkTypeBin)
		buf.Write(binPadded)
	}
	buf.Write(trailing)
	return buf.Bytes()
}

func appendVarUint(out []byte, value uint64) []byte {
	for {
		b := byte(value & 0x7f)
		value >>= 7
		if value != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if value == 0 {
			return out
		}
	}
}

func encodeHeightRuns(runs [][2]int64) string {
	var raw []byte
	for _, run := range runs {
		raw = appendVarUint(raw, uint64(run[0]))
		delta := run[1]
		var zig uint64
		if delta >= 0 {
			zig = uint64(delta) << 1
		} else {
			zig = uint64((-delta-1)<<1) | 1
		}
		raw = appendVarUint(raw, zig)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func makeRegularPolygon(cx, cy, radius float64, sides int) [][]float64 {
	points := make([][]float64, sides)
	for i := 0; i < sides; i++ {
		angle := 2 * math.Pi * float64(i) / float64(sides)
		points[i] = []float64{cx + radius*math.Cos(angle), cy + radius*math.Sin(angle)}
	}
	return points
}

func makeMinimalMeshShape() *terrainShape {
	return &terrainShape{
		Version:    1,
		Parameters: map[string]float64{},
		Style:      terrainShapeStyle{Color: "#ffffff", Emissive: "#000000", Roughness: 0.5, Opacity: 1},
		Mesh: &terrainShapeMesh{
			Positions: []float64{0, 0, 0, 1, 0, 0, 0, 1, 0},
			Indices:   []int{0, 1, 2},
		},
	}
}

func TestSavePublishedGatesBeforeHeavyValidation(t *testing.T) {
	originalDB := domain.Db
	domain.Db = nil
	t.Cleanup(func() { domain.Db = originalDB })

	user := &security.JwtUser{Id: 100, PlanetId: 1}
	// 超大状态在访问数据库前即被拦截。
	oversized := json.RawMessage(strings.Repeat(" ", maxStateBytes+1))
	_, err := SavePublished(1, SaveRequest{SchemaVersion: currentSchemaVersion, State: oversized}, user)
	if !bizerr.IsKind(err, bizerr.KindParameter) {
		t.Fatalf("超大状态应返回参数错误，got %v", err)
	}

	// 非法 JSON 载荷不应先进入 validateState，而应先走到数据库归属校验入口。
	_, err = SavePublished(2, SaveRequest{SchemaVersion: currentSchemaVersion, State: json.RawMessage(`{invalid`)}, user)
	if err == nil || !strings.Contains(err.Error(), "db not initialized") {
		t.Fatalf("应先执行归属查询门槛再执行完整 validateState，got %v", err)
	}
}

func TestSurfaceAttachmentCycleDetectionLinear(t *testing.T) {
	objects := make([]terrainObject, maxObjects)
	for i := range objects {
		id := fmt.Sprintf("obj-%d", i)
		objects[i] = terrainObject{Id: id}
		if i > 0 {
			objects[i].SurfaceAttachment = &terrainSurfaceAnchor{HostObjectId: fmt.Sprintf("obj-%d", i-1)}
		}
	}
	start := time.Now()
	if err := validateTerrainSurfaceAttachmentCycles(objects); err != nil {
		t.Fatalf("无环长链不应报错: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("5000 节点链检测耗时过长: %v", elapsed)
	}
	objects[0].SurfaceAttachment = &terrainSurfaceAnchor{HostObjectId: fmt.Sprintf("obj-%d", maxObjects-1)}
	if err := validateTerrainSurfaceAttachmentCycles(objects); err == nil {
		t.Fatal("闭环贴附必须被拒绝")
	}
}

func TestPrefabPartSelfAndCycleAttachmentRejected(t *testing.T) {
	tf := `{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}`
	cases := []struct {
		name    string
		parts   string
		wantErr bool
	}{
		{
			name: "valid-chain",
			parts: fmt.Sprintf(
				`[{"presetId":"box","variantSeed":0,"transform":%s},{"presetId":"box","variantSeed":0,"transform":%s,"surfaceHostPartIndex":0,"surfaceLocalTransform":%s},{"presetId":"box","variantSeed":0,"transform":%s,"surfaceHostPartIndex":1,"surfaceLocalTransform":%s}]`,
				tf, tf, tf, tf, tf,
			),
			wantErr: false,
		},
		{
			name: "self-reference",
			parts: fmt.Sprintf(
				`[{"presetId":"box","variantSeed":0,"transform":%s,"surfaceHostPartIndex":0,"surfaceLocalTransform":%s}]`,
				tf, tf,
			),
			wantErr: true,
		},
		{
			name: "two-node-cycle",
			parts: fmt.Sprintf(
				`[{"presetId":"box","variantSeed":0,"transform":%s,"surfaceHostPartIndex":1,"surfaceLocalTransform":%s},{"presetId":"box","variantSeed":0,"transform":%s,"surfaceHostPartIndex":0,"surfaceLocalTransform":%s}]`,
				tf, tf, tf, tf,
			),
			wantErr: true,
		},
		{
			name: "three-node-cycle",
			parts: fmt.Sprintf(
				`[{"presetId":"box","variantSeed":0,"transform":%s,"surfaceHostPartIndex":2,"surfaceLocalTransform":%s},{"presetId":"box","variantSeed":0,"transform":%s,"surfaceHostPartIndex":0,"surfaceLocalTransform":%s},{"presetId":"box","variantSeed":0,"transform":%s,"surfaceHostPartIndex":1,"surfaceLocalTransform":%s}]`,
				tf, tf, tf, tf, tf, tf,
			),
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"platforms":[],"objects":[],"prefabs":[{"id":"pf-1","kind":"prefab","name":"预制件","parts":%s}]}`, tc.parts)
			_, err := validateState(json.RawMessage(raw))
			if (err != nil) != tc.wantErr {
				t.Fatalf("wantErr=%v, got err=%v", tc.wantErr, err)
			}
		})
	}
}

func TestHeightChunkRLEBoundsAndChangeDetection(t *testing.T) {
	// 全零基准块（无变化）。
	changed, err := validateTerrainHeightChunkData(encodeHeightRuns([][2]int64{{4096, 0}}), 4096, 32768)
	if err != nil || changed {
		t.Fatalf("空白基准块期望 (false, nil)，got (%v, %v)", changed, err)
	}
	// 非零常量块。
	changed, err = validateTerrainHeightChunkData(encodeHeightRuns([][2]int64{{1, 5}, {4095, 0}}), 4096, 32768)
	if err != nil || !changed {
		t.Fatalf("非零块期望 (true, nil)，got (%v, %v)", changed, err)
	}
	// 单步回到基准值但首步已偏移。
	changed, err = validateTerrainHeightChunkData(encodeHeightRuns([][2]int64{{1, -1}, {1, 1}, {4094, 0}}), 4096, 32768)
	if err != nil || !changed {
		t.Fatalf("曾偏离基准值的块期望 (true, nil)，got (%v, %v)", changed, err)
	}
	// 首步上溢 > 65535。
	if _, err := validateTerrainHeightChunkData(encodeHeightRuns([][2]int64{{1, 32768}, {4095, 0}}), 4096, 32768); err == nil {
		t.Fatal("首采样上溢应被拒绝")
	}
	// 游程末步上溢 > 65535。
	if _, err := validateTerrainHeightChunkData(encodeHeightRuns([][2]int64{{4096, 10}}), 4096, 32768); err == nil {
		t.Fatal("游程末采样上溢应被拒绝")
	}
	// 游程末步下溢 < 0。
	if _, err := validateTerrainHeightChunkData(encodeHeightRuns([][2]int64{{4096, -10}}), 4096, 32768); err == nil {
		t.Fatal("游程末采样下溢应被拒绝")
	}
	// 超大 delta 拒绝。
	if _, err := validateTerrainHeightChunkData(encodeHeightRuns([][2]int64{{1, 100000}, {4095, 0}}), 4096, 32768); err == nil {
		t.Fatal("超大残差应被拒绝")
	}
}

func TestGlobalHeightChunksBudget(t *testing.T) {
	makeChunks := func(count int) string {
		parts := make([]string, count)
		for i := 0; i < count; i++ {
			parts[i] = fmt.Sprintf(`{"x":%d,"z":0,"encoding":"constant","code":32769}`, i)
		}
		return strings.Join(parts, ",")
	}
	tf := `{"position":[0,0,0],"rotation":[0,0,0],"scale":[64,1,64]}`
	makePlatform := func(id string, count int) string {
		return fmt.Sprintf(
			`{"id":"%s","kind":"platform","materialId":"grass","transform":%s,"heightField":{"version":2,"enabled":true,"baseHeight":0,"cellSize":0.5,"samplesPerChunk":64,"heightUnit":0.005,"zeroCode":32768,"chunks":[%s]}}`,
			id, tf, makeChunks(count),
		)
	}
	raw := fmt.Sprintf(`{"platforms":[%s,%s,%s],"objects":[]}`,
		makePlatform("p1", 4096), makePlatform("p2", 4096), makePlatform("p3", 1))
	if _, err := validateState(json.RawMessage(raw)); err == nil {
		t.Fatal("跨平台高度块总数超过 8192 应被拒绝")
	}
}

func TestGlobalPrefabCoverageTileBudget(t *testing.T) {
	// 构造 2x2 最小合法 predict-rle-base64 遮罩块（4 字节 RGBA=255）。
	var tileRaw []byte
	for _, value := range []uint64{4, 255} {
		tileRaw = appendVarUint(tileRaw, value)
	}
	tileData := base64.StdEncoding.EncodeToString(tileRaw)
	makeTiles := func(count int) string {
		parts := make([]string, count)
		for i := 0; i < count; i++ {
			parts[i] = fmt.Sprintf(`{"u":%d,"v":0,"size":2,"encoding":"predict-rle-base64","data":"%s"}`, i, tileData)
		}
		return strings.Join(parts, ",")
	}
	tf := `{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}`
	makePrefab := func(id string, tiles int) string {
		return fmt.Sprintf(
			`{"id":"%s","kind":"prefab","name":"预制","parts":[{"presetId":"box","variantSeed":0,"transform":%s}],"vegetationPatches":[],"vegetationCoverageLayers":[{"categoryId":"moss","presetId":"moss-mat","surfaceHostPartIndex":0,"tileSize":2,"texelSize":0.05,"tiles":[%s]}]}`,
			id, tf, makeTiles(tiles),
		)
	}
	raw := fmt.Sprintf(`{"platforms":[],"objects":[],"prefabs":[%s,%s]}`,
		makePrefab("pf1", 200), makePrefab("pf2", 185))
	if _, err := validateState(json.RawMessage(raw)); err == nil {
		t.Fatal("跨预制体覆盖块总数超过上限应被拒绝")
	}
}

func TestContourSampleAnglesUpperBound(t *testing.T) {
	makeAngles := func(n int) []float64 {
		angles := make([]float64, n)
		for i := 0; i < n; i++ {
			angles[i] = 2 * math.Pi * float64(i) / float64(n)
		}
		return angles
	}
	if !validTerrainContourSampleAngles(makeAngles(maxTerrainContourSamples), maxTerrainContourSamples) {
		t.Fatalf("%d 个轮廓采样角应合法", maxTerrainContourSamples)
	}
	if validTerrainContourSampleAngles(makeAngles(maxTerrainContourSamples+1), maxTerrainContourSamples+1) {
		t.Fatalf("%d 个轮廓采样角应被拒绝", maxTerrainContourSamples+1)
	}
}

func TestPolygonValidationBudget(t *testing.T) {
	outer := makeRegularPolygon(0, 0, 50, 128)
	holes := make([][][]float64, 16)
	for i := range holes {
		// 故意让孔洞包围盒在 X/Y 上彼此交错重叠，验证总预算能及时拦截。
		cx := float64(i%4)*10 - 15
		cy := float64(i/4)*10 - 15
		holes[i] = makeRegularPolygon(cx, cy, 3, 128)
	}
	if err := validateShapePolygonWithBudget(outer, holes, &terrainShapeBudget{}); err != nil {
		t.Fatalf("单个合法多孔轮廓应通过: %v", err)
	}
	tight := &terrainShapeBudget{polygonSegmentChecks: maxTotalPolygonSegmentChecks - 10}
	if err := validateShapePolygonWithBudget(outer, holes, tight); err == nil {
		t.Fatal("超出多边形线段相交总预算应被拒绝")
	}
}

func TestShapeMeshGlobalBudgetAndBounds(t *testing.T) {
	shape := makeMinimalMeshShape()
	shape.Mesh.Normals = []float64{0, 101, 0, 0, 1, 0, 0, 1, 0}
	if validateTerrainShape("shape-mesh", shape) == nil {
		t.Fatal("越界法线应被拒绝")
	}
	shape.Mesh.Normals = []float64{0, 1, 0, 0, 1, 0, 0, 1, 0}
	shape.Mesh.UVs = []float64{0, 0, 1001, 0, 0, 1}
	if validateTerrainShape("shape-mesh", shape) == nil {
		t.Fatal("越界 UV 应被拒绝")
	}
	shape.Mesh.UVs = []float64{0, 0, 1, 0, 0, 1}
	if err := validateTerrainShape("shape-mesh", shape); err != nil {
		t.Fatalf("合法网格应通过: %v", err)
	}
	nearCap := &terrainShapeBudget{meshVertices: maxTotalShapeMeshVertices - 1}
	if validateTerrainShapeWithBudget("shape-mesh", shape, nearCap) == nil {
		t.Fatal("超出全局网格顶点上限应被拒绝")
	}
}

func TestShapeImportSourceGlbValidation(t *testing.T) {
	validJSON := `{"asset":{"version":"2.0"},"extensionsUsed":["KHR_materials_unlit"],"buffers":[{"byteLength":12}],"nodes":[{"name":"box"}]}`
	validGLB := buildTestGLB(t, validJSON, make([]byte, 12), nil)

	shape := makeMinimalMeshShape()
	shape.ImportSource = &terrainShapeImport{
		Name:   "chair.glb",
		Base64: base64.StdEncoding.EncodeToString(validGLB),
	}
	if err := validateTerrainShape("shape-mesh", shape); err != nil {
		t.Fatalf("合法 GLB v2 应通过: %v", err)
	}

	// 总解码字节预算超限。
	if validateTerrainShapeWithBudget("shape-mesh", shape, &terrainShapeBudget{importSourceBytes: maxTotalShapeImportSourceBytes}) == nil {
		t.Fatal("超出导入源总字节预算应被拒绝")
	}

	badNames := []string{
		"",
		".glb",
		"chair.exe",
		"../chair.glb",
		`dir\chair.glb`,
		"chair\x00.glb",
		"chair\u202e.glb",
		" chair.glb",
		strings.Repeat("a", 125) + ".glb", // 129 UTF-16 code units
		strings.Repeat("😀", 63) + ".glb",  // 63*2 + 4 = 130 UTF-16 code units
	}
	for _, name := range badNames {
		shape.ImportSource.Name = name
		if validateTerrainShape("shape-mesh", shape) == nil {
			t.Fatalf("非法文件名通过校验: %q", name)
		}
	}
	shape.ImportSource.Name = "chair.glb"

	badPayloads := map[string][]byte{
		"magic-only-garbage": []byte("glTFarbitrary-payload-data"),
		"trailing-polyglot":  buildTestGLB(t, `{"asset":{"version":"2.0"}}`, nil, []byte("HTML")),
		"wrong-version": func() []byte {
			b := append([]byte(nil), validGLB...)
			binary.LittleEndian.PutUint32(b[4:8], 1)
			return b
		}(),
		"wrong-length": func() []byte {
			b := append([]byte(nil), validGLB...)
			binary.LittleEndian.PutUint32(b[8:12], uint32(len(b)+4))
			return b
		}(),
		"external-buffer-uri": buildTestGLB(t, `{"asset":{"version":"2.0"},"buffers":[{"uri":"https://evil.example/a.bin","byteLength":4}]}`, nil, nil),
		"buffer-overflow-bin": buildTestGLB(t, `{"asset":{"version":"2.0"},"buffers":[{"byteLength":16}]}`, make([]byte, 4), nil),
		"has-images":          buildTestGLB(t, `{"asset":{"version":"2.0"},"images":[{"uri":"https://evil.example/a.png"}]}`, nil, nil),
		"has-animations":      buildTestGLB(t, `{"asset":{"version":"2.0"},"animations":[{}]}`, nil, nil),
		"has-camera":          buildTestGLB(t, `{"asset":{"version":"2.0"},"nodes":[{"camera":0}]}`, nil, nil),
		"unsupported-ext":     buildTestGLB(t, `{"asset":{"version":"2.0"},"extensionsUsed":["KHR_draco_mesh_compression"]}`, nil, nil),
		"required-ext":        buildTestGLB(t, `{"asset":{"version":"2.0"},"extensionsRequired":["KHR_materials_unlit"]}`, nil, nil),
	}
	for label, payload := range badPayloads {
		shape.ImportSource.Base64 = base64.StdEncoding.EncodeToString(payload)
		if validateTerrainShape("shape-mesh", shape) == nil {
			t.Fatalf("非法 GLB (%s) 通过校验", label)
		}
	}
}

func TestShapeRigHierarchyValidation(t *testing.T) {
	tf := `{"position":[0,0,0],"rotation":[0,0,0],"scale":[1,1,1]}`
	makeRigObj := func(objId, rigId, parent string) string {
		parentField := ""
		if parent != "" {
			parentField = fmt.Sprintf(`,"parent":"%s"`, parent)
		}
		return fmt.Sprintf(
			`{"id":"%s","kind":"object","presetId":"shape-box","variantSeed":0,"transform":%s,"shape":{"version":1,"parameters":{"width":1,"height":1,"depth":1,"bevel":0,"smooth":1},"style":{"color":"#ffffff","emissive":"#000000","roughness":0.5,"metalness":0,"opacity":1},"rig":{"id":"%s"%s,"kind":"hinge","pivot":[0,0,0],"axis":[0,1,0],"min":-90,"max":90,"value":0,"keys":[]}}}`,
			objId, tf, rigId, parentField,
		)
	}

	// 两个独立组合体复用相同的 rig.id 必须允许（同一预制体摆放两份的常见场景）。
	twoAssemblies := fmt.Sprintf(
		`{"platforms":[],"objects":[%s,%s,%s,%s],"assemblies":[{"id":"a1","kind":"assembly","name":"门1","memberIds":["o1","o2"],"transform":%s},{"id":"a2","kind":"assembly","name":"门2","memberIds":["o3","o4"],"transform":%s}]}`,
		makeRigObj("o1", "root", ""), makeRigObj("o2", "leaf", "root"),
		makeRigObj("o3", "root", ""), makeRigObj("o4", "leaf", "root"),
		tf, tf,
	)
	if _, err := validateState(json.RawMessage(twoAssemblies)); err != nil {
		t.Fatalf("不同组合体复用 rig.id 应允许: %v", err)
	}

	// 同一组合体内重复 rig.id 拒绝。
	dupRig := fmt.Sprintf(
		`{"platforms":[],"objects":[%s,%s],"assemblies":[{"id":"a1","kind":"assembly","name":"门","memberIds":["o1","o2"],"transform":%s}]}`,
		makeRigObj("o1", "dup", ""), makeRigObj("o2", "dup", ""), tf,
	)
	if _, err := validateState(json.RawMessage(dupRig)); err == nil {
		t.Fatal("同组合体重复 rig.id 应被拒绝")
	}

	// 同一组合体内父子成环拒绝。
	cycleRig := fmt.Sprintf(
		`{"platforms":[],"objects":[%s,%s],"assemblies":[{"id":"a1","kind":"assembly","name":"门","memberIds":["o1","o2"],"transform":%s}]}`,
		makeRigObj("o1", "a", "b"), makeRigObj("o2", "b", "a"), tf,
	)
	if _, err := validateState(json.RawMessage(cycleRig)); err == nil {
		t.Fatal("刚性机构成环应被拒绝")
	}

	// 悬空父节点拒绝。
	orphanRig := fmt.Sprintf(
		`{"platforms":[],"objects":[%s,%s],"assemblies":[{"id":"a1","kind":"assembly","name":"门","memberIds":["o1","o2"],"transform":%s}]}`,
		makeRigObj("o1", "a", "missing"), makeRigObj("o2", "b", ""), tf,
	)
	if _, err := validateState(json.RawMessage(orphanRig)); err == nil {
		t.Fatal("悬空 rig.parent 应被拒绝")
	}

	// 深度 32 通过、33 拒绝。
	buildChain := func(n int) []*terrainShapeRig {
		rigs := make([]*terrainShapeRig, n)
		for i := 0; i < n; i++ {
			parent := ""
			if i > 0 {
				parent = fmt.Sprintf("j%d", i-1)
			}
			rigs[i] = &terrainShapeRig{ID: fmt.Sprintf("j%d", i), Parent: parent}
		}
		return rigs
	}
	if err := validateShapeRigHierarchy(buildChain(maxShapeRigDepth)); err != nil {
		t.Fatalf("32 层机构链应通过: %v", err)
	}
	if err := validateShapeRigHierarchy(buildChain(maxShapeRigDepth + 1)); err == nil {
		t.Fatal("33 层机构链应被拒绝")
	}
}

func TestDisallowedControlBidiAndHashInRecordId(t *testing.T) {
	for _, badID := range []string{"bad#1", "bad\nid", "bad\x00id", "bad\u202eid", " leading"} {
		if err := validateTerrainRecordId(badID, map[string]struct{}{}); err == nil {
			t.Fatalf("非法记录 ID 通过校验: %q", badID)
		}
	}
	if err := validateTerrainRecordId("valid-id_01", map[string]struct{}{}); err != nil {
		t.Fatalf("合法记录 ID 被拒: %v", err)
	}
}

func TestHasRetiredBuildingDataAvoidsFalsePositives(t *testing.T) {
	if hasRetiredBuildingData(json.RawMessage(`{"objects":[{"id":"wall-door","presetId":"box","name":"我的白墙赤瓦小屋 · 新版"}]}`)) {
		t.Fatal("普通 ID 或子串名称不应误触发退役建筑迁移解析")
	}
	if !hasRetiredBuildingData(json.RawMessage(`{"objects":[{"id":"x","presetId":"wall-door"}]}`)) {
		t.Fatal("真实退役 presetId 应命中检测")
	}
	if !hasRetiredBuildingData(json.RawMessage(`{"assemblies":[{"name":"白墙赤瓦小屋 · 新"}]}`)) {
		t.Fatal("真实待更名组合名称应命中检测")
	}
}
