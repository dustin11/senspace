package address_api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	address_domain "senspace/domain/planet/address"
	address_service "senspace/service/planet/address"

	"github.com/gin-gonic/gin"
)

func TestListAndResolvePublishedAddresses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevList := listPlanetAddresses
	prevResolve := resolvePlanetAddress
	t.Cleanup(func() {
		listPlanetAddresses = prevList
		resolvePlanetAddress = prevResolve
	})

	listPlanetAddresses = func(planetId int, filter address_service.ListFilter) ([]address_domain.SpatialAddress, error) {
		if planetId != 10001 || filter.EntityKind != "building" {
			t.Fatalf("unexpected list args: planetId=%d filter=%+v", planetId, filter)
		}
		return []address_domain.SpatialAddress{
			{EntityKind: address_domain.EntityKindBuilding, EntityUid: "asm-1", Code: "B001", FullAddress: "P10001/C01/B001", ShortCode: "B001"},
		}, nil
	}
	resolvePlanetAddress = func(planetId int, query string) (*address_domain.SpatialAddress, error) {
		if planetId != 10001 || query != "B001-101" {
			t.Fatalf("unexpected resolve args: planetId=%d query=%s", planetId, query)
		}
		return &address_domain.SpatialAddress{
			EntityKind:  address_domain.EntityKindRoom,
			EntityUid:   "room-1",
			Code:        "101",
			FullAddress: "P10001/C01/B001/101",
			ShortCode:   "B001-101",
		}, nil
	}

	router := gin.New()
	router.GET("/api/v1/planet/:planetId/addresses", ListPublished)
	router.GET("/api/v1/planet/:planetId/addresses/resolve", ResolvePublished)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/planet/10001/addresses?kind=building", nil)
	req.Header.Set("Accept", "application/json")
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Code int                             `json:"code"`
		Data []address_domain.SpatialAddress `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || len(listResp.Data) != 1 || listResp.Data[0].Code != "B001" {
		t.Fatalf("unexpected list response: %s", rec.Body.String())
	}

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/planet/10001/addresses/resolve?q=B001-101", nil)
	req2.Header.Set("Accept", "application/json")
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("unexpected resolve status: %d body=%s", rec2.Code, rec2.Body.String())
	}
	var resResp struct {
		Code int                           `json:"code"`
		Data address_domain.SpatialAddress `json:"data"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &resResp); err != nil || resResp.Data.ShortCode != "B001-101" {
		t.Fatalf("unexpected resolve response: %s", rec2.Body.String())
	}
}
