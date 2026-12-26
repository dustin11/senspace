package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"senspace/domain/d_util"
)

// 在测试专用目录生成两个使用相同局部资源名的最小包。
func stagePack(t *testing.T, root, id, suffix string, revision int, contents, extra string) string {
	t.Helper()
	name := ".official-" + id + "-" + suffix
	dir := filepath.Join(root, name)
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	world := fmt.Sprintf(`{"id":"%s","name":"%s","requiredAssetPacks":["%s"]}`, id, contents, id)
	worldHash := sha256.Sum256([]byte(world))
	body := fmt.Sprintf(`{"schemaVersion":1,"continentId":"%s","origin":"official","code":"demo-%s","name":"demo","revision":%d,"worldTemplate":{"packageDataKey":"world-template"},"data":{"world-template":{"id":"c%s:e:world-template","url":"world.json","contentHash":"%x"}}%s}`, id, id, revision, id, worldHash[:8], extra)
	digest := sha256.Sum256([]byte(body))
	manifest := body[:len(body)-1] + fmt.Sprintf(`,"contentHash":"%x"}`, digest[:16])
	for file, value := range map[string]string{"world.json": world, "manifest.json": manifest} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return name
}

func TestPublishAndRestoreIndividualContinents(t *testing.T) {
	root := t.TempDir()
	active := filepath.Join(root, "terrain-continents")
	for _, id := range []string{"1", "2"} {
		if err := publish(root, stagePack(t, root, id, "init", 1, "first", "")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(active, "1001"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := publish(root, stagePack(t, root, "2", "repeat", 1, "first", "")); err != nil {
		t.Fatal(err)
	}
	if err := publish(root, stagePack(t, root, "2", "conflict", 1, "changed", "")); err == nil {
		t.Fatal("禁止同修订号换包")
	}
	if err := publish(root, stagePack(t, root, "2", "foreign", 2, "second", `,"paletteGroups":[{"items":[{"id":"c1:m:clock"}]}]`)); err == nil {
		t.Fatal("跨大陆菜单未被拦截")
	}
	if err := publish(root, stagePack(t, root, "2", "next", 2, "second", "")); err != nil {
		t.Fatal(err)
	}
	if err := publish(root, stagePack(t, root, "2", "older", 1, "first", "")); err == nil {
		t.Fatal("禁止降级")
	}
	if err := restore(root, "2-r1-next"); err != nil {
		t.Fatal(err)
	}
	rows, err := d_util.ReadOfficialContinents(active)
	if err != nil || len(rows) != 2 || rows[0].Id != 1 || rows[0].Revision != 1 || rows[1].Id != 2 || rows[1].Revision != 3 {
		t.Fatalf("恢复后版本异常 %v %v", rows, err)
	}
	old, err := os.ReadFile(filepath.Join(root, "backups", "terrain-continents", "2-r1-next", "world.json"))
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(filepath.Join(active, "2", "world.json"))
	if err != nil || string(current) != string(old) {
		t.Fatalf("恢复内容不符 %v", err)
	}
	if _, err := os.Stat(filepath.Join(active, "1001")); err != nil {
		t.Fatal(err)
	}
}
