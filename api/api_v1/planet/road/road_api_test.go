package road_api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"senspace/domain/ds"
	"senspace/middleware"
	"senspace/pkg/app/contextx"
	"senspace/pkg/app/security"
	"senspace/pkg/setting"
	road_service "senspace/service/planet/road"
	"senspace/service/planet/snapshot"

	"github.com/gin-gonic/gin"
)

func TestSavePublishedRejectsOversizedRequestBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(middleware.ErrHandler())
	router.PUT("/api/v1/planet/:planetId/roads", func(c *gin.Context) {
		c.Set("user", &security.JwtUser{Id: 1, PlanetId: 1})
		c.Next()
	}, contextx.WithAppContext(SavePublished))

	oversized := `{"expectedRevision":0,"schemaVersion":4,"state":"` +
		strings.Repeat("a", road_service.MaxSaveRequestBodyBytes) + `"}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/planet/1/roads", bytes.NewBufferString(oversized))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.ContentLength = -1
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
}

func TestGetPublishedRoadSnapshotAndAccelRedirect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = t.TempDir()
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	origMeta := loadPublishedRoadMeta
	origDoc := loadPublishedRoad
	defer func() {
		loadPublishedRoadMeta = origMeta
		loadPublishedRoad = origDoc
	}()

	doc := &road_service.DocumentResponse{
		SchemaVersion: road_service.CurrentSchemaVersion(),
		Revision:      3,
		UpdatedAt:     "2026-12-09T00:00:00Z",
		ContentHash:   "roadhash999",
		State:         json.RawMessage(`{"nodes":[],"edges":[]}`),
	}
	meta := &road_service.PublishedMeta{
		SchemaVersion: doc.SchemaVersion,
		Revision:      doc.Revision,
		ContentHash:   doc.ContentHash,
		Found:         true,
	}
	expectedETag := road_service.BuildPublishedETag(9, doc.SchemaVersion, doc.Revision, doc.ContentHash)

	fullLoadCount := 0
	loadPublishedRoadMeta = func(planetId int) (*road_service.PublishedMeta, error) {
		return meta, nil
	}
	loadPublishedRoad = func(planetId int) (*road_service.DocumentResponse, error) {
		fullLoadCount++
		return doc, nil
	}

	router := gin.New()
	router.Use(middleware.ErrHandler())
	router.GET("/api/v1/planet/:planetId/roads", GetPublished)

	t.Run("missing road snapshot self-heals on first read", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/planet/9/roads", nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set(snapshot.AccelHeader, "1")
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || fullLoadCount != 1 {
			t.Fatalf("expected fallback once, got code=%d fullLoad=%d", rec.Code, fullLoadCount)
		}
		if !road_service.HasPublishedSnapshot(9, meta) {
			t.Fatal("expected road snapshot to be self-healed")
		}
		filePath := filepath.Join(
			ds.PlanetTerrainSnapshotsRoot(),
			"9",
			road_service.SnapshotFileName(doc.SchemaVersion, doc.Revision, doc.ContentHash),
		)
		raw, err := snapshot.ReadGzip(filePath, 1<<20)
		if err != nil || !strings.Contains(string(raw), `"contentHash":"roadhash999"`) {
			t.Fatalf("unexpected road snapshot: err=%v body=%s", err, raw)
		}
	})

	t.Run("serves X-Accel-Redirect once snapshot exists", func(t *testing.T) {
		before := fullLoadCount
		req := httptest.NewRequest(http.MethodGet, "/api/v1/planet/9/roads", nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set(snapshot.AccelHeader, "1")
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || fullLoadCount != before {
			t.Fatalf("expected accel hit without db load: code=%d fullLoad=%d->%d", rec.Code, before, fullLoadCount)
		}
		want := "/_internal/planet-terrain/9/" + road_service.SnapshotFileName(doc.SchemaVersion, doc.Revision, doc.ContentHash)
		if rec.Header().Get("X-Accel-Redirect") != want {
			t.Fatalf("X-Accel-Redirect=%q want %q", rec.Header().Get("X-Accel-Redirect"), want)
		}
	})

	t.Run("returns 304 on ETag match", func(t *testing.T) {
		before := fullLoadCount
		req := httptest.NewRequest(http.MethodGet, "/api/v1/planet/9/roads", nil)
		req.Header.Set("If-None-Match", expectedETag)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotModified || fullLoadCount != before {
			t.Fatalf("expected 304 without full load: code=%d fullLoad=%d->%d", rec.Code, before, fullLoadCount)
		}
	})
}
