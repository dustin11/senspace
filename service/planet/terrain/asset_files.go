package terrain

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"senspace/domain"
	terrain_domain "senspace/domain/planet/terrain"
	"senspace/service/planet/snapshot"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 每个写事务只跟踪自己新建的文件，重试时复用内容完全相同的文件。
type assetWrites []string

func (files *assetWrites) write(dir, name string, raw []byte) error {
	path := filepath.Join(dir, name)
	if existing, err := os.ReadFile(path); err == nil {
		if !bytes.Equal(existing, raw) {
			return fmt.Errorf("资产文件名冲突: %s", name)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, err := snapshot.WriteRawBinaryAtomic(dir, name, raw); err != nil {
		return err
	}
	*files = append(*files, path)
	return nil
}

// 清理前重新锁定并核对当前记录，避免提交结果不确定、重试或同名重建时删掉正在使用的文件。
func reconcileAssetFiles(target terrain_domain.Asset, rollback assetWrites) error {
	dir, _ := assetStoragePathsForRow(target)
	slug := assetSlugFromRow(target)
	if !terrainAssetSlugPattern.MatchString(slug) {
		return fmt.Errorf("资产文件标识无效")
	}
	return domain.Db.Transaction(func(tx *gorm.DB) error {
		var rows []terrain_domain.Asset
		ids := []string{target.Id}
		if cid, kind, _, ok := ParseContinentAssetID(target.Id); ok && (kind == "pack" || kind == "model") {
			ids = []string{BuildContinentAssetID(cid, "pack", slug), BuildContinentAssetID(cid, "model", slug)}
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", ids).Find(&rows).Error; err != nil {
			return err
		}
		keep := map[string]bool{}
		var revision int64
		for _, row := range rows {
			revision = max(revision, row.Revision)
			for _, path := range []string{row.FilePath, row.Lod1FilePath, row.Lod2FilePath, row.Ktx2FilePath, row.NormalFilePath, row.DataFilePath} {
				if path != "" {
					keep[filepath.Base(path)] = true
				}
			}
		}
		if rollback != nil {
			var result error
			for _, path := range rollback {
				if !keep[filepath.Base(path)] {
					if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
						result = errors.Join(result, err)
					}
				}
			}
			return result
		}
		return pruneAssetVersions(dir, slug, revision, keep)
	})
}

// 清理失败不改变已提交的上传结果，下次更新同一资产时重试。
func finishAssetWrite(row terrain_domain.Asset, written assetWrites, err error) error {
	if err != nil {
		if len(written) == 0 {
			return err
		}
		return errors.Join(err, reconcileAssetFiles(row, written))
	}
	InvalidateDynamicAssetCache(row.Id)
	if cleanupErr := reconcileAssetFiles(row, nil); cleanupErr != nil {
		log.Printf("清理地形资产 %s 旧版本失败: %v", row.Id, cleanupErr)
	}
	return nil
}

// 从右侧完整解析版本、摘要和扩展名，避免 oak 的清理范围覆盖 oak-red 等同目录资产。
var assetVersionPattern = regexp.MustCompile("^([a-z][a-z0-9-]{0,47})-r([1-9][0-9]*)-([a-f0-9]{16})[.][a-z0-9]+([.][a-z0-9]+)*$")

func pruneAssetVersions(dir, slug string, revision int64, keep map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-snapshot.DefaultPruneGrace)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || keep[entry.Name()] {
			continue
		}
		parts := assetVersionPattern.FindStringSubmatch(entry.Name())
		if parts == nil || parts[1] != slug {
			continue
		}
		rev, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			return err
		}
		if revision > 0 {
			if rev > revision {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if rev > revision-snapshot.DefaultMaxKeep && info.ModTime().After(cutoff) {
				continue
			}
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
