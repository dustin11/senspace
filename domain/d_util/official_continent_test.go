package d_util

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"senspace/domain/planet/terrain"
)

// 发布和启动共同执行版本保护，避免同一版清单命中不同的长期缓存。
func TestValidateOfficialRevision(t *testing.T) {
	previous := terrain.Continent{Revision: 5, ManifestHash: "before"}
	for _, test := range []struct {
		revision int64
		hash     string
		valid    bool
	}{{4, "before", false}, {5, "modified", false}, {5, "before", true}, {6, "after", true}} {
		next := terrain.Continent{Revision: test.revision, ManifestHash: test.hash}
		if err := ValidateOfficialRevision(previous, next); (err == nil) != test.valid {
			t.Fatalf("错误的修订判定 r%d %s: %v", test.revision, test.hash, err)
		}
	}
}

func TestValidateOfficialPackOptionalAnimalFieldsAndMultiContinent(t *testing.T) {
	root := t.TempDir()
	packDir := filepath.Join(root, "2")
	if err := os.MkdirAll(filepath.Join(packDir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(packDir, "models"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeHashed := func(rel string, body []byte) string {
		full := filepath.Join(packDir, filepath.FromSlash(rel))
		if err := os.WriteFile(full, body, 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		return hex.EncodeToString(sum[:8])
	}
	worldHash := writeHashed("data/world-template.json", []byte(`{"id":"2","objects":[],"requiredAssetPacks":["2"]}`))
	pathHash := writeHashed("data/crane-flight.json", []byte(`{"points":[[0,10,0],[10,12,0]]}`))
	glbHash := writeHashed("models/fauna.glb", []byte("glTF-mock"))

	bodyMap := map[string]any{
		"schemaVersion": 1,
		"continentId":   "2",
		"code":          "celestial",
		"name":          "天宫大陆",
		"origin":        "official",
		"revision":      1,
		"worldTemplate": map[string]any{
			"label":             "天宫大陆",
			"actionLabel":       "构建天宫大陆",
			"extent":            []int{240, 1, 200},
			"defaultMaterialId": "alpine-grass",
			"packageDataKey":    "world-template",
		},
		"packs": map[string]any{
			"fauna": map[string]any{
				"packId":    "c2:p:fauna",
				"lods":      []string{"models/fauna.glb", "models/fauna.glb", "models/fauna.glb"},
				"lodHashes": []string{glbHash, glbHash, glbHash},
				"items": map[string]any{
					"crane": map[string]any{
						"id":         "c2:m:crane",
						"origin":     []int{0, 0, 0},
						"size":       []int{2, 1, 2},
						"lodOffsets": [][]int{{0, 0, 0}},
						"lodHashes":  []string{glbHash, glbHash, glbHash},
						"animal": map[string]any{
							"id":                 "c2:a:crane",
							"behaviorId":         "c2:bh:crane",
							"driver":             "avian-flight",
							"displayName":        "仙鹤",
							"pathDataKey":        "crane-flight",
							"pettable":           false,
							"activateDistance":   110,
							"deactivateDistance": 130,
							"fullRateDistance":   45,
						},
					},
				},
			},
		},
		"models":    map[string]any{},
		"materials": map[string]any{},
		"data": map[string]any{
			"world-template": map[string]any{
				"id":          "c2:e:world-template",
				"format":      "json",
				"contentHash": worldHash,
				"url":         "data/world-template.json",
			},
			"crane-flight": map[string]any{
				"id":          "c2:d:crane-flight",
				"format":      "json",
				"contentHash": pathHash,
				"url":         "data/crane-flight.json",
			},
		},
	}
	rawBody, err := json.Marshal(bodyMap)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawBody)
	manifestHash := hex.EncodeToString(sum[:16])
	finalRaw := append(rawBody[:len(rawBody)-1], []byte(`,"contentHash":"`+manifestHash+`"}`)...)
	if err := os.WriteFile(filepath.Join(packDir, "manifest.json"), finalRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	row, err := ValidateOfficialPack(packDir)
	if err != nil {
		t.Fatalf("省略 rigKey/soundKey/habitat 的飞行动物官方包应通过校验: %v", err)
	}
	if row.Id != 2 || row.Code == nil || *row.Code != "celestial" || row.ManifestHash != manifestHash {
		t.Fatalf("官方包解析结果不符: %+v", row)
	}

	rows, err := ReadOfficialContinents(root)
	if err != nil || len(rows) != 1 || rows[0].Id != 2 {
		t.Fatalf("ReadOfficialContinents 自动发现 2 号官方大陆失败: rows=%+v err=%v", rows, err)
	}
}
