package terrain

import (
	"bytes"
	"encoding/json"
	"testing"
)

// 压缩改变存储方式。预设和组合引用仍进入完整校验。
func TestTerrainObjectBlockRoundTrip(t *testing.T) {
	native := json.RawMessage(`{"platforms":[],"objects":[],"assemblies":[],"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]}`)
	block, err := packValidatedTerrainObjects(native)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := validateState(block)
	if err != nil {
		t.Fatal(err)
	}
	unpacked, packed, err := expandTerrainObjectBlock(normalized)
	if err != nil || !packed {
		t.Fatal(packed, err)
	}
	if expected, err := validateState(unpacked); err != nil || !bytes.Equal(expected, native) {
		t.Fatal(string(expected), err)
	}
	invalid, err := packValidatedTerrainObjects(json.RawMessage(`{"platforms":[],"objects":[{"id":"test","kind":"object","presetId":"missing"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateState(invalid); err == nil {
		t.Fatal("块内物件必须经过相同的预设校验")
	}
	if _, err := validateState(bytes.Replace(block, []byte("zlib-json-v1"), []byte("unknown"), 1)); err == nil {
		t.Fatal("编码错误")
	}
}
