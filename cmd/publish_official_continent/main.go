// 部署时在同一运行根目录下校验并切换官方包，不读取或写入用户大陆。
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"senspace/domain/d_util"
)

func main() {
	if len(os.Args) == 4 && os.Args[2] == "--restore" {
		if err := restore(os.Args[1], os.Args[3]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) != 3 {
		log.Fatal("用法: publish-official-continent <运行根目录> <暂存目录名> 或 <运行根目录> --restore <备份目录名>")
	}
	if err := publish(os.Args[1], os.Args[2]); err != nil {
		log.Fatal(err)
	}
}

func publish(root, stageName string) error {
	if filepath.Base(stageName) != stageName || !strings.HasPrefix(stageName, ".official-") {
		return fmt.Errorf("暂存目录名无效")
	}
	stage := filepath.Join(root, stageName)
	next, err := d_util.ValidateOfficialPack(stage)
	if err != nil {
		return err
	}
	cid := strconv.FormatUint(next.Id, 10)
	prefix := ".official-" + cid + "-"
	if !strings.HasPrefix(stageName, prefix) || len(stageName) == len(prefix) {
		return fmt.Errorf("暂存目录与清单编号不符")
	}
	parent := filepath.Join(root, "terrain-continents")
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	current := filepath.Join(parent, cid)
	var backup string
	if _, err := os.Lstat(current); err == nil {
		previous, err := d_util.ValidateOfficialPack(current)
		if err != nil {
			return fmt.Errorf("当前包校验失败，停止替换: %w", err)
		}
		if previous.Id != next.Id || *previous.Code != *next.Code {
			return fmt.Errorf("官方编号或业务短码冲突")
		}
		if err := d_util.ValidateOfficialRevision(previous, next); err != nil {
			return err
		}
		if previous.ManifestHash == next.ManifestHash {
			log.Printf("官方大陆 %s 已是 r%d", cid, next.Revision)
			return os.RemoveAll(stage)
		}
		backups := filepath.Join(root, "backups", "terrain-continents")
		if err := os.MkdirAll(backups, 0750); err != nil {
			return err
		}
		backup = filepath.Join(backups, fmt.Sprintf("%s-r%d-%s", cid, previous.Revision, stageName[len(prefix):]))
		if err := os.Rename(current, backup); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(stage, current); err != nil {
		if backup != "" {
			return errors.Join(err, os.Rename(backup, current))
		}
		return err
	}
	log.Printf("已发布大陆 %s r%d %s，原包 %s", cid, next.Revision, next.ManifestHash, backup)
	return nil
}

// restore 将备份内容作为更高修订重新发布，避免缓存回退或覆盖原备份。
func restore(root, backup string) error {
	if filepath.Base(backup) != backup || !regexp.MustCompile(`^[1-9]\d{0,2}-r[1-9]\d*-.+$`).MatchString(backup) {
		return fmt.Errorf("备份目录名无效")
	}
	source := filepath.Join(root, "backups", "terrain-continents", backup)
	old, err := d_util.ValidateOfficialPack(source)
	if err != nil {
		return err
	}
	cid := strconv.FormatUint(old.Id, 10)
	if !strings.HasPrefix(backup, fmt.Sprintf("%s-r%d-", cid, old.Revision)) {
		return fmt.Errorf("备份编号不符")
	}
	active, err := d_util.ValidateOfficialPack(filepath.Join(root, "terrain-continents", cid))
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(root, ".official-"+cid+"-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err = os.Chmod(stage, 0755); err != nil {
		return err
	}
	if err = os.CopyFS(stage, os.DirFS(source)); err != nil {
		return err
	}
	file := filepath.Join(stage, "manifest.json")
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return err
	}
	body := bytes.TrimSuffix(compact.Bytes(), []byte(`,"contentHash":"`+old.ManifestHash+`"}`))
	// 只替换顶层修订，不改动嵌套字段或数字精度。
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(append(body, '}'), &fields); err != nil {
		return err
	}
	fields["revision"] = json.RawMessage(strconv.FormatInt(active.Revision+1, 10))
	body, err = json.Marshal(fields)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(body)
	content := append(body[:len(body)-1], fmt.Sprintf(`,"contentHash":"%x"}`, digest[:16])...)
	if err = os.WriteFile(file, content, 0644); err != nil {
		return err
	}
	return publish(root, filepath.Base(stage))
}
