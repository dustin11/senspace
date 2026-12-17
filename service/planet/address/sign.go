package address

import (
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"senspace/pkg/bizerr"
)

// SpatialSign 保留牌面局部偏移和译名，地址编号始终由所属实体提供。
type SpatialSign struct {
	Hidden bool              `json:"hidden,omitempty"`
	X      float64           `json:"x,omitempty"`
	Y      float64           `json:"y,omitempty"`
	Z      float64           `json:"z,omitempty"`
	Yaw    float64           `json:"yaw,omitempty"`
	Names  map[string]string `json:"names,omitempty"`
}

var signLanguage = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8}){0,2}$`)

// Validate 在道路和建筑文档中使用相同的显示范围和字符限制。
func (s *SpatialSign) Validate() error {
	if s == nil {
		return nil
	}
	if math.Abs(s.X) > 5 || math.Abs(s.Y) > 5 || math.Abs(s.Z) > 5 || math.Abs(s.Yaw) > 180 || len(s.Names) > 16 {
		return bizerr.Parameter("标牌偏移、角度或译名数超出范围")
	}
	for lang, name := range s.Names {
		if !signLanguage.MatchString(lang) || strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 32 || strings.ContainsAny(name, "\u007f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069") {
			return bizerr.Parameter("标牌译名无效")
		}
		for _, r := range name {
			if r < 0x20 {
				return bizerr.Parameter("标牌译名含控制字符")
			}
		}
	}
	return nil
}
