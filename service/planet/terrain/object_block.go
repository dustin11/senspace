package terrain

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"io"

	"senspace/pkg/bizerr"
)

// 限制一次校验需要展开的物件 JSON 字节数（16 MiB，与前端 MAX_OBJECT_BYTES 对齐）。
const maxExpandedObjectBytes = 16 << 20

// 大型地形状态中替代内联物件列表的压缩载荷。
type terrainObjectBlock struct {
	// 声明压缩算法及物件格式。
	Encoding string `json:"encoding"`
	// JSON 接口以 Base64 传输压缩字节。
	Data []byte `json:"data"`
}

// 只在存储与写入接口使用紧凑物件块。解码后照常校验每一个物件及其全部引用。
func expandTerrainObjectBlock(state json.RawMessage) (json.RawMessage, bool, error) {
	if !bytes.Contains(state, []byte(`"objectBlock"`)) {
		return state, false, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(state, &fields); err != nil {
		return nil, false, err
	}
	raw, ok := fields["objectBlock"]
	if !ok {
		return state, false, nil
	}
	var block terrainObjectBlock
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&block); err != nil {
		return nil, false, err
	}
	if block.Encoding != "zlib-json-v1" || string(bytes.TrimSpace(fields["objects"])) != "[]" {
		return nil, false, fmt.Errorf("物件块标识或外部物件数组不匹配")
	}
	source := bytes.NewReader(block.Data)
	reader, err := zlib.NewReader(source)
	if err != nil {
		return nil, false, err
	}
	defer reader.Close()
	expanded, err := io.ReadAll(io.LimitReader(reader, maxExpandedObjectBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(expanded) > maxExpandedObjectBytes || source.Len() != 0 || len(expanded) < 2 || expanded[0] != '[' || !json.Valid(expanded) {
		return nil, false, fmt.Errorf("物件数组无效或过大")
	}
	delete(fields, "objectBlock")
	fields["objects"] = expanded
	out, err := json.Marshal(fields)
	return out, true, err
}

// 保存服务器已规范化的数据，并再次检查最终存储字节数。
func packValidatedTerrainObjects(state json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(state, &fields); err != nil {
		return nil, err
	}
	if len(fields["objects"]) > maxExpandedObjectBytes {
		return nil, bizerr.Parameter("地形物件数据过大")
	}
	var buffer bytes.Buffer
	writer := zlib.NewWriter(&buffer)
	if _, err := writer.Write(fields["objects"]); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	block, err := json.Marshal(terrainObjectBlock{Encoding: "zlib-json-v1", Data: buffer.Bytes()})
	if err != nil {
		return nil, err
	}
	fields["objects"] = json.RawMessage("[]")
	fields["objectBlock"] = block
	out, err := json.Marshal(fields)
	if len(out) > maxStateBytes {
		return nil, bizerr.Parameter("地形状态过大")
	}
	return out, err
}

// 对外读取仍返回完整可编辑的物件记录和存储版本摘要。
func terrainResponseWithObjects(response *DocumentResponse) (*DocumentResponse, error) {
	state, packed, err := expandTerrainObjectBlock(response.State)
	if err != nil {
		return nil, err
	}
	// 物件块内的退役预设可在解码后识别。
	if packed {
		state, _ = migrateRetiredTerrainBuildings(state)
	}
	response.State = state
	return response, nil
}
