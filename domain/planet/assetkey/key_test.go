package assetkey

import (
	"slices"
	"testing"
)

func TestCanonicalAndReadIDs(t *testing.T) {
	for kind, code := range codes {
		legacy, short := "continent:19:"+kind+":clock", "c19:"+code+":clock"
		if Canonical(legacy) != short || Canonical(short) != short || !slices.Equal(ReadIDs(short), []string{short, legacy}) {
			t.Fatalf("类型 %q 的新旧键映射错误", kind)
		}
	}
	for old, current := range map[string]string{"dyn-model:girl": "g:dm:girl", "dyn-tex:oakwood": "g:dt:oakwood"} {
		if Canonical(old) != current || !slices.Contains(ReadIDs(current), old) {
			t.Errorf("无法兼容 %q", old)
		}
	}
	if Build("p1001", "pack", "clock-kit") != "p1001:p:clock-kit" || Build("g", "model", "girl") != "g:m:girl" {
		t.Fatal("全局或星球作用域错误")
	}
	for _, id := range []string{"c0:m:x", "c1000:m:x", "c01:m:x", "c1:tex:name", "continent:1:t:name", "c1:m:../x", "c1:m:A", "c1:dt:x", "g:t:girl"} {
		if _, _, _, ok := ParseContinent(id); ok {
			t.Errorf("不应解析为大陆资产 %q", id)
		}
	}
}

func TestGlobalRef(t *testing.T) {
	for id, valid := range map[string]bool{
		"g:t:paint": true, "g:dt:paint": true, "dyn-tex:paint": true, "g:dm:paint": false,
		"p1001:t:paint": false, "g:t:../paint": false, "g:t:paint:r1": false,
	} {
		if IsGlobalRef(id, "tex") != valid {
			t.Errorf("全局纹理判断错误 %q", id)
		}
	}
}
