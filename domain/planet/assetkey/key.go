// Package assetkey 统一前后端持久化资源键，参见 TerrainAssetKey.ts。
package assetkey

import (
	"regexp"
	"strings"
)

// g = 全局，pN = 星球，cN = 大陆。类型位 p 指模型包，与作用域位 p 无关。
// m 模型、t 纹理、p 模型包、b 建筑、a 动物、s 音频、bh 行为、e 环境、
// d 数据、co 碰撞、an 动画、pv 预览。类型全名只在业务逻辑和旧档读取中使用。
var codes = map[string]string{
	"model": "m", "tex": "t", "pack": "p", "building": "b", "animal": "a", "sound": "s",
	"behavior": "bh", "environment": "e", "data": "d", "collision": "co", "animation": "an", "preview": "pv",
}
var kinds = func() map[string]string {
	out := make(map[string]string, len(codes))
	for kind, code := range codes {
		out[code] = kind
	}
	return out
}()
var numericID = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
var validSlug = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

// 公用池上传的动态模型 dm、动态纹理 dt 与内置 m、t 分开，防止同名冲突。
const (
	SharedModelPrefix   = "g:dm:"
	SharedTexturePrefix = "g:dt:"
)

// ValidID 检查十进制作用域编号，排除保留值及前导零。
func ValidID(id string) bool { return id != "1000" && numericID.MatchString(id) }

// Build 根据作用域、类型全名和局部名生成短键，无效时返回空串。
func Build(scope, kind, slug string) string {
	if scope != "g" && (len(scope) < 2 || (scope[0] != 'c' && scope[0] != 'p') || !ValidID(scope[1:])) {
		return ""
	}
	if codes[kind] == "" || !validSlug.MatchString(slug) {
		return ""
	}
	return scope + ":" + codes[kind] + ":" + slug
}

// ParseContinent 解析大陆资源短键或历史长键，返回业务类型全名。
func ParseContinent(id string) (cid, kind, slug string, ok bool) {
	rest, old := strings.CutPrefix(id, "continent:")
	if !old {
		if !strings.HasPrefix(id, "c") {
			return
		}
		rest = id[1:]
	}
	cid, rest, _ = strings.Cut(rest, ":")
	kind, slug, _ = strings.Cut(rest, ":")
	if !old {
		kind = kinds[kind]
	}
	if !ValidID(cid) || codes[kind] == "" || !validSlug.MatchString(slug) {
		return "", "", "", false
	}
	return cid, kind, slug, true
}

// Canonical 规范化旧键，保留全局内置资源原名。
func Canonical(id string) string {
	if cid, kind, slug, ok := ParseContinent(id); ok {
		return Build("c"+cid, kind, slug)
	}
	if slug, ok := strings.CutPrefix(id, "dyn-model:"); ok {
		return SharedModelPrefix + slug
	}
	if slug, ok := strings.CutPrefix(id, "dyn-tex:"); ok {
		return SharedTexturePrefix + slug
	}
	return id
}

// IsGlobalRef 校验允许跨大陆使用的内置资源 m/t 和公用池资源 dm/dt。
func IsGlobalRef(id, kind string) bool {
	if kind != "model" && kind != "tex" {
		return false
	}
	scope, rest, _ := strings.Cut(Canonical(id), ":")
	code, slug, _ := strings.Cut(rest, ":")
	return scope == "g" && (code == codes[kind] || code == "d"+codes[kind]) && validSlug.MatchString(slug)
}

// ReadIDs 查询时也匹配历史物理主键，既有文件和外键无需重建。
func ReadIDs(ids ...string) []string {
	result := make([]string, 0, len(ids))
	for _, id := range ids {
		canonical := Canonical(id)
		result = append(result, canonical)
		if slug, ok := strings.CutPrefix(canonical, SharedModelPrefix); ok {
			result = append(result, "dyn-model:"+slug)
		}
		if slug, ok := strings.CutPrefix(canonical, SharedTexturePrefix); ok {
			result = append(result, "dyn-tex:"+slug)
		}
		if cid, kind, slug, ok := ParseContinent(id); ok {
			result = append(result, "continent:"+cid+":"+kind+":"+slug)
		}
	}
	return result
}
