package address

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSpatialSignDocument(t *testing.T) {
	type record struct {
		Sign *SpatialSign `json:"sign,omitempty"`
	}
	// 旧记录省略 sign，用户重置过位置的记录保留空对象，避免再次自动分配编号。
	for _, raw := range []string{`{}`, `{"sign":{}}`, `{"sign":{"hidden":true,"x":-5,"y":0.1,"z":5,"yaw":180,"names":{"en":"Clock Tower","zh-hant":"鐘樓"}}}`} {
		var r record
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatal(err)
		}
		if err := r.Sign.Validate(); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(r)
		if err != nil || string(data) != raw {
			t.Fatalf("sign round trip %s: %s (%v)", raw, data, err)
		}
	}
}

func TestInvalidSpatialSigns(t *testing.T) {
	for _, s := range []SpatialSign{
		{X: -5.1}, {Y: 5.01}, {Z: 6}, {Yaw: -181},
		{Names: map[string]string{"en_uk": "Clock"}},
		{Names: map[string]string{"en": "A\nB"}},
		{Names: map[string]string{"ar": "A\u202eB"}},
		{Names: map[string]string{"zh": strings.Repeat("塔", 33)}},
	} {
		if err := s.Validate(); err == nil {
			t.Errorf("accepted invalid sign %+v", s)
		}
	}
}
