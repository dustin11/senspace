package terrain_api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"senspace/domain/ds"
	"senspace/middleware"
	"senspace/pkg/app/contextx"
	"senspace/pkg/app/security"
	"senspace/pkg/setting"
	"senspace/service/planet/snapshot"
	terrain_service "senspace/service/planet/terrain"

	"github.com/gin-gonic/gin"
)

func TestSavePublishedRejectsOversizedRequestBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(middleware.ErrHandler())
	router.PUT("/api/v1/planet/:planetId/terrain", func(c *gin.Context) {
		c.Set("user", &security.JwtUser{Id: 1, PlanetId: 1})
		c.Next()
	}, contextx.WithAppContext(SavePublished))

	oversized := `{"expectedRevision":0,"schemaVersion":10,"state":"` +
		strings.Repeat("a", terrain_service.MaxSaveRequestBodyBytes) + `"}`

	for _, tc := range []struct {
		name    string
		chunked bool
	}{
		{name: "content-length", chunked: false},
		{name: "streaming-unknown-length", chunked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/api/v1/planet/1/terrain", bytes.NewBufferString(oversized))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			if tc.chunked {
				req.ContentLength = -1
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("期望 HTTP 413，got %d body=%s", rec.Code, rec.Body.String())
			}
			var payload struct {
				Code int `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Code != 200413 {
				t.Fatalf("期望业务码 200413，got %s (%v)", rec.Body.String(), err)
			}
		})
	}
}

func TestGetPublishedSnapshotAndAccelRedirect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = t.TempDir()
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	origMeta := loadPublishedTerrainMeta
	origDoc := loadPublishedTerrain
	defer func() {
		loadPublishedTerrainMeta = origMeta
		loadPublishedTerrain = origDoc
	}()

	doc := &terrain_service.DocumentResponse{
		SchemaVersion: terrain_service.CurrentSchemaVersion(),
		Revision:      5,
		UpdatedAt:     "2026-12-09T00:00:00Z",
		ContentHash:   "abc123def456",
		State:         json.RawMessage(`{"platforms":[],"objects":[],"assemblies":[],"prefabs":[],"vegetationPatches":[],"vegetationCoverageLayers":[]}`),
	}
	meta := &terrain_service.PublishedMeta{
		SchemaVersion: doc.SchemaVersion,
		Revision:      doc.Revision,
		ContentHash:   doc.ContentHash,
		Found:         true,
	}
	expectedETag := terrain_service.BuildPublishedETag(7, doc.SchemaVersion, doc.Revision, doc.ContentHash)
	currentURL := "/api/v1/planet/7/terrain?schemaVersion=" + strconv.Itoa(doc.SchemaVersion)

	fullLoadCount := 0
	loadPublishedTerrainMeta = func(planetId int) (*terrain_service.PublishedMeta, error) {
		return meta, nil
	}
	loadPublishedTerrain = func(planetId int) (*terrain_service.DocumentResponse, error) {
		fullLoadCount++
		return doc, nil
	}

	router := gin.New()
	router.Use(middleware.ErrHandler())
	router.GET("/api/v1/planet/:planetId/terrain", GetPublished)

	t.Run("missing snapshot falls back to db and self-heals gzip file", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, currentURL, nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set(snapshot.AccelHeader, "1")
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || fullLoadCount != 1 {
			t.Fatalf("expected 200 fallback once, got code=%d fullLoad=%d", rec.Code, fullLoadCount)
		}
		if rec.Header().Get("X-Accel-Redirect") != "" {
			t.Fatalf("unexpected X-Accel-Redirect on missing snapshot: %s", rec.Header().Get("X-Accel-Redirect"))
		}
		if !terrain_service.HasPublishedSnapshot(7, meta) {
			t.Fatal("expected snapshot file to be self-healed on disk")
		}
		filePath := filepath.Join(
			ds.PlanetTerrainSnapshotsRoot(),
			"7",
			terrain_service.SnapshotFileName(doc.SchemaVersion, doc.Revision, doc.ContentHash),
		)
		raw, err := snapshot.ReadGzip(filePath, 1<<20)
		if err != nil {
			t.Fatalf("read self-healed gzip: %v", err)
		}
		if !strings.Contains(string(raw), `"contentHash":"abc123def456"`) {
			t.Fatalf("unexpected snapshot body: %s", raw)
		}
	})

	t.Run("hits X-Accel-Redirect behind Nginx without loading full db state", func(t *testing.T) {
		before := fullLoadCount
		req := httptest.NewRequest(http.MethodGet, currentURL, nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set(snapshot.AccelHeader, "1")
		req.Header.Set("Accept-Encoding", "gzip, br")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || fullLoadCount != before {
			t.Fatalf("expected accel hit without full db load: code=%d fullLoad=%d->%d", rec.Code, before, fullLoadCount)
		}
		wantAccel := "/_internal/planet-terrain/7/" + terrain_service.SnapshotFileName(doc.SchemaVersion, doc.Revision, doc.ContentHash)
		if rec.Header().Get("X-Accel-Redirect") != wantAccel {
			t.Fatalf("X-Accel-Redirect=%q want %q", rec.Header().Get("X-Accel-Redirect"), wantAccel)
		}
		if rec.Header().Get("ETag") != expectedETag {
			t.Fatalf("ETag=%q want %q", rec.Header().Get("ETag"), expectedETag)
		}
	})

	t.Run("returns 304 on If-None-Match without reading full db state", func(t *testing.T) {
		before := fullLoadCount
		req := httptest.NewRequest(http.MethodGet, currentURL, nil)
		req.Header.Set("If-None-Match", expectedETag)
		req.Header.Set(snapshot.AccelHeader, "1")
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotModified || fullLoadCount != before {
			t.Fatalf("expected 304 without full load: code=%d fullLoad=%d->%d", rec.Code, before, fullLoadCount)
		}
		if rec.Header().Get("X-Accel-Redirect") != "" {
			t.Fatalf("304 must not emit X-Accel-Redirect")
		}
	})

	t.Run("direct request without Nginx header gets full JSON response", func(t *testing.T) {
		before := fullLoadCount
		req := httptest.NewRequest(http.MethodGet, currentURL, nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || fullLoadCount != before+1 {
			t.Fatalf("expected direct JSON response: code=%d fullLoad=%d->%d", rec.Code, before, fullLoadCount)
		}
		if rec.Header().Get("X-Accel-Redirect") != "" {
			t.Fatalf("direct response must not emit X-Accel-Redirect")
		}
		if !strings.Contains(rec.Body.String(), `"contentHash":"abc123def456"`) {
			t.Fatalf("unexpected direct body: %s", rec.Body.String())
		}
	})

	t.Run("旧版请求不使用新版快照，两个读取版本分别命中自己的 ETag", func(t *testing.T) {
		oldETag := terrain_service.BuildPublishedETag(7, terrain_service.PreviousSchemaVersion, doc.Revision, doc.ContentHash)
		for _, suffix := range []string{"", "?schemaVersion=10"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/planet/7/terrain"+suffix, nil)
			req.Header.Set("Accept", "application/json")
			req.Header.Set("If-None-Match", expectedETag)
			req.Header.Set(snapshot.AccelHeader, "1")
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Header().Get("ETag") != oldETag ||
				rec.Header().Get("X-Accel-Redirect") != "" || !strings.Contains(rec.Body.String(), `"schemaVersion":10`) {
				t.Fatal(rec.Code, rec.Header(), rec.Body.String())
			}
			before := fullLoadCount
			for _, tag := range []string{oldETag, "W/" + oldETag} {
				req.Header.Set("If-None-Match", tag)
				rec = httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusNotModified || before != fullLoadCount {
					t.Fatal("旧协议缓存没有命中", tag)
				}
			}
		}
	})

	t.Run("拒绝超出兼容范围的版本", func(t *testing.T) {
		for _, version := range []string{"9", "12", "wrong"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/planet/7/terrain?schemaVersion="+version, nil)
			req.Header.Set("Accept", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatal(version, rec.Code)
			}
		}
	})

	t.Run("legacy schema version bypasses meta 304 and migrates through GetPublished", func(t *testing.T) {
		legacyMeta := &terrain_service.PublishedMeta{
			SchemaVersion: terrain_service.CurrentSchemaVersion() - 1,
			Revision:      5,
			ContentHash:   "legacyhash",
			Found:         true,
		}
		loadPublishedTerrainMeta = func(planetId int) (*terrain_service.PublishedMeta, error) {
			return legacyMeta, nil
		}
		before := fullLoadCount
		req := httptest.NewRequest(http.MethodGet, currentURL, nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("If-None-Match", terrain_service.BuildPublishedETag(7, legacyMeta.SchemaVersion, legacyMeta.Revision, legacyMeta.ContentHash))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || fullLoadCount != before+1 {
			t.Fatalf("expected legacy schema to fall through to GetPublished: code=%d fullLoad=%d->%d", rec.Code, before, fullLoadCount)
		}
	})
}
