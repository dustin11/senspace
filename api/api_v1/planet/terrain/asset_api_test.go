package terrain_api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"senspace/pkg/app/contextx"
	"senspace/pkg/app/security"
	"senspace/service/planet/snapshot"
	terrain_service "senspace/service/planet/terrain"

	"github.com/gin-gonic/gin"
)

func TestTerrainAssetAPI_PublicFileAccelAndAuthenticatedUpload(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origList := listTerrainAssets
	origGet := getTerrainAsset
	origResolve := resolveTerrainAssetFile
	origFallback := readTerrainAssetFallback
	origSave := saveTerrainAsset
	origDelete := deleteTerrainAsset
	defer func() {
		listTerrainAssets = origList
		getTerrainAsset = origGet
		resolveTerrainAssetFile = origResolve
		readTerrainAssetFallback = origFallback
		saveTerrainAsset = origSave
		deleteTerrainAsset = origDelete
	}()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "desert-tent-r1-hash1234.glb")
	if _, err := snapshot.WriteRawBinaryAtomic(tmpDir, "desert-tent-r1-hash1234.glb", []byte("glb-bytes")); err != nil {
		t.Fatalf("write file: %v", err)
	}

	listTerrainAssets = func(query terrain_service.AssetListQuery) (*terrain_service.AssetListResponse, error) {
		return &terrain_service.AssetListResponse{
			Version: 1,
			Total:   1,
			Page:    1,
			PageSize: 24,
			Assets: []terrain_service.AssetResponse{{
				Id:          "dyn-model:desert-tent",
				Kind:        "model",
				Name:        "沙漠帐篷",
				Format:      "glb",
				MimeType:    "model/gltf-binary",
				ContentHash: "hash1234",
				FileUrl:     "/api/v1/terrain-assets/dyn-model:desert-tent/file?v=hash1234",
			}},
		}, nil
	}
	getTerrainAsset = func(id string) (*terrain_service.AssetResponse, error) {
		return &terrain_service.AssetResponse{
			Id:          id,
			Kind:        "model",
			Name:        "沙漠帐篷",
			ContentHash: "hash1234",
		}, nil
	}
	resolveTerrainAssetFile = func(id, requestedVersion, lod, format string) (*terrain_service.AssetFileAccess, error) {
		return &terrain_service.AssetFileAccess{
			AssetId:      id,
			ContentHash:  "hash1234",
			MimeType:     "model/gltf-binary",
			ETag:         `"terrain-asset-dyn-model:desert-tent-r1-hash1234"`,
			CacheControl: "public, max-age=31536000, immutable",
			RelURLPath:   "model/desert-tent/desert-tent-r1-hash1234.glb",
			FullPath:     filePath,
		}, nil
	}
	var uploadedReq terrain_service.SaveAssetRequest
	saveTerrainAsset = func(req terrain_service.SaveAssetRequest, user *security.JwtUser) (*terrain_service.AssetResponse, error) {
		uploadedReq = req
		return &terrain_service.AssetResponse{
			Id:       "dyn-model:desert-tent",
			Kind:     req.Kind,
			Name:     req.Name,
			Revision: 1,
		}, nil
	}
	deleteTerrainAsset = func(id string, user *security.JwtUser) error { return nil }

	router := gin.New()
	router.GET("/api/v1/terrain-assets", ListAssets)
	router.GET("/api/v1/terrain-assets/:id", GetAsset)
	router.GET("/api/v1/terrain-assets/:id/file", GetAssetFile)
	authed := router.Group("/api/v1/terrain-assets", func(c *gin.Context) {
		c.Set("user", &security.JwtUser{Id: 7})
		c.Next()
	})
	authed.POST("", contextx.WithAppContext(UploadAsset))
	authed.DELETE("/:id", contextx.WithAppContext(DeleteAsset))

	t.Run("public file uses X-Accel-Redirect behind Nginx", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-assets/dyn-model:desert-tent/file?v=hash1234", nil)
		req.Header.Set(snapshot.AccelHeader, "1")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		want := "/_internal/terrain-assets/model/desert-tent/desert-tent-r1-hash1234.glb"
		if got := rec.Header().Get("X-Accel-Redirect"); got != want {
			t.Fatalf("expected X-Accel-Redirect %q, got %q", want, got)
		}
		if got := rec.Header().Get("Content-Type"); got != "model/gltf-binary" {
			t.Fatalf("unexpected content-type: %q", got)
		}
	})

	t.Run("public file returns 304 on matching ETag", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-assets/dyn-model:desert-tent/file?v=hash1234", nil)
		req.Header.Set("If-None-Match", `"terrain-asset-dyn-model:desert-tent-r1-hash1234"`)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotModified {
			t.Fatalf("expected 304, got %d", rec.Code)
		}
	})

	t.Run("authenticated multipart upload forwards binary and metadata", func(t *testing.T) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("id", "desert-tent")
		_ = mw.WriteField("kind", "model")
		_ = mw.WriteField("name", "沙漠帐篷")
		_ = mw.WriteField("supportSurface", "true")
		fw, _ := mw.CreateFormFile("file", "tent.glb")
		_, _ = fw.Write([]byte("fake-glb-payload"))
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/terrain-assets", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		if uploadedReq.Id != "desert-tent" || !uploadedReq.SupportSurface || string(uploadedReq.RawBytes) != "fake-glb-payload" {
			t.Fatalf("unexpected upload payload: %+v", uploadedReq)
		}
		var env struct {
			Data terrain_service.AssetResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Data.Id != "dyn-model:desert-tent" {
			t.Fatalf("unexpected response body: %s", rec.Body.String())
		}
	})
}
