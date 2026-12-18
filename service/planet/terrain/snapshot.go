package terrain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"senspace/domain"
	"senspace/domain/ds"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/pkg/bizerr"
	"senspace/service/planet/snapshot"

	"gorm.io/gorm"
)

const (
	// 地形历史快照保留时长，用于落后草稿保存时自动三方合并。
	terrainSnapshotHistoryGrace = 30 * 24 * time.Hour
	// 单星球磁盘保留的地形快照份数上限（含当前最新版）。
	terrainSnapshotHistoryMaxKeep = 20
	// 读取历史地形快照解压后的安全体积上限（展开物件数组后的完整 JSON 信封）。
	maxTerrainSnapshotUncompressedBytes = 32 * 1024 * 1024
)

// PublishedMeta 仅包含 ETag 判定与快照寻址所需的轻量列，避免每次读库扫描大体积 longtext。
type PublishedMeta struct {
	SchemaVersion int
	Revision      int64
	ContentHash   string
	Found         bool
}

// CurrentSchemaVersion 返回当前地形发布结构版本。
func CurrentSchemaVersion() int {
	return currentSchemaVersion
}

// GetPublishedMeta 按主键只查轻量元数据列，供 304 校验与 Nginx X-Accel-Redirect 快照寻址。
func GetPublishedMeta(planetId int) (*PublishedMeta, error) {
	if planetId <= 0 {
		return nil, bizerr.Parameter("planetId无效")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("planet terrain db not initialized")
	}
	var row struct {
		SchemaVersion int    `gorm:"column:schema_version"`
		Revision      int64  `gorm:"column:revision"`
		ContentHash   string `gorm:"column:content_hash"`
	}
	err := domain.Db.Model(&terrain_domain.Document{}).
		Select("schema_version", "revision", "content_hash").
		Where("planet_id = ?", planetId).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		hash := sha256.Sum256(emptyState)
		return &PublishedMeta{
			SchemaVersion: currentSchemaVersion,
			Revision:      0,
			ContentHash:   hex.EncodeToString(hash[:]),
			Found:         false,
		}, nil
	}
	if err != nil {
		return nil, err
	}
	return &PublishedMeta{
		SchemaVersion: row.SchemaVersion,
		Revision:      row.Revision,
		ContentHash:   row.ContentHash,
		Found:         true,
	}, nil
}

// BuildPublishedETag 构造与前端 planetTerrainApi.revalidate 一致的地形 ETag。
func BuildPublishedETag(planetId, schemaVersion int, revision int64, contentHash string) string {
	return fmt.Sprintf(`"terrain-%d-%d-%d-%s"`, planetId, schemaVersion, revision, contentHash)
}

func terrainSnapshotDir(planetId int) string {
	return filepath.Join(ds.PlanetTerrainSnapshotsRoot(), strconv.Itoa(planetId))
}

// SnapshotFileName 按版本与内容摘要生成不可变快照文件名（绝不原地覆盖同名文件）。
func SnapshotFileName(schemaVersion int, revision int64, contentHash string) string {
	return fmt.Sprintf("terrain-v%d-r%d-%s.json.gz", schemaVersion, revision, contentHash)
}

// SnapshotRelURLPath 返回相对 /_internal/planet-terrain/ 的正斜杠路径。
func SnapshotRelURLPath(planetId, schemaVersion int, revision int64, contentHash string) string {
	return fmt.Sprintf("%d/%s", planetId, SnapshotFileName(schemaVersion, revision, contentHash))
}

// HasPublishedSnapshot 判断指定版本的预压缩地形快照是否已在磁盘就绪。
func HasPublishedSnapshot(planetId int, meta *PublishedMeta) bool {
	if meta == nil || !meta.Found || meta.Revision <= 0 || meta.SchemaVersion != currentSchemaVersion || meta.ContentHash == "" {
		return false
	}
	fullPath := filepath.Join(terrainSnapshotDir(planetId), SnapshotFileName(meta.SchemaVersion, meta.Revision, meta.ContentHash))
	return snapshot.Exists(fullPath)
}

// WritePublishedSnapshot 原子落盘最新地形预压缩快照，并按数量与保留周期清理超限旧快照。
func WritePublishedSnapshot(planetId int, doc *DocumentResponse) error {
	if doc == nil || doc.Revision <= 0 || doc.ContentHash == "" {
		return nil
	}
	dir := terrainSnapshotDir(planetId)
	fileName := SnapshotFileName(doc.SchemaVersion, doc.Revision, doc.ContentHash)
	if _, err := snapshot.WriteAPIResponseGzipAtomic(dir, fileName, doc); err != nil {
		return err
	}
	snapshot.PruneOldFiles(dir, "terrain-", fileName, terrainSnapshotHistoryGrace, terrainSnapshotHistoryMaxKeep)
	return nil
}

// parseTerrainSnapshotFileName 解析 terrain-v{schema}-r{revision}-{hash}.json.gz 文件名。
func parseTerrainSnapshotFileName(name string) (schemaVersion int, revision int64, ok bool) {
	if !strings.HasPrefix(name, "terrain-v") || !strings.HasSuffix(name, ".json.gz") {
		return 0, 0, false
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(name, "terrain-v"), ".json.gz")
	schemaStr, rest, found := strings.Cut(trimmed, "-r")
	if !found || schemaStr == "" || rest == "" {
		return 0, 0, false
	}
	revStr, hashStr, found := strings.Cut(rest, "-")
	if !found || revStr == "" || hashStr == "" {
		return 0, 0, false
	}
	parsedSchema, err := strconv.Atoi(schemaStr)
	if err != nil || parsedSchema <= 0 {
		return 0, 0, false
	}
	parsedRev, err := strconv.ParseInt(revStr, 10, 64)
	if err != nil || parsedRev <= 0 {
		return 0, 0, false
	}
	return parsedSchema, parsedRev, true
}

// LoadPublishedSnapshotStateByRevision 按修订号读取该星球磁盘上的历史地形快照并解码为地形状态。
func LoadPublishedSnapshotStateByRevision(planetId int, revision int64) (*terrainState, bool, error) {
	if planetId <= 0 || revision <= 0 {
		return nil, false, nil
	}
	dir := terrainSnapshotDir(planetId)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	bestName := ""
	bestSchema := 0
	var bestModTime time.Time
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		schema, rev, ok := parseTerrainSnapshotFileName(entry.Name())
		if !ok || rev != revision {
			continue
		}
		info, statErr := entry.Info()
		if statErr != nil {
			continue
		}
		if bestName == "" || schema > bestSchema || (schema == bestSchema && info.ModTime().After(bestModTime)) {
			bestName = entry.Name()
			bestSchema = schema
			bestModTime = info.ModTime()
		}
	}
	if bestName == "" {
		return nil, false, nil
	}
	raw, err := snapshot.ReadGzip(filepath.Join(dir, bestName), maxTerrainSnapshotUncompressedBytes)
	if err != nil {
		return nil, false, fmt.Errorf("read terrain snapshot r%d: %w", revision, err)
	}
	var envelope struct {
		Data *DocumentResponse `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, false, fmt.Errorf("decode terrain snapshot envelope r%d: %w", revision, err)
	}
	doc := envelope.Data
	if doc == nil {
		var direct DocumentResponse
		if err := json.Unmarshal(raw, &direct); err != nil || len(direct.State) == 0 {
			return nil, false, fmt.Errorf("terrain snapshot r%d missing document payload", revision)
		}
		doc = &direct
	}
	if doc.Revision != revision || len(doc.State) == 0 {
		return nil, false, fmt.Errorf("terrain snapshot r%d metadata mismatch", revision)
	}
	state, err := decodeStoredTerrainState(doc.State)
	if err != nil {
		return nil, false, fmt.Errorf("decode terrain snapshot state r%d: %w", revision, err)
	}
	return state, true, nil
}

// decodeStoredTerrainState 宽容解码已持久化的地形状态（兼容旧版快照中已退役的可选字段）。
func decodeStoredTerrainState(raw json.RawMessage) (*terrainState, error) {
	expanded, _, err := expandTerrainObjectBlock(raw)
	if err != nil {
		return nil, err
	}
	var state terrainState
	if err := json.Unmarshal(expanded, &state); err != nil {
		return nil, err
	}
	ensureTerrainStateSlices(&state)
	return &state, nil
}
