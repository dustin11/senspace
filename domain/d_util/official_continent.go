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
	"regexp"
	"strconv"
	"strings"

	"senspace/domain/ds"
	"senspace/domain/planet/assetkey"
	"senspace/domain/planet/planet"
	"senspace/domain/planet/terrain"
)

// ReadOfficialContinent 在启动时读取官方发布包。目录接口始终读登记表。
func ReadOfficialContinent() (terrain.Continent, error) {
	return ValidateOfficialPack(filepath.Join(ds.TerrainContinentsRoot(), "1"))
}

// ReadOfficialContinents 只枚举官方号段，不打开用户大陆文件。
func ReadOfficialContinents(root string) ([]terrain.Continent, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	rows := []terrain.Continent{}
	codes := map[string]bool{}
	for _, entry := range entries {
		cid := entry.Name()
		if !assetkey.ValidID(cid) {
			continue
		}
		id, err := strconv.ParseUint(cid, 10, 64)
		if err != nil || !planet.IsOfficialID(id) {
			continue
		}
		row, err := ValidateOfficialPack(filepath.Join(root, cid))
		if err != nil {
			return nil, fmt.Errorf("官方大陆 %s 校验失败 %w", cid, err)
		}
		if row.Id != id || codes[*row.Code] {
			return nil, fmt.Errorf("大陆目录编号不符或短码重复 %q", cid)
		}
		codes[*row.Code] = true
		rows = append(rows, row)
	}
	return rows, nil
}

var officialCode = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

// ValidateOfficialPack 校验完整发布目录、清单摘要、世界模板和各档资源内容。
func ValidateOfficialPack(root string) (terrain.Continent, error) {
	var row terrain.Continent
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
		ContinentId, Code, Name, Origin, ContentHash string
		Revision                                     int64
		WorldTemplate                                map[string]any
		Data                                         map[string]struct{ Id, Url, ContentHash string }
		Models                                       map[string]struct{ Id, FileUrl, ContentHash string }
		PaletteGroups                                []struct {
			Items []struct {
				Id           string
				Construction bool
			}
		}
		Packs map[string]struct {
			PackId string
			Items  map[string]struct {
				Id, TextureSetId, DataKey string
				PartTextureSetIds         map[string]string
				Animal                    *struct {
					Id, BehaviorId, Driver, DisplayName, RigKey, SoundKey, PathDataKey string
					Pettable                                                           *bool
					ActivateDistance, DeactivateDistance, FullRateDistance             *float64
				}
			}
			Lods, LodHashes []string
		}
		Materials map[string]struct{ Id, BaseColorUrl, NormalUrl, Ktx2Url, ContentHash, NormalHash string }
	}
	if err = json.Unmarshal(raw, &manifest); err != nil {
		return row, err
	}
	key, _ := manifest.WorldTemplate["packageDataKey"].(string)
	data, ok := manifest.Data[key]
	cid := manifest.ContinentId
	id, parseErr := strconv.ParseUint(cid, 10, 64)
	if parseErr != nil || !assetkey.ValidID(cid) || !planet.IsOfficialID(id) || !officialCode.MatchString(manifest.Code) || strings.TrimSpace(manifest.Name) == "" || manifest.Origin != "official" || manifest.Revision < 1 || manifest.ContentHash == "" || !ok || data.Url == "" || data.ContentHash == "" {
		return row, fmt.Errorf("官方大陆 %q 清单或世界模板无效", cid)
	}
	row = terrain.Continent{Id: id, Code: &manifest.Code, Name: manifest.Name, Origin: manifest.Origin, Visibility: "public", Status: "published"}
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
	if len(files) == 0 {
		return row, fmt.Errorf("官方大陆包为空")
	}
	check := func(path, hash string) error {
		if hash == "" || files[path] != hash {
			return fmt.Errorf("大陆资源缺失或摘要不匹配 %s", path)
		}
		return nil
	}
	scope := "c" + cid
	legacy := cid == "1" && manifest.Revision <= 13 && manifest.Code == "fairytale" && strings.HasPrefix(data.Id, "continent:1:")
	for slug, v := range manifest.Data {
		owner, kind, name, ok := assetkey.ParseContinent(v.Id)
		if !ok || owner != cid || name != slug {
			return row, fmt.Errorf("辅助文件编号不符 %q", slug)
		}
		switch kind {
		case "data", "sound", "environment", "collision", "preview", "animation":
		default:
			return row, fmt.Errorf("无效数据类型 %q", kind)
		}

		if err := check(v.Url, v.ContentHash); err != nil {
			return row, err
		}
	}
	models := map[string]bool{}
	for slug, v := range manifest.Models {
		if assetkey.Canonical(v.Id) != assetkey.Build(scope, "model", slug) || v.Id == "" {
			return row, fmt.Errorf("模型编号不符 %q", slug)
		}
		if err := check(v.FileUrl, v.ContentHash); err != nil {
			return row, err
		}
		models[assetkey.Canonical(v.Id)] = true
	}
	validateRef := func(ref, kind string) error {
		if ref == "" {
			return nil
		}
		owner, k, name, ok := assetkey.ParseContinent(ref)
		if !ok {
			if strings.Contains(ref, ":") && !assetkey.IsGlobalRef(ref, kind) {
				return fmt.Errorf("无效引用 %q", ref)
			}
			return nil
		}
		if cid != owner || k != kind {
			return fmt.Errorf("跨大陆或类型不符的资源引用 %q", ref)
		}
		if kind == "tex" && manifest.Materials[name].Id == "" || kind == "model" && !models[assetkey.Canonical(ref)] {
			return fmt.Errorf("未声明资源 %q", ref)
		}
		return nil
	}
	for slug, v := range manifest.Packs {
		for name, item := range v.Items {
			if item.Id == "" || assetkey.Canonical(item.Id) != assetkey.Build(scope, "model", name) || models[assetkey.Canonical(item.Id)] {
				return row, fmt.Errorf("模型编号不符或重复 %q", name)
			}
			models[assetkey.Canonical(item.Id)] = true
			if err := validateRef(item.TextureSetId, "tex"); err != nil {
				return row, err
			}
			for _, tex := range item.PartTextureSetIds {
				if err := validateRef(tex, "tex"); err != nil {
					return row, err
				}
			}
			if item.DataKey != "" && manifest.Data[item.DataKey].Id == "" {
				return row, fmt.Errorf("缺少构件数据 %q", name)
			}
			if a := item.Animal; a != nil {
				if a.Driver == "" {
					return row, fmt.Errorf("动物声明缺少驱动 %q", name)
				}
				if a.RigKey != "" && manifest.Data[a.RigKey].Id == "" {
					return row, fmt.Errorf("动物骨骼资源缺失 %q", name)
				}
				if a.SoundKey != "" && manifest.Data[a.SoundKey].Id == "" {
					return row, fmt.Errorf("动物声音资源缺失 %q", name)
				}
				if a.PathDataKey != "" && manifest.Data[a.PathDataKey].Id == "" {
					return row, fmt.Errorf("动物路径资源缺失 %q", name)
				}
				for kind, ref := range map[string]string{"animal": a.Id, "behavior": a.BehaviorId} {
					if owner, k, _, ok := assetkey.ParseContinent(ref); !ok || owner != cid || k != kind {
						return row, fmt.Errorf("动物资源编号无效 %q", ref)
					}
				}
			}
		}
		if v.PackId == "" || assetkey.Canonical(v.PackId) != assetkey.Build(scope, "pack", slug) || len(v.Lods) != 3 || len(v.LodHashes) != 3 {
			return row, fmt.Errorf("大陆模型包无效 %s", slug)
		}
		for i, name := range v.Lods {
			if err := check(name, v.LodHashes[i]); err != nil {
				return row, err
			}
		}
	}
	for slug, v := range manifest.Materials {
		if v.Id == "" || assetkey.Canonical(v.Id) != assetkey.Build(scope, "tex", slug) {
			return row, fmt.Errorf("材质编号不符 %q", slug)
		}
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
	if err := json.Unmarshal(template, &world); err != nil || world.Id != cid {
		return row, fmt.Errorf("世界模板编号无效")
	}
	if !legacy {
		// 先核对独立数据包的归属，避免有误的碰撞壳或河道覆盖其他大陆。
		for _, key := range []string{"waterways", "collisions"} {
			file, ok := manifest.Data[key]
			if !ok {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(root, file.Url))
			if err != nil {
				return row, err
			}
			var bundle struct {
				ContinentId                                  string
				ModelIds, RigidModels, SurfaceModels         []string
				SpecialProfiles, OpeningParts, OpeningMeshes map[string]json.RawMessage
			}
			if err := json.Unmarshal(raw, &bundle); err != nil || bundle.ContinentId != cid {
				return row, fmt.Errorf("%s 数据包的大陆编号不符", key)
			}
			for _, mapping := range []map[string]json.RawMessage{bundle.SpecialProfiles, bundle.OpeningParts, bundle.OpeningMeshes} {
				for id := range mapping {
					bundle.ModelIds = append(bundle.ModelIds, id)
				}
			}
			for _, list := range [][]string{bundle.ModelIds, bundle.RigidModels, bundle.SurfaceModels} {
				for _, id := range list {
					if !strings.Contains(id, ":") {
						id = assetkey.Build(scope, "model", id)
					}
					if !models[assetkey.Canonical(id)] {
						return row, fmt.Errorf("碰撞引用未声明的构件 %q", id)
					}
				}
			}
		}
		type part struct{ PresetId, MaterialId string }
		validateParts := func(items []part) error {
			for _, item := range items {
				if err := validateRef(item.PresetId, "model"); err != nil {
					return err
				}
				if err := validateRef(item.MaterialId, "tex"); err != nil {
					return err
				}
			}
			return nil
		}
		var worldRefs struct {
			Objects            []part
			RequiredAssetPacks []string
		}
		if err := json.Unmarshal(template, &worldRefs); err != nil {
			return row, err
		}
		for _, owner := range worldRefs.RequiredAssetPacks {
			if owner != cid {
				return row, fmt.Errorf("模板要求加载其他大陆 %q", owner)
			}
		}
		if err := validateParts(worldRefs.Objects); err != nil {
			return row, err
		}
		var buildings struct {
			ContinentId string
			Presets     map[string]struct {
				Id    string
				Parts []part
			}
		}
		if bundle, ok := manifest.Data["buildings"]; ok {
			raw, err := os.ReadFile(filepath.Join(root, bundle.Url))
			if err != nil {
				return row, err
			}
			if err := json.Unmarshal(raw, &buildings); err != nil || buildings.ContinentId != cid {
				return row, fmt.Errorf("建筑包编号不符")
			}
			for id, preset := range buildings.Presets {
				owner, kind, _, ok := assetkey.ParseContinent(id)
				if !ok || owner != cid || kind != "building" || id != preset.Id {
					return row, fmt.Errorf("建筑预设编号不符 %q", id)
				}
				if err := validateParts(preset.Parts); err != nil {
					return row, err
				}
			}
		}
		for _, group := range manifest.PaletteGroups {
			for _, item := range group.Items {
				if item.Id == "" || item.Construction && buildings.Presets[item.Id].Id == "" || !item.Construction && !models[assetkey.Canonical(item.Id)] {
					return row, fmt.Errorf("菜单引用未声明的构件或建筑 %q", item.Id)
				}
			}
		}
	}
	manifest.WorldTemplate["templateUrl"] = "/api/v1/terrain-continents/" + cid + "/files/" + data.Url + "?v=" + data.ContentHash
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
		return fmt.Errorf("官方大陆 r%d 内容已变化，请提高发布修订号", next.Revision)
	}
	return nil
}
