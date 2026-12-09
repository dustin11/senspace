package terrain_api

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
	"senspace/pkg/bizerr"
	"senspace/pkg/setting"
	"senspace/service/planet/snapshot"
	terrain_service "senspace/service/planet/terrain"

	"github.com/gin-gonic/gin"
)

func TestTerrainTemplatePublicAndAuthedAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origRoot := setting.Config.App.RuntimeRootPath
	setting.Config.App.RuntimeRootPath = t.TempDir()
	defer func() { setting.Config.App.RuntimeRootPath = origRoot }()

	origList := listPublishedTemplates
	origPreview := getTemplatePreview
	origResolve := resolveTemplateAccess
	origInc := incrementTemplateUseCount
	origDelete := deleteTerrainTemplate
	defer func() {
		listPublishedTemplates = origList
		getTemplatePreview = origPreview
		resolveTemplateAccess = origResolve
		incrementTemplateUseCount = origInc
		deleteTerrainTemplate = origDelete
	}()

	fileName := terrain_service.TemplatePackageFileName(1, 2, "tplhash999")
	dir := filepath.Join(ds.TerrainTemplatesRoot(), "pine-valley")
	if _, err := snapshot.WriteAPIResponseGzipAtomic(dir, fileName, json.RawMessage(`{"schemaVersion":1,"id":"pine-valley","name":"幽谷松林"}`)); err != nil {
		t.Fatalf("write template snapshot fixture: %v", err)
	}
	fullPath := filepath.Join(dir, fileName)

	sampleEntry := terrain_service.TemplateIndexEntry{
		Id:                "pine-valley",
		Name:              "幽谷松林",
		Category:          "forest",
		Extent:            [3]float64{48, 1, 48},
		DefaultMaterialId: "grass",
		PackageUrl:        "/api/v1/terrain-templates/pine-valley/package?v=tplhash999",
		License:           terrain_service.TemplateLicenseUseOnly,
		AuthorId:          10,
		OriginAuthorId:    10,
		Revision:          2,
		ContentHash:       "tplhash999",
	}

	listPublishedTemplates = func(q terrain_service.TemplateListQuery) (*terrain_service.TemplateIndexResponse, error) {
		return &terrain_service.TemplateIndexResponse{
			Version:   1,
			Templates: []terrain_service.TemplateIndexEntry{sampleEntry},
			Total:     1,
			Page:      q.Page,
			PageSize:  q.PageSize,
		}, nil
	}
	getTemplatePreview = func(id string) (*terrain_service.TemplatePreviewResponse, error) {
		return &terrain_service.TemplatePreviewResponse{
			TemplateIndexEntry: sampleEntry,
			CanApply:           true,
			CanRemix:           false,
		}, nil
	}
	useCountHits := 0
	incrementTemplateUseCount = func(id string) { useCountHits++ }
	deleteTerrainTemplate = func(id string, user *security.JwtUser) error { return nil }

	router := gin.New()
	router.Use(middleware.ErrHandler())
	router.GET("/api/v1/terrain-templates", ListTemplates)
	router.GET("/api/v1/terrain-templates/:id/preview", GetTemplatePreview)
	authed := router.Group("/api/v1/terrain-templates", func(c *gin.Context) {
		c.Set("user", &security.JwtUser{Id: 20, PlanetId: 2})
		c.Next()
	})
	authed.GET("/:id/package", contextx.WithAppContext(GetTemplatePackage))
	authed.POST("", contextx.WithAppContext(SaveTemplate))
	authed.DELETE("/:id", contextx.WithAppContext(DeleteTemplate))

	t.Run("public list returns index without authentication", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-templates?category=forest&page=1", nil)
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pine-valley"`) {
			t.Fatalf("unexpected list response: code=%d body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), fileName) {
			t.Fatalf("public list must never leak internal packageFile: %s", rec.Body.String())
		}
	})

	t.Run("public preview returns metadata without leaking internal path", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-templates/pine-valley/preview", nil)
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"canApply":true`) {
			t.Fatalf("unexpected preview response: code=%d body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), fileName) {
			t.Fatalf("preview must never leak internal packageFile")
		}
	})

	t.Run("authed package hits X-Accel-Redirect behind Nginx with immutable cache", func(t *testing.T) {
		resolveTemplateAccess = func(id, v string, user *security.JwtUser) (*terrain_service.TemplatePackageAccess, error) {
			return &terrain_service.TemplatePackageAccess{
				TemplateId:   id,
				AuthorId:     10,
				Revision:     2,
				ContentHash:  "tplhash999",
				ETag:         terrain_service.BuildTemplatePackageETag(id, 2, "tplhash999"),
				CacheControl: "private, max-age=31536000, immutable",
				RelURLPath:   "pine-valley/" + fileName,
				FullPath:     fullPath,
			}, nil
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-templates/pine-valley/package?v=tplhash999", nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set(snapshot.AccelHeader, "1")
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		want := "/_internal/terrain-templates/pine-valley/" + fileName
		if rec.Header().Get("X-Accel-Redirect") != want {
			t.Fatalf("X-Accel-Redirect=%q want %q", rec.Header().Get("X-Accel-Redirect"), want)
		}
		if rec.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" {
			t.Fatalf("unexpected Cache-Control=%q", rec.Header().Get("Cache-Control"))
		}
		if useCountHits != 1 {
			t.Fatalf("expected useCount incremented once, got %d", useCountHits)
		}
	})

	t.Run("authed package direct fallback returns standard JSON envelope", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-templates/pine-valley/package?v=tplhash999", nil)
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("X-Accel-Redirect") != "" {
			t.Fatalf("expected direct JSON envelope, got code=%d accel=%q", rec.Code, rec.Header().Get("X-Accel-Redirect"))
		}
		var env struct {
			Code int                    `json:"code"`
			Data map[string]interface{} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Code != 0 || env.Data["id"] != "pine-valley" {
			t.Fatalf("unexpected fallback envelope: %s (%v)", rec.Body.String(), err)
		}
	})

	t.Run("authed package returns 304 when ETag matches", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-templates/pine-valley/package", nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("If-None-Match", terrain_service.BuildTemplatePackageETag("pine-valley", 2, "tplhash999"))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotModified {
			t.Fatalf("expected 304, got %d", rec.Code)
		}
	})

	t.Run("view-only template rejects download with 403", func(t *testing.T) {
		resolveTemplateAccess = func(id, v string, user *security.JwtUser) (*terrain_service.TemplatePackageAccess, error) {
			return nil, bizerr.Forbidden("该地块模板仅支持预览，未开放套用")
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-templates/pine-valley/package", nil)
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for view-only, got %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("save template rejects oversized request body with 413", func(t *testing.T) {
		oversized := `{"id":"big","package":"` + strings.Repeat("a", terrain_service.MaxSaveTemplateRequestBodyBytes) + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/terrain-templates", bytes.NewBufferString(oversized))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.ContentLength = -1
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413, got %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("delete template returns 200", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/terrain-templates/pine-valley", nil)
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":true`) {
			t.Fatalf("unexpected delete response: code=%d body=%s", rec.Code, rec.Body.String())
		}
	})
}
