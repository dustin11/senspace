// Package snapshot 提供基于带哈希文件名与原子替换的预压缩 JSON 快照读写、即时删旧与 Nginx X-Accel-Redirect 分发工具。
package snapshot

import (
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"senspace/pkg/e"

	"github.com/gin-gonic/gin"
)

const (
	// AccelHeader 由可信 Nginx 反代注入，标识上游支持 X-Accel-Redirect 内部零拷贝分发。
	AccelHeader = "X-Senspace-Accel"
	// DefaultPruneGrace 为在途慢速下载保留的旧快照宽限时长。
	DefaultPruneGrace = 60 * time.Second
	// DefaultMaxKeep 单作用域最多同时保留的快照份数硬上限（含当前最新版）。
	DefaultMaxKeep = 3
)

func randomSuffix() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "tmp"
	}
	return hex.EncodeToString(b[:])
}

// WriteAPIResponseGzipAtomic 将标准 API 成功信封编码为预压缩 gzip 文件并原子替换落盘。
func WriteAPIResponseGzipAtomic(dir, fileName string, data interface{}) (int, error) {
	payload, err := json.Marshal(e.SuccessData(data))
	if err != nil {
		return 0, err
	}
	return WriteRawGzipAtomic(dir, fileName, payload)
}

// WriteRawGzipAtomic 将原始字节压缩为 gzip 文件并通过临时文件原子落盘，绝不原地覆写同名文件。
// 目录与文件使用 0755/0644 权限，确保跨容器运行的 Nginx 非 root worker 可只读直出（访问控制由 Nginx internal 与后端鉴权保障）。
func WriteRawGzipAtomic(dir, fileName string, raw []byte) (int, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	target := filepath.Join(dir, filepath.Base(fileName))
	tmp := target + "." + randomSuffix() + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	writer, err := gzip.NewWriterLevel(file, gzip.BestSpeed)
	if err == nil {
		_, err = writer.Write(raw)
	}
	if closeErr := writer.Close(); err == nil {
		err = closeErr
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	return len(raw), nil
}

// WriteRawBinaryAtomic 将校验后的二进制资产（GLB/KTX2/WebP/PNG/JPG）原子落盘，使用 0755/0644 权限供 Nginx internal 直出。
func WriteRawBinaryAtomic(dir, fileName string, raw []byte) (int, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	target := filepath.Join(dir, filepath.Base(fileName))
	tmp := target + "." + randomSuffix() + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	_, err = file.Write(raw)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	return len(raw), nil
}

// ReadGzip 读取并解压受限字节上限的 gzip 快照文件（用于非 Nginx 直连兜底）。
func ReadGzip(path string, maxBytes int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(io.LimitReader(reader, maxBytes))
}

// Exists 检查快照文件是否真实存在于磁盘且非目录。
func Exists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// PruneOldFiles 在发布成功后即时清理同一目录下的过期 .json.gz 快照。
func PruneOldFiles(
	dir string,
	prefix string,
	keepFileName string,
	grace time.Duration,
	maxKeep int,
) int {
	return PruneOldFilesWithSuffix(dir, prefix, ".json.gz", keepFileName, grace, maxKeep)
}

// PruneOldFilesWithSuffix 在发布成功后即时清理同一目录下匹配前缀与后缀的过期版本文件：
// suffix 为空时匹配除 .tmp 外的所有文件；始终保留 keepFileName，超出 maxKeep 或宽限期的旧文件立即删除。
func PruneOldFilesWithSuffix(
	dir string,
	prefix string,
	suffix string,
	keepFileName string,
	grace time.Duration,
	maxKeep int,
) int {
	return pruneOldFilesWithSuffixAt(dir, prefix, suffix, keepFileName, grace, maxKeep, time.Now())
}

// PruneOldFilesKeepSet 清理同一目录下匹配前缀与后缀的过期文件，并同时保留多文件集合 keepNames（如 LOD0/1/2 多档产物）。
// 当 maxKeep <= 0 时仅按 grace 宽限期清理非保留文件；maxKeep > 0 时按时间倒序超出上限也会立即删除。
func PruneOldFilesKeepSet(
	dir string,
	prefix string,
	suffix string,
	keepNames map[string]struct{},
	grace time.Duration,
	maxKeep int,
) int {
	return pruneOldFilesKeepSetAt(dir, prefix, suffix, keepNames, grace, maxKeep, time.Now())
}

func pruneOldFilesAt(
	dir string,
	prefix string,
	keepFileName string,
	grace time.Duration,
	maxKeep int,
	now time.Time,
) int {
	return pruneOldFilesWithSuffixAt(dir, prefix, ".json.gz", keepFileName, grace, maxKeep, now)
}

func pruneOldFilesWithSuffixAt(
	dir string,
	prefix string,
	suffix string,
	keepFileName string,
	grace time.Duration,
	maxKeep int,
	now time.Time,
) int {
	if maxKeep < 1 {
		maxKeep = 1
	}
	keepSet := map[string]struct{}{}
	if base := filepath.Base(keepFileName); base != "" && base != "." {
		keepSet[base] = struct{}{}
	}
	return pruneOldFilesKeepSetAt(dir, prefix, suffix, keepSet, grace, maxKeep, now)
}

func pruneOldFilesKeepSetAt(
	dir string,
	prefix string,
	suffix string,
	keepNames map[string]struct{},
	grace time.Duration,
	maxKeep int,
	now time.Time,
) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	type candidate struct {
		name    string
		modTime time.Time
	}
	normalizedKeep := make(map[string]struct{}, len(keepNames))
	for k := range keepNames {
		if base := filepath.Base(k); base != "" && base != "." {
			normalizedKeep[base] = struct{}{}
		}
	}
	var others []candidate
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if _, keep := normalizedKeep[name]; keep {
			continue
		}
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			continue
		}
		info, statErr := entry.Info()
		if statErr != nil {
			continue
		}
		// 顺手清理超过宽限期的残留临时文件。
		if strings.HasSuffix(name, ".tmp") {
			if now.Sub(info.ModTime()) > grace {
				if os.Remove(filepath.Join(dir, name)) == nil {
					removed++
				}
			}
			continue
		}
		if suffix != "" && !strings.HasSuffix(name, suffix) {
			continue
		}
		others = append(others, candidate{name: name, modTime: info.ModTime()})
	}
	sort.Slice(others, func(i, j int) bool {
		return others[i].modTime.After(others[j].modTime)
	})
	allowedOld := -1
	if maxKeep > 0 {
		allowedOld = maxKeep - len(normalizedKeep)
		if allowedOld < 0 {
			allowedOld = 0
		}
	}
	for idx, item := range others {
		tooMany := allowedOld >= 0 && idx >= allowedOld
		expired := now.Sub(item.modTime) > grace
		if tooMany || expired {
			if os.Remove(filepath.Join(dir, item.name)) == nil {
				removed++
			}
		}
	}
	return removed
}

// CanAccelRedirect 判断当前请求是否经过支持 X-Accel-Redirect 的 Nginx 且客户端接受 gzip 响应。
func CanAccelRedirect(c *gin.Context) bool {
	if c.GetHeader(AccelHeader) != "1" {
		return false
	}
	return strings.Contains(strings.ToLower(c.GetHeader("Accept-Encoding")), "gzip")
}

// CanAccelRedirectRaw 判断当前请求是否经过支持 X-Accel-Redirect 的 Nginx（用于 GLB/KTX2/图片等二进制文件直发）。
func CanAccelRedirectRaw(c *gin.Context) bool {
	return c.GetHeader(AccelHeader) == "1"
}

// SendAccelRedirect 下发 X-Accel-Redirect 让 Nginx 零拷贝直发预压缩 JSON 快照。
func SendAccelRedirect(c *gin.Context, internalURL, etag, cacheControl string) {
	if etag != "" {
		c.Header("ETag", etag)
	}
	if cacheControl != "" {
		c.Header("Cache-Control", cacheControl)
	}
	c.Header("Vary", "Accept-Encoding")
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Header("X-Accel-Redirect", internalURL)
	c.Status(http.StatusOK)
	c.Abort()
}

// SendAccelRedirectBinary 下发 X-Accel-Redirect 让 Nginx 零拷贝直发二进制地形资产（GLB/KTX2/WebP/PNG/JPEG）。
func SendAccelRedirectBinary(c *gin.Context, internalURL, contentType, etag, cacheControl string) {
	if etag != "" {
		c.Header("ETag", etag)
	}
	if cacheControl != "" {
		c.Header("Cache-Control", cacheControl)
	}
	if contentType != "" {
		c.Header("Content-Type", contentType)
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Accel-Redirect", internalURL)
	c.Status(http.StatusOK)
	c.Abort()
}
