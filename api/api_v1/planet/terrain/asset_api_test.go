package terrain_api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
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
			Version:  1,
			Total:    1,
			Page:     1,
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
			AssetId:        id,
			ContentHash:    "hash1234",
			MimeType:       "model/gltf-binary",
			ETag:           `"terrain-asset-dyn-model:desert-tent-r1-hash1234"`,
			CacheControl:   "public, max-age=31536000, immutable",
			InternalPrefix: "/_internal/terrain-assets/",
			RelURLPath:     "model/desert-tent/desert-tent-r1-hash1234.glb",
			FullPath:       filePath,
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

func TestTerrainContinentAPI_ManifestAndAccelFile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origManifest := getContinentManifest
	origFile := resolveContinentFile
	defer func() {
		getContinentManifest = origManifest
		resolveContinentFile = origFile
	}()

	getContinentManifest = func(continentID string, callerUserID uint64) (*terrain_service.ContinentAssetManifest, string, error) {
		return &terrain_service.ContinentAssetManifest{
			SchemaVersion: 1,
			ContinentId:   "1",
			Name:          "童话大陆",
			Origin:        terrain_service.AssetOriginOfficial,
			Revision:      1,
		}, `"continent-manifest-1-r1-abc"`, nil
	}
	resolveContinentFile = func(continentID, relPath, requestedVersion string, callerUserID uint64) (*terrain_service.AssetFileAccess, error) {
		return &terrain_service.AssetFileAccess{
			AssetId:        "1:" + relPath,
			MimeType:       "model/gltf-binary",
			ETag:           `"continent-file-1-v1"`,
			CacheControl:   "public, max-age=31536000, immutable",
			InternalPrefix: "/_internal/terrain-continents/",
			RelURLPath:     "1/" + relPath,
		}, nil
	}

	router := gin.New()
	router.GET("/api/v1/terrain-continents/:id/manifest", GetContinentManifest)
	router.GET("/api/v1/terrain-continents/:id/files/*filepath", GetContinentFile)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-continents/1/manifest", nil)
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for manifest, got %d", rec.Code)
	}
	if rec.Header().Get("ETag") != `"continent-manifest-1-r1-abc"` {
		t.Fatalf("unexpected manifest ETag: %q", rec.Header().Get("ETag"))
	}

	fileReq := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-continents/1/files/models/fairytale-clock-kit.glb?v=h0", nil)
	fileReq.Header.Set(snapshot.AccelHeader, "1")
	fileRec := httptest.NewRecorder()
	router.ServeHTTP(fileRec, fileReq)
	if fileRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for continent file, got %d", fileRec.Code)
	}
	wantAccel := "/_internal/terrain-continents/1/models/fairytale-clock-kit.glb"
	if got := fileRec.Header().Get("X-Accel-Redirect"); got != wantAccel {
		t.Fatalf("expected X-Accel-Redirect %q, got %q", wantAccel, got)
	}
}

func TestTerrainAssetAPI_AICatalogAndNormalUpload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origCatalog := getTerrainAssetCatalog
	origSave := saveTerrainAsset
	defer func() {
		getTerrainAssetCatalog = origCatalog
		saveTerrainAsset = origSave
	}()

	var gotCatalogContinent string
	getTerrainAssetCatalog = func(continentID string, callerUserID uint64) (*terrain_service.AITerrainCatalogResponse, error) {
		gotCatalogContinent = continentID
		return &terrain_service.AITerrainCatalogResponse{
			SchemaVersion: 1,
			ContinentId:   continentID,
			Primitives:    []string{"box", "arch"},
		}, nil
	}

	var uploaded terrain_service.SaveAssetRequest
	saveTerrainAsset = func(req terrain_service.SaveAssetRequest, user *security.JwtUser) (*terrain_service.AssetResponse, error) {
		uploaded = req
		return &terrain_service.AssetResponse{
			Id:               "continent:1002:tex:sandstone",
			Scope:            terrain_service.AssetScopeContinent,
			OwnerContinentId: "1002",
			Kind:             terrain_service.AssetKindTexture,
			NormalFormat:     "png",
			RoughnessStorage: req.RoughnessStorage,
		}, nil
	}

	router := gin.New()
	router.GET("/api/v1/terrain-assets/catalog", GetAssetCatalog)
	router.POST("/api/v1/terrain-assets", func(c *gin.Context) {
		UploadAsset(&contextx.AppContext{
			Gin:  c,
			User: &security.JwtUser{Id: 7},
		})
	})

	catReq := httptest.NewRequest(http.MethodGet, "/api/v1/terrain-assets/catalog?continentId=1002", nil)
	catReq.Header.Set("Accept", "application/json")
	catRec := httptest.NewRecorder()
	router.ServeHTTP(catRec, catReq)
	if catRec.Code != http.StatusOK || gotCatalogContinent != "1002" {
		t.Fatalf("expected catalog 200 for 1002, got %d (%q)", catRec.Code, gotCatalogContinent)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("id", "sandstone")
	_ = mw.WriteField("scope", "continent")
	_ = mw.WriteField("ownerContinentId", "1002")
	_ = mw.WriteField("kind", "texture")
	_ = mw.WriteField("name", "AI 砂岩")
	_ = mw.WriteField("roughnessStorage", "separate")
	_ = mw.WriteField("metaJson", `{"tags":["desert","rock"]}`)
	fw, _ := mw.CreateFormFile("file", "basecolor.png")
	_, _ = fw.Write([]byte("fake-basecolor"))
	nw, _ := mw.CreateFormFile("normalFile", "normal.png")
	_, _ = nw.Write([]byte("fake-normal"))
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/api/v1/terrain-assets", &body)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Accept", "application/json")
	upRec := httptest.NewRecorder()
	router.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for PBR upload, got %d body=%s", upRec.Code, upRec.Body.String())
	}
	if string(uploaded.NormalRawBytes) != "fake-normal" || uploaded.RoughnessStorage != "separate" || uploaded.MetaJson != `{"tags":["desert","rock"]}` {
		t.Fatalf("unexpected PBR upload fields: %+v", uploaded)
	}
}

func TestTerrainAssetAPI_PrivateCacheHeadersAndHeadSupport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origList := listTerrainAssets
	origGet := getTerrainAsset
	origGetCaller := getTerrainAssetForCaller
	origCatalog := getTerrainAssetCatalog
	origResolveContinent := resolveContinentFile
	defer func() {
		listTerrainAssets = origList
		getTerrainAsset = origGet
		getTerrainAssetForCaller = origGetCaller
		getTerrainAssetCatalog = origCatalog
		resolveContinentFile = origResolveContinent
	}()

	tmpDir := t.TempDir()
	glbPath := filepath.Join(tmpDir, "clock.glb")
	if err := os.WriteFile(glbPath, []byte("glTF-head-test"), 0o644); err != nil {
		t.Fatal(err)
	}

	listTerrainAssets = func(query terrain_service.AssetListQuery) (*terrain_service.AssetListResponse, error) {
		return &terrain_service.AssetListResponse{Version: 1, Assets: []terrain_service.AssetResponse{}, Page: 1, PageSize: 24}, nil
	}
	getTerrainAsset = func(id string) (*terrain_service.AssetResponse, error) {
		return &terrain_service.AssetResponse{Id: id, Scope: terrain_service.AssetScopeShared, Visibility: terrain_service.AssetVisibilityPublic}, nil
	}
	getTerrainAssetForCaller = func(id string, callerID uint64) (*terrain_service.AssetResponse, error) {
		return &terrain_service.AssetResponse{Id: id, Scope: terrain_service.AssetScopeContinent, Visibility: terrain_service.AssetVisibilityPrivate}, nil
	}
	getTerrainAssetCatalog = func(continentID string, callerUserID uint64) (*terrain_service.AITerrainCatalogResponse, error) {
		return &terrain_service.AITerrainCatalogResponse{SchemaVersion: 1}, nil
	}
	resolveContinentFile = func(continentID, relPath, requestedVersion string, callerUserID uint64) (*terrain_service.AssetFileAccess, error) {
		return &terrain_service.AssetFileAccess{
			AssetId:        continentID + ":" + relPath,
			MimeType:       "model/gltf-binary",
			ETag:           `"continent-file-1-abcdef1234567890"`,
			CacheControl:   "public, max-age=300",
			InternalPrefix: "/_internal/terrain-continents/",
			RelURLPath:     continentID + "/" + relPath,
			FullPath:       glbPath,
		}, nil
	}

	router := gin.New()
	optionalAuthSim := func(c *gin.Context) {
		if c.GetHeader("X-Test-User") == "1" {
			c.Set("user", &security.JwtUser{Id: 42})
		}
		c.Next()
	}
	router.GET("/api/v1/terrain-assets", optionalAuthSim, ListAssets)
	router.GET("/api/v1/terrain-assets/catalog", optionalAuthSim, GetAssetCatalog)
	router.GET("/api/v1/terrain-assets/:id", optionalAuthSim, GetAsset)
	router.HEAD("/api/v1/terrain-continents/:id/files/*filepath", GetContinentFile)

	// 匿名请求公共目录返回 public + Vary: Cookie；登录态一律返回 private, no-store 防缓存串号。
	for _, path := range []string{"/api/v1/terrain-assets", "/api/v1/terrain-assets/catalog", "/api/v1/terrain-assets/dyn-model:rock"} {
		anonReq := httptest.NewRequest(http.MethodGet, path, nil)
		anonReq.Header.Set("Accept", "application/json")
		anonRec := httptest.NewRecorder()
		router.ServeHTTP(anonRec, anonReq)
		if anonRec.Code != http.StatusOK || anonRec.Header().Get("Cache-Control") != "public, max-age=30" || anonRec.Header().Get("Vary") != "Cookie" {
			t.Fatalf("unexpected anon cache headers for %s: code=%d cc=%q vary=%q", path, anonRec.Code, anonRec.Header().Get("Cache-Control"), anonRec.Header().Get("Vary"))
		}

		authReq := httptest.NewRequest(http.MethodGet, path, nil)
		authReq.Header.Set("Accept", "application/json")
		authReq.Header.Set("X-Test-User", "1")
		authRec := httptest.NewRecorder()
		router.ServeHTTP(authRec, authReq)
		if authRec.Code != http.StatusOK || authRec.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("unexpected authed cache headers for %s: code=%d cc=%q", path, authRec.Code, authRec.Header().Get("Cache-Control"))
		}
	}

	// HEAD 直连兜底返回 200、Content-Length 且空响应体。
	headReq := httptest.NewRequest(http.MethodHead, "/api/v1/terrain-continents/1/files/models/clock.glb", nil)
	headRec := httptest.NewRecorder()
	router.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK || headRec.Header().Get("Content-Length") != "14" || headRec.Body.Len() != 0 {
		t.Fatalf("unexpected HEAD fallback response: code=%d len=%q body=%d", headRec.Code, headRec.Header().Get("Content-Length"), headRec.Body.Len())
	}
}
