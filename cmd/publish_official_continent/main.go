// 部署时在同一运行根目录下校验并切换官方包，不读取或写入用户大陆。
package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"senspace/domain/d_util"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("用法: publish-official-continent <运行根目录> <暂存目录名>")
	}
	if err := publish(os.Args[1], os.Args[2]); err != nil {
		log.Fatal(err)
	}
}

func publish(root, stageName string) error {
	if filepath.Base(stageName) != stageName || !strings.HasPrefix(stageName, ".official-1-") {
		return fmt.Errorf("暂存目录名无效")
	}
	stage := filepath.Join(root, stageName)
	next, err := d_util.ValidateOfficialPack(stage)
	if err != nil {
		return err
	}
	parent := filepath.Join(root, "terrain-continents")
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	current := filepath.Join(parent, "1")
	var backup string
	if _, err := os.Lstat(current); err == nil {
		previous, err := d_util.ValidateOfficialPack(current)
		if err != nil {
			return fmt.Errorf("当前包校验失败，停止替换: %w", err)
		}
		if err := d_util.ValidateOfficialRevision(previous, next); err != nil {
			return err
		}
		if previous.ManifestHash == next.ManifestHash {
			log.Printf("官方大陆 1 已是 r%d", next.Revision)
			return os.RemoveAll(stage)
		}
		backups := filepath.Join(root, "backups", "terrain-continents")
		if err := os.MkdirAll(backups, 0750); err != nil {
			return err
		}
		backup = filepath.Join(backups, fmt.Sprintf("1-r%d-%s", previous.Revision, stageName[len(".official-1-"):]))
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
	log.Printf("已发布大陆 1 r%d %s，原包 %s", next.Revision, next.ManifestHash, backup)
	return nil
}
