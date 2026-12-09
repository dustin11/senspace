package road

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"

	"senspace/domain"
	"senspace/domain/ds"
	road_domain "senspace/domain/planet/road"
	"senspace/pkg/bizerr"
	"senspace/service/planet/snapshot"

	"gorm.io/gorm"
)

// PublishedMeta 仅包含道路 ETag 校验与快照寻址所需的轻量列，避免扫描 longtext。
type PublishedMeta struct {
	SchemaVersion int
	Revision      int64
	ContentHash   string
	Found         bool
}

// CurrentSchemaVersion 返回当前道路结构版本。
func CurrentSchemaVersion() int {
	return currentSchemaVersion
}

// GetPublishedMeta 按主键只查道路轻量元数据列。
func GetPublishedMeta(planetId int) (*PublishedMeta, error) {
	if planetId <= 0 {
		return nil, bizerr.Parameter("planetId无效")
	}
	if domain.Db == nil {
		return nil, fmt.Errorf("planet road db not initialized")
	}
	var row struct {
		SchemaVersion int    `gorm:"column:schema_version"`
		Revision      int64  `gorm:"column:revision"`
		ContentHash   string `gorm:"column:content_hash"`
	}
	err := domain.Db.Model(&road_domain.Document{}).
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

// BuildPublishedETag 构造道路发布态 ETag。
func BuildPublishedETag(planetId, schemaVersion int, revision int64, contentHash string) string {
	return fmt.Sprintf(`"road-%d-%d-%d-%s"`, planetId, schemaVersion, revision, contentHash)
}

func roadSnapshotDir(planetId int) string {
	return filepath.Join(ds.PlanetTerrainSnapshotsRoot(), strconv.Itoa(planetId))
}

// SnapshotFileName 按版本与内容摘要生成不可变道路快照文件名。
func SnapshotFileName(schemaVersion int, revision int64, contentHash string) string {
	return fmt.Sprintf("road-v%d-r%d-%s.json.gz", schemaVersion, revision, contentHash)
}

// SnapshotRelURLPath 返回相对 /_internal/planet-terrain/ 的正斜杠路径。
func SnapshotRelURLPath(planetId, schemaVersion int, revision int64, contentHash string) string {
	return fmt.Sprintf("%d/%s", planetId, SnapshotFileName(schemaVersion, revision, contentHash))
}

// HasPublishedSnapshot 判断指定版本的预压缩道路快照是否已在磁盘就绪。
func HasPublishedSnapshot(planetId int, meta *PublishedMeta) bool {
	if meta == nil || !meta.Found || meta.Revision <= 0 || meta.SchemaVersion != currentSchemaVersion || meta.ContentHash == "" {
		return false
	}
	fullPath := filepath.Join(roadSnapshotDir(planetId), SnapshotFileName(meta.SchemaVersion, meta.Revision, meta.ContentHash))
	return snapshot.Exists(fullPath)
}

// WritePublishedSnapshot 原子落盘最新道路预压缩快照，并即时清理该星球旧版道路快照。
func WritePublishedSnapshot(planetId int, doc *DocumentResponse) error {
	if doc == nil || doc.Revision <= 0 || doc.ContentHash == "" {
		return nil
	}
	dir := roadSnapshotDir(planetId)
	fileName := SnapshotFileName(doc.SchemaVersion, doc.Revision, doc.ContentHash)
	if _, err := snapshot.WriteAPIResponseGzipAtomic(dir, fileName, doc); err != nil {
		return err
	}
	snapshot.PruneOldFiles(dir, "road-", fileName, snapshot.DefaultPruneGrace, snapshot.DefaultMaxKeep)
	return nil
}
