package d_util

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"senspace/domain/ds"
	"senspace/domain/planet/terrain"
)

// ReadOfficialContinent 在启动时读取官方发布包。目录接口始终读登记表。
func ReadOfficialContinent() (terrain.Continent, error) {
	return ValidateOfficialPack(filepath.Join(ds.TerrainContinentsRoot(), "1"))
}

// ValidateOfficialPack 校验完整发布目录、清单摘要、世界模板和各档资源内容。
func ValidateOfficialPack(root string) (terrain.Continent, error) {
	row := terrain.OfficialContinent()
	info, err := os.Lstat(root)
	if err != nil {
		return row, err
	}
	if !info.IsDir() {
		return row, fmt.Errorf("官方大陆目录无效")
	}
	raw, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if err != nil {
		return row, err
	}
	var manifest struct {
		ContinentId, Code, Origin, ContentHash string
		Revision                               int64
		WorldTemplate                          map[string]any
		Data                                   map[string]struct{ Url, ContentHash string }
		Packs                                  map[string]struct {
			PackId          string
			Lods, LodHashes []string
		}
		Materials map[string]struct{ BaseColorUrl, NormalUrl, Ktx2Url, ContentHash, NormalHash string }
	}
	if err = json.Unmarshal(raw, &manifest); err != nil {
		return row, err
	}
	key, _ := manifest.WorldTemplate["packageDataKey"].(string)
	data, ok := manifest.Data[key]
	if manifest.ContinentId != "1" || manifest.Code != *row.Code || manifest.Origin != row.Origin || manifest.Revision < 1 || manifest.ContentHash == "" || !ok || data.Url == "" || data.ContentHash == "" {
		return row, fmt.Errorf("官方大陆 1 清单或世界模板无效")
	}
	// 导出器按插入顺序序列化正文，摘要为最后一个字段。压缩空白时保留原始数值精度与键顺序。
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return row, err
	}
	suffix := []byte(`,"contentHash":"` + manifest.ContentHash + `"}`)
	if !bytes.HasSuffix(compact.Bytes(), suffix) {
		return row, fmt.Errorf("官方大陆清单摘要格式错误")
	}
	body := append(bytes.TrimSuffix(compact.Bytes(), suffix), '}')
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:16]) != manifest.ContentHash {
		return row, fmt.Errorf("官方大陆清单摘要不匹配")
	}
	files := map[string]string{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("大陆资源无效 %s", path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(content)
		files[filepath.ToSlash(rel)] = hex.EncodeToString(digest[:8])
		row.StorageBytes += uint64(info.Size())
		return nil
	})
	if err != nil {
		return row, err
	}
	if len(manifest.Packs) == 0 || len(manifest.Materials) == 0 {
		return row, fmt.Errorf("官方大陆模型或材质为空")
	}
	check := func(path, hash string) error {
		if hash == "" || files[path] != hash {
			return fmt.Errorf("大陆资源缺失或摘要不匹配 %s", path)
		}
		return nil
	}
	for _, v := range manifest.Data {
		if err := check(v.Url, v.ContentHash); err != nil {
			return row, err
		}
	}
	for slug, v := range manifest.Packs {
		if v.PackId != "continent:1:pack:"+slug || len(v.Lods) != 3 || len(v.LodHashes) != 3 {
			return row, fmt.Errorf("大陆模型包无效 %s", slug)
		}
		for i, name := range v.Lods {
			if err := check(name, v.LodHashes[i]); err != nil {
				return row, err
			}
		}
	}
	for _, v := range manifest.Materials {
		if err := check(v.BaseColorUrl, v.ContentHash); err != nil {
			return row, err
		}
		if v.Ktx2Url != "" {
			if err := check(v.Ktx2Url, v.ContentHash); err != nil {
				return row, err
			}
		}
		if v.NormalUrl != "" {
			if files[v.NormalUrl] == "" || (manifest.Revision >= 5 || v.NormalHash != "") && files[v.NormalUrl] != v.NormalHash {
				return row, fmt.Errorf("大陆法线缺失或摘要不匹配 %s", v.NormalUrl)
			}
		}
	}
	template, err := os.ReadFile(filepath.Join(root, data.Url))
	if err != nil {
		return row, err
	}
	var world struct {
		Id string `json:"id"`
	}
	if err := json.Unmarshal(template, &world); err != nil || world.Id != "1" {
		return row, fmt.Errorf("世界模板编号无效")
	}
	manifest.WorldTemplate["templateUrl"] = "/api/v1/terrain-continents/1/files/" + data.Url + "?v=" + data.ContentHash
	meta, err := json.Marshal(manifest.WorldTemplate)
	if err != nil {
		return row, err
	}
	row.WorldTemplateMetaJson = string(meta)
	row.Revision = manifest.Revision
	row.ManifestHash = manifest.ContentHash
	return row, nil
}

// ValidateOfficialRevision 防止回退和同版本替换；首次为预留登记补充摘要不受影响。
func ValidateOfficialRevision(previous, next terrain.Continent) error {
	if next.Revision < previous.Revision {
		return fmt.Errorf("官方大陆不能从 r%d 回退到 r%d", previous.Revision, next.Revision)
	}
	if next.Revision == previous.Revision && previous.ManifestHash != "" && previous.ManifestHash != next.ManifestHash {
		return fmt.Errorf("官方大陆 r%d 内容已变化，请提高 FAIRYTALE_REVISION", next.Revision)
	}
	return nil
}
