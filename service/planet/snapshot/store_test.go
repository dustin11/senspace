package snapshot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestWriteAndReadGzipAtomic(t *testing.T) {
	dir := t.TempDir()
	size, err := WriteAPIResponseGzipAtomic(dir, "terrain-v10-r1-abc.json.gz", map[string]interface{}{
		"revision": 1,
		"name":     "测试地块",
	})
	if err != nil {
		t.Fatalf("原子写入 gzip 快照失败: %v", err)
	}
	if size <= 0 {
		t.Fatalf("期望写入字节数 > 0，got %d", size)
	}
	fullPath := filepath.Join(dir, "terrain-v10-r1-abc.json.gz")
	if !Exists(fullPath) {
		t.Fatalf("期望快照文件存在: %s", fullPath)
	}
	// 跨容器 Nginx 非 root worker 需要对目录与文件具备只读遍历权限。
	if info, statErr := os.Stat(fullPath); statErr != nil || info.Mode().Perm()&0o004 == 0 {
		t.Fatalf("快照文件缺少 Nginx 只读权限: err=%v mode=%v", statErr, info)
	}
	decoded, err := ReadGzip(fullPath, 1024*1024)
	if err != nil {
		t.Fatalf("读取解压 gzip 快照失败: %v", err)
	}
	var envelope struct {
		Code int                    `json:"code"`
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(decoded, &envelope); err != nil {
		t.Fatalf("解码标准 API 信封失败: %v", err)
	}
	if envelope.Code != 0 || envelope.Data["name"] != "测试地块" {
		t.Fatalf("信封内容不符: %+v", envelope)
	}
}

func TestPruneOldFilesRespectsGraceAndMaxKeep(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	touch := func(name string, age time.Duration) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o640); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		if err := os.Chtimes(path, ts, ts); err != nil {
			t.Fatal(err)
		}
	}

	// 同目录内有 5 份 terrain- 快照 + 1 份其它前缀 road- + 1 份过期 tmp
	touch("terrain-v10-r5-latest.json.gz", 0)
	touch("terrain-v10-r4-recent1.json.gz", 10*time.Second)
	touch("terrain-v10-r3-recent2.json.gz", 20*time.Second)
	touch("terrain-v10-r2-recent3.json.gz", 30*time.Second)  // 超出 maxKeep=3 应删除
	touch("terrain-v10-r1-expired.json.gz", 120*time.Second) // 超出 60s 宽限应删除
	touch("terrain-v10-r1-stale.tmp", 120*time.Second)       // 过期 tmp 应清理
	touch("road-v4-r1-other.json.gz", 180*time.Second)       // 不同前缀不得误删

	removed := pruneOldFilesAt(dir, "terrain-", "terrain-v10-r5-latest.json.gz", 60*time.Second, 3, now)
	if removed != 3 {
		t.Fatalf("期望清理 3 个旧文件，实际清理 %d", removed)
	}
	for _, mustKeep := range []string{
		"terrain-v10-r5-latest.json.gz",
		"terrain-v10-r4-recent1.json.gz",
		"terrain-v10-r3-recent2.json.gz",
		"road-v4-r1-other.json.gz",
	} {
		if !Exists(filepath.Join(dir, mustKeep)) {
			t.Fatalf("不应被清理的文件丢失: %s", mustKeep)
		}
	}
	for _, mustDelete := range []string{
		"terrain-v10-r2-recent3.json.gz",
		"terrain-v10-r1-expired.json.gz",
		"terrain-v10-r1-stale.tmp",
	} {
		if Exists(filepath.Join(dir, mustDelete)) {
			t.Fatalf("应被清理的旧文件仍残留: %s", mustDelete)
		}
	}
}

func TestCanAccelRedirectAndSendHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/probe", func(c *gin.Context) {
		if CanAccelRedirect(c) {
			SendAccelRedirect(c, "/_internal/planet-terrain/1/terrain-v10-r1-abc.json.gz", `"etag-1"`, "private, no-cache")
			return
		}
		c.String(http.StatusOK, "fallback")
	})

	// 无可信 Nginx 头：必须走 fallback
	req1 := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req1.Header.Set("Accept-Encoding", "gzip, br")
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	if rec1.Body.String() != "fallback" || rec1.Header().Get("X-Accel-Redirect") != "" {
		t.Fatalf("无 Nginx 头不应返回 X-Accel-Redirect: body=%q header=%q", rec1.Body.String(), rec1.Header().Get("X-Accel-Redirect"))
	}

	// 有 Nginx 头且支持 gzip：走 X-Accel-Redirect
	req2 := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req2.Header.Set(AccelHeader, "1")
	req2.Header.Set("Accept-Encoding", "gzip")
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Header().Get("X-Accel-Redirect") != "/_internal/planet-terrain/1/terrain-v10-r1-abc.json.gz" {
		t.Fatalf("期望正确 X-Accel-Redirect，got %q", rec2.Header().Get("X-Accel-Redirect"))
	}
	if rec2.Header().Get("ETag") != `"etag-1"` || rec2.Body.Len() != 0 {
		t.Fatalf("期望空正文并透传 ETag，got etag=%q bodyLen=%d", rec2.Header().Get("ETag"), rec2.Body.Len())
	}
}
