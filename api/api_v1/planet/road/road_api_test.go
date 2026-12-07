package road_api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"senspace/middleware"
	"senspace/pkg/app/contextx"
	"senspace/pkg/app/security"
	road_service "senspace/service/planet/road"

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
