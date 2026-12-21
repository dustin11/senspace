package terrain

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"senspace/domain"
	"senspace/domain/ds"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/domain/task"
	"senspace/pkg/bizerr"
	"senspace/service/planet/snapshot"
	"senspace/service/task_service"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	terrainAssetOptimizeBizType = "terrain_asset"

	// 低于此三角面数的手工精简模型不做减面，仅做 LOD0 meshopt 缓冲压缩，避免破坏轮廓。
	minTrianglesForDecimation = 1500
	lod1SimplifyRatio         = "0.40"
	lod1SimplifyErrorCap      = "0.015"
	lod2SimplifyRatio         = "0.18"
	lod2SimplifyErrorCap      = "0.035"
	collisionTargetTriangles  = 480
	collisionSimplifyErrorCap = "0.015"

	optimizeToolTimeout = 45 * time.Second
)

type terrainAssetOptimizePayload struct {
	AssetId  string `json:"assetId"`
	Revision int64  `json:"revision"`
	AuthorId uint64 `json:"authorId"`
}

// ModelOptimizeResult 保存 gltfpack 三档优化输出与统一视觉碰撞网格。
type ModelOptimizeResult struct {
	Lod0Bytes     []byte
	Lod0Hash      string
	Lod0Triangles int
	Lod0Vertices  int
	Lod1Bytes     []byte
	Lod1Triangles int
	Lod2Bytes     []byte
	Lod2Triangles int
	Decimated     bool
	CollisionMesh *AssetCollisionMesh
}

// TextureOptimizeResult 保存 ktx 编码后的 BasisU KTX2 二进制结果。
type TextureOptimizeResult struct {
	Ktx2Bytes   []byte
	AlreadyKtx2 bool
	Skipped     bool
	SkipReason  string
}

func init() {
	task_service.RegisterHandler(task.TypeTerrainAssetOptimize, runTerrainAssetOptimizeTask)
	task_service.RegisterDeleteHandler(task.TypeTerrainAssetOptimize, deleteTerrainAssetOptimizeTask)
	task_service.RegisterAccessChecker(task.TypeTerrainAssetOptimize, checkTerrainAssetOptimizeAccess)
}

// ResolveGltfpackExecutable 定位原生 gltfpack 可执行文件（环境变量 -> PATH -> 工作区工具缓存）。
func ResolveGltfpackExecutable() string {
	return resolveTerrainToolBinary(
		"TERRAIN_GLTFPACK_BIN",
		"gltfpack",
		[]string{
			"/opt/terrain-tools/bin/gltfpack",
			"../.ldev-tools/terrain-tools/bin/gltfpack",
			".ldev-tools/terrain-tools/bin/gltfpack",
		},
	)
}

// ResolveKtxExecutable 定位 KTX-Software ktx 可执行文件（环境变量 -> PATH -> 工作区工具缓存）。
func ResolveKtxExecutable() string {
	return resolveTerrainToolBinary(
		"TERRAIN_KTX_BIN",
		"ktx",
		[]string{
			"/opt/terrain-tools/bin/ktx",
			"../.ldev-tools/terrain-tools/bin/ktx",
			".ldev-tools/terrain-tools/bin/ktx",
			"../senspace-web/.cache/ktx-tools/KTX-Software-4.4.2-Linux-x86_64/bin/ktx",
		},
	)
}

func resolveTerrainToolBinary(envKey, cmdName string, fallbacks []string) string {
	if custom := strings.TrimSpace(os.Getenv(envKey)); custom != "" {
		if info, err := os.Stat(custom); err == nil && !info.IsDir() {
			return custom
		}
	}
	if found, err := exec.LookPath(cmdName); err == nil && found != "" {
		return found
	}
	for _, candidate := range fallbacks {
		abs, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if info, err := os.Stat(abs); err == nil && !info.IsDir() {
			return abs
		}
	}
	return ""
}

func enqueueTerrainAssetOptimizeTask(row terrain_domain.Asset) error {
	if domain.Db == nil || row.Id == "" {
		return nil
	}
	taskKey := fmt.Sprintf("%s:r%d", row.Id, row.Revision)
	_, err := task_service.Enqueue(task_service.EnqueueRequest{
		TaskType:      task.TypeTerrainAssetOptimize,
		TaskKey:       taskKey,
		BizType:       terrainAssetOptimizeBizType,
		BizId:         row.Revision,
		BizName:       row.Name,
		DedupeKey:     "terrain-asset-opt:" + taskKey,
		SourceVersion: strconv.FormatInt(row.Revision, 10),
		Payload: terrainAssetOptimizePayload{
			AssetId:  row.Id,
			Revision: row.Revision,
			AuthorId: row.AuthorId,
		},
		Priority: 80,
		MaxRetry: 2,
	})
	return err
}

func deleteTerrainAssetOptimizeTask(_ *task.AsyncTask) error {
	return nil
}

func checkTerrainAssetOptimizeAccess(item *task.AsyncTask, userId uint64) error {
	var payload terrainAssetOptimizePayload
	if item != nil && strings.TrimSpace(item.PayloadJson) != "" {
		_ = json.Unmarshal([]byte(item.PayloadJson), &payload)
	}
	if payload.AuthorId != 0 && payload.AuthorId != userId {
		return bizerr.Forbidden("仅资产原作者可操作该优化任务")
	}
	return nil
}

func runTerrainAssetOptimizeTask(item *task.AsyncTask) error {
	if item == nil || domain.Db == nil {
		return nil
	}
	var payload terrainAssetOptimizePayload
	if err := json.Unmarshal([]byte(item.PayloadJson), &payload); err != nil || payload.AssetId == "" {
		return fmt.Errorf("%w: 动态资产优化任务载荷无效", task_service.ErrPermanentFailure)
	}

	var row terrain_domain.Asset
	err := domain.Db.Where("id = ?", payload.AssetId).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if row.Revision != payload.Revision || row.Status != AssetStatusReady {
		return nil
	}

	// 标记处理中状态（按 revision 守卫，防止覆盖新版本）。
	_ = domain.Db.Model(&terrain_domain.Asset{}).
		Where("id = ? AND revision = ?", row.Id, row.Revision).
		Updates(map[string]any{
			"optimize_status": AssetOptimizeStatusProcessing,
			"optimize_error":  "",
		}).Error

	relPath := strings.TrimLeft(filepath.ToSlash(row.FilePath), "/")
	fullInputPath := filepath.Join(ds.TerrainAssetsRoot(), filepath.FromSlash(relPath))
	if !snapshot.Exists(fullInputPath) {
		markAssetOptimizeStatus(row.Id, row.Revision, AssetOptimizeStatusFailed, "源资产文件缺失")
		return fmt.Errorf("%w: 源资产文件缺失", task_service.ErrPermanentFailure)
	}

	switch row.Kind {
	case AssetKindModel:
		return runModelOptimizeForRow(row, fullInputPath)
	case AssetKindTexture:
		return runTextureOptimizeForRow(row, fullInputPath)
	default:
		markAssetOptimizeStatus(row.Id, row.Revision, AssetOptimizeStatusSkipped, "")
		return nil
	}
}

func runModelOptimizeForRow(row terrain_domain.Asset, fullInputPath string) error {
	gltfpackBin := ResolveGltfpackExecutable()
	if gltfpackBin == "" {
		markAssetOptimizeStatus(row.Id, row.Revision, AssetOptimizeStatusSkipped, "gltfpack 未安装，保留原始合规 GLB")
		return nil
	}
	res, err := OptimizeModelGLB(gltfpackBin, fullInputPath, row.TriangleCount)
	if err != nil {
		markAssetOptimizeStatus(row.Id, row.Revision, AssetOptimizeStatusFailed, truncateOptimizeErr(err))
		return fmt.Errorf("%w: %v", task_service.ErrPermanentFailure, err)
	}

	slug := assetSlugFromRow(row)
	dir, relDir := assetStoragePathsForRow(row)
	keepFiles := map[string]struct{}{}

	newFilePath := row.FilePath
	newFileBytes := row.FileBytes
	newContentHash := row.ContentHash
	newTriangles := row.TriangleCount
	newVertices := row.VertexCount
	if len(res.Lod0Bytes) > 0 && len(res.Lod0Bytes) < row.FileBytes {
		lod0Name := assetFileName(slug, row.Revision, res.Lod0Hash, "glb")
		if _, werr := snapshot.WriteRawBinaryAtomic(dir, lod0Name, res.Lod0Bytes); werr != nil {
			return werr
		}
		newFilePath = relDir + "/" + lod0Name
		newFileBytes = len(res.Lod0Bytes)
		newContentHash = res.Lod0Hash
		newTriangles = res.Lod0Triangles
		newVertices = res.Lod0Vertices
	}
	keepFiles[filepath.Base(newFilePath)] = struct{}{}

	var lod1Path, lod2Path string
	if len(res.Lod1Bytes) > 0 {
		lod1Name := assetVariantFileName(slug, row.Revision, newContentHash, "lod1.glb")
		if _, werr := snapshot.WriteRawBinaryAtomic(dir, lod1Name, res.Lod1Bytes); werr != nil {
			return werr
		}
		lod1Path = relDir + "/" + lod1Name
		keepFiles[lod1Name] = struct{}{}
	}
	if len(res.Lod2Bytes) > 0 {
		lod2Name := assetVariantFileName(slug, row.Revision, newContentHash, "lod2.glb")
		if _, werr := snapshot.WriteRawBinaryAtomic(dir, lod2Name, res.Lod2Bytes); werr != nil {
			return werr
		}
		lod2Path = relDir + "/" + lod2Name
		keepFiles[lod2Name] = struct{}{}
	}

	err = domain.Db.Transaction(func(tx *gorm.DB) error {
		var current terrain_domain.Asset
		if ferr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", row.Id).First(&current).Error; ferr != nil {
			return ferr
		}
		if current.Revision != row.Revision {
			return nil
		}
		current.FilePath = newFilePath
		current.FileBytes = newFileBytes
		current.ContentHash = newContentHash
		current.TriangleCount = newTriangles
		current.VertexCount = newVertices
		current.Lod1FilePath = lod1Path
		current.Lod2FilePath = lod2Path
		current.Lod1Triangles = res.Lod1Triangles
		current.Lod2Triangles = res.Lod2Triangles
		if res.CollisionMesh != nil {
			var collision AssetCollisionDescriptor
			if current.CollisionJson != "" {
				_ = json.Unmarshal([]byte(current.CollisionJson), &collision)
			}
			meshCopy := *res.CollisionMesh
			meshCopy.Landable = collision.SupportSurface
			meshCopy.HollowShell = boolPtr(!collision.SupportSurface)
			collision.Kind = "mesh"
			collision.Mesh = &meshCopy
			if encoded, cerr := json.Marshal(collision); cerr == nil {
				current.CollisionJson = string(encoded)
			}
		}
		current.OptimizeStatus = AssetOptimizeStatusReady
		current.OptimizeError = ""
		current.UpdatedAt = time.Now()
		return tx.Save(&current).Error
	})
	if err != nil {
		return err
	}
	snapshot.PruneOldFilesKeepSet(dir, slug+"-r", "", keepFiles, snapshot.DefaultPruneGrace, 0)
	InvalidateDynamicAssetCache(row.Id)
	return nil
}

func runTextureOptimizeForRow(row terrain_domain.Asset, fullInputPath string) error {
	ktxBin := ResolveKtxExecutable()
	if ktxBin == "" {
		markAssetOptimizeStatus(row.Id, row.Revision, AssetOptimizeStatusSkipped, "ktx 工具未安装，保留原始合规贴图")
		return nil
	}
	res, err := OptimizeTextureToKTX2(ktxBin, fullInputPath, row.Format)
	if err != nil {
		markAssetOptimizeStatus(row.Id, row.Revision, AssetOptimizeStatusFailed, truncateOptimizeErr(err))
		return fmt.Errorf("%w: %v", task_service.ErrPermanentFailure, err)
	}
	if res.Skipped {
		markAssetOptimizeStatus(row.Id, row.Revision, AssetOptimizeStatusSkipped, res.SkipReason)
		return nil
	}

	slug := assetSlugFromRow(row)
	dir, relDir := assetStoragePathsForRow(row)
	keepFiles := map[string]struct{}{
		filepath.Base(row.FilePath): {},
	}
	if row.NormalFilePath != "" {
		keepFiles[filepath.Base(row.NormalFilePath)] = struct{}{}
	}
	ktx2RelPath := row.FilePath
	if !res.AlreadyKtx2 && len(res.Ktx2Bytes) > 0 {
		ktx2Name := assetVariantFileName(slug, row.Revision, row.ContentHash, "uastc.ktx2")
		if _, werr := snapshot.WriteRawBinaryAtomic(dir, ktx2Name, res.Ktx2Bytes); werr != nil {
			return werr
		}
		ktx2RelPath = relDir + "/" + ktx2Name
		keepFiles[ktx2Name] = struct{}{}
	}

	// 若附带了非 KTX2 的法线贴图，以线性色彩空间同步转为 BasisU UASTC KTX2（保留通道精度不破坏法线方向）。
	normalRelPath := row.NormalFilePath
	if row.NormalFilePath != "" {
		normClean := strings.TrimLeft(filepath.ToSlash(row.NormalFilePath), "/")
		normFull := filepath.Join(ds.TerrainAssetsRoot(), filepath.FromSlash(normClean))
		normFmt := strings.TrimPrefix(strings.ToLower(filepath.Ext(normClean)), ".")
		if normFmt == "jpeg" {
			normFmt = "jpg"
		}
		if normFmt != "ktx2" && snapshot.Exists(normFull) {
			if normRes, nerr := OptimizeTextureToKTX2WithMode(ktxBin, normFull, normFmt, true); nerr == nil && normRes != nil && !normRes.Skipped && len(normRes.Ktx2Bytes) > 0 {
				normKtxName := assetVariantFileName(slug, row.Revision, row.ContentHash, "normal.uastc.ktx2")
				if _, nwerr := snapshot.WriteRawBinaryAtomic(dir, normKtxName, normRes.Ktx2Bytes); nwerr == nil {
					normalRelPath = relDir + "/" + normKtxName
					keepFiles[normKtxName] = struct{}{}
				}
			}
		}
	}

	err = domain.Db.Transaction(func(tx *gorm.DB) error {
		var current terrain_domain.Asset
		if ferr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", row.Id).First(&current).Error; ferr != nil {
			return ferr
		}
		if current.Revision != row.Revision {
			return nil
		}
		current.Ktx2FilePath = ktx2RelPath
		if normalRelPath != "" {
			current.NormalFilePath = normalRelPath
		}
		current.OptimizeStatus = AssetOptimizeStatusReady
		current.OptimizeError = ""
		current.UpdatedAt = time.Now()
		return tx.Save(&current).Error
	})
	if err != nil {
		return err
	}
	snapshot.PruneOldFilesKeepSet(dir, slug+"-r", "", keepFiles, snapshot.DefaultPruneGrace, 0)
	InvalidateDynamicAssetCache(row.Id)
	return nil
}

// OptimizeModelGLB 使用原生 gltfpack 对模型执行 LOD0 meshopt 压缩及 LOD1(~40%) / LOD2(~18%) 锁边界自动减面。
func OptimizeModelGLB(gltfpackBin, inputPath string, sourceTriangles int) (*ModelOptimizeResult, error) {
	workDir, err := os.MkdirTemp("", "terrain-opt-glb-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	result := &ModelOptimizeResult{}

	// 1. LOD0：无损保留网格拓扑，执行 meshopt 缓冲压缩，并保留节点名称与 extras。
	lod0Path := filepath.Join(workDir, "lod0.glb")
	if err := runToolCommand(gltfpackBin, "-i", inputPath, "-o", lod0Path, "-cc", "-kn", "-ke"); err != nil {
		return nil, fmt.Errorf("gltfpack LOD0 压缩失败: %w", err)
	}
	lod0Raw, err := os.ReadFile(lod0Path)
	if err != nil {
		return nil, err
	}
	lod0Insp, err := ValidateGLBAsset(lod0Raw, false)
	if err != nil {
		return nil, fmt.Errorf("LOD0 产物校验失败: %w", err)
	}
	sum := sha256.Sum256(lod0Raw)
	result.Lod0Bytes = lod0Raw
	result.Lod0Hash = hex.EncodeToString(sum[:])
	result.Lod0Triangles = lod0Insp.TriangleCount
	result.Lod0Vertices = lod0Insp.VertexCount

	effectiveSourceTriangles := sourceTriangles
	if effectiveSourceTriangles <= 0 {
		effectiveSourceTriangles = lod0Insp.TriangleCount
	}
	// 2. LOD1 / LOD2：小型精简手工模型跳过渲染减面，防止破坏锐边和细节。
	if effectiveSourceTriangles >= minTrianglesForDecimation {
		// LOD1（~40% 面数，锁边界 + 几何误差上限 1.5%）。
		lod1Path := filepath.Join(workDir, "lod1.glb")
		if err := runToolCommand(
			gltfpackBin,
			"-i", inputPath,
			"-o", lod1Path,
			"-si", lod1SimplifyRatio,
			"-se", lod1SimplifyErrorCap,
			"-slb", "-cc", "-kn", "-ke",
		); err == nil {
			if raw, rerr := os.ReadFile(lod1Path); rerr == nil {
				if insp, verr := ValidateGLBAsset(raw, false); verr == nil &&
					insp.TriangleCount > 0 && insp.TriangleCount < effectiveSourceTriangles {
					result.Lod1Bytes = raw
					result.Lod1Triangles = insp.TriangleCount
					result.Decimated = true
				}
			}
		}

		// LOD2（~18% 面数，锁边界 + 几何误差上限 3.5%）。
		lod2Path := filepath.Join(workDir, "lod2.glb")
		if err := runToolCommand(
			gltfpackBin,
			"-i", inputPath,
			"-o", lod2Path,
			"-si", lod2SimplifyRatio,
			"-se", lod2SimplifyErrorCap,
			"-slb", "-cc", "-kn", "-ke",
		); err == nil {
			if raw, rerr := os.ReadFile(lod2Path); rerr == nil {
				if insp, verr := ValidateGLBAsset(raw, false); verr == nil &&
					insp.TriangleCount > 0 &&
					(result.Lod1Triangles == 0 || insp.TriangleCount < result.Lod1Triangles) &&
					insp.TriangleCount < effectiveSourceTriangles {
					result.Lod2Bytes = raw
					result.Lod2Triangles = insp.TriangleCount
					result.Decimated = true
				}
			}
		}
	}

	// 3. 统一视觉碰撞网格：以 -noq 输出未量化标准缓冲并锁边界减面，确保用户/AI 上传建筑具备真实视觉形状碰撞。
	collisionPath := filepath.Join(workDir, "collision.glb")
	collisionArgs := []string{"-i", inputPath, "-o", collisionPath, "-noq"}
	if effectiveSourceTriangles > collisionTargetTriangles {
		ratio := float64(collisionTargetTriangles) / float64(effectiveSourceTriangles)
		if ratio < 0.05 {
			ratio = 0.05
		}
		collisionArgs = append(
			collisionArgs,
			"-si", strconv.FormatFloat(ratio, 'f', 3, 64),
			"-se", collisionSimplifyErrorCap,
			"-slb",
		)
	}
	if err := runToolCommand(gltfpackBin, collisionArgs...); err == nil {
		if colRaw, rerr := os.ReadFile(collisionPath); rerr == nil {
			if mesh, merr := ExtractGLBCollisionMesh(colRaw, defaultMaxCollisionMeshTriangles); merr == nil {
				result.CollisionMesh = mesh
			}
		}
	}

	return result, nil
}

// OptimizeTextureToKTX2 使用 KTX-Software ktx CLI 将 sRGB 底色 PNG/JPEG/未压缩 KTX2 转码为带 mipmap 的 BasisU UASTC+Zstd KTX2。
func OptimizeTextureToKTX2(ktxBin, inputPath, format string) (*TextureOptimizeResult, error) {
	return OptimizeTextureToKTX2WithMode(ktxBin, inputPath, format, false)
}

// OptimizeTextureToKTX2WithMode 支持按 sRGB 底色或 linear 线性法线模式将贴图编码为带 mipmap 的 BasisU UASTC+Zstd KTX2。
func OptimizeTextureToKTX2WithMode(ktxBin, inputPath, format string, linear bool) (*TextureOptimizeResult, error) {
	workDir, err := os.MkdirTemp("", "terrain-opt-ktx-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	switch strings.ToLower(strings.TrimSpace(format)) {
	case "ktx2":
		raw, err := os.ReadFile(inputPath)
		if err != nil {
			return nil, err
		}
		if len(raw) >= 16 && binary.LittleEndian.Uint32(raw[12:16]) == 0 {
			return &TextureOptimizeResult{Ktx2Bytes: raw, AlreadyKtx2: true}, nil
		}
		outPath := filepath.Join(workDir, "out.ktx2")
		if err := runToolCommand(
			ktxBin, "encode",
			"--codec", "uastc",
			"--uastc-quality", "2",
			"--uastc-rdo", "--uastc-rdo-l", "1.0",
			"--zstd", "10",
			inputPath, outPath,
		); err != nil {
			return nil, fmt.Errorf("ktx encode 失败: %w", err)
		}
		return validateEncodedKtx2File(outPath)

	case "png", "jpg":
		pngInput := inputPath
		if format == "jpg" {
			// JPEG 先用 Go 标准库解码为无损 PNG，供 ktx create 稳定读取。
			file, err := os.Open(inputPath)
			if err != nil {
				return nil, err
			}
			img, _, decErr := image.Decode(file)
			_ = file.Close()
			if decErr != nil {
				return nil, fmt.Errorf("JPEG 解码失败: %w", decErr)
			}
			pngInput = filepath.Join(workDir, "input.png")
			outFile, err := os.Create(pngInput)
			if err != nil {
				return nil, err
			}
			encErr := png.Encode(outFile, img)
			_ = outFile.Close()
			if encErr != nil {
				return nil, fmt.Errorf("临时 PNG 编码失败: %w", encErr)
			}
		}
		outPath := filepath.Join(workDir, "out.ktx2")
		vkFormat := "R8G8B8A8_SRGB"
		tfName := "srgb"
		if linear {
			vkFormat = "R8G8B8A8_UNORM"
			tfName = "linear"
		}
		if err := runToolCommand(
			ktxBin, "create",
			"--format", vkFormat,
			"--assign-tf", tfName,
			"--generate-mipmap",
			"--encode", "uastc",
			"--uastc-quality", "2",
			"--uastc-rdo", "--uastc-rdo-l", "1.0",
			"--zstd", "10",
			pngInput, outPath,
		); err != nil {
			return nil, fmt.Errorf("ktx create 失败: %w", err)
		}
		return validateEncodedKtx2File(outPath)

	case "webp":
		return &TextureOptimizeResult{
			Skipped:    true,
			SkipReason: "WebP 已压缩，保留原格式分发",
		}, nil

	default:
		return &TextureOptimizeResult{
			Skipped:    true,
			SkipReason: "跳过不支持转码的贴图格式",
		}, nil
	}
}

func validateEncodedKtx2File(outPath string) (*TextureOptimizeResult, error) {
	encoded, err := os.ReadFile(outPath)
	if err != nil {
		return nil, err
	}
	if _, err := ValidateTextureAsset(encoded); err != nil {
		return nil, fmt.Errorf("KTX2 产物校验失败: %w", err)
	}
	if len(encoded) < 16 || binary.LittleEndian.Uint32(encoded[12:16]) != 0 {
		return nil, fmt.Errorf("KTX2 产物未正确启用 BasisU 超压缩")
	}
	return &TextureOptimizeResult{Ktx2Bytes: encoded}, nil
}

func runToolCommand(bin string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), optimizeToolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("%v (%s)", err, msg)
		}
		return err
	}
	return nil
}

func assetVariantFileName(slug string, revision int64, contentHash, variantSuffix string) string {
	shortHash := contentHash
	if len(shortHash) > 16 {
		shortHash = shortHash[:16]
	}
	return fmt.Sprintf("%s-r%d-%s.%s", slug, revision, shortHash, variantSuffix)
}

func markAssetOptimizeStatus(id string, revision int64, status, errMsg string) {
	if domain.Db == nil {
		return
	}
	_ = domain.Db.Model(&terrain_domain.Asset{}).
		Where("id = ? AND revision = ?", id, revision).
		Updates(map[string]any{
			"optimize_status": status,
			"optimize_error":  errMsg,
			"updated_at":      time.Now(),
		}).Error
}

func truncateOptimizeErr(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 500 {
		return msg[:500]
	}
	return msg
}
