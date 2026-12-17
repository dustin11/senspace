package address_api

import (
	"strconv"

	"senspace/pkg/app"
	"senspace/pkg/bizerr"
	"senspace/pkg/e"
	address_service "senspace/service/planet/address"

	"github.com/gin-gonic/gin"
)

var (
	listPlanetAddresses  = address_service.ListByPlanet
	resolvePlanetAddress = address_service.Resolve
)

// ListPublished 公开查询星球已发布的空间地址索引列表。
func ListPublished(c *gin.Context) {
	planetId, err := strconv.Atoi(c.Param("planetId"))
	e.PanicIfParameterError(err != nil || planetId <= 0, "planetId无效")

	rows, err := listPlanetAddresses(planetId, address_service.ListFilter{
		EntityKind:   c.Query("kind"),
		ContinentUid: c.Query("continentUid"),
		Query:        c.Query("q"),
	})
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	app.Response(c, e.SuccessData(rows))
}

// ResolvePublished 公开按编号、短码、完整地址或实体ID精确解析单个空间地址。
func ResolvePublished(c *gin.Context) {
	planetId, err := strconv.Atoi(c.Param("planetId"))
	e.PanicIfParameterError(err != nil || planetId <= 0, "planetId无效")

	q := c.Query("q")
	e.PanicIfParameterError(q == "", "地址查询参数不能为空")

	row, err := resolvePlanetAddress(planetId, q)
	if err != nil {
		bizerr.PanicHTTP(err)
	}
	app.Response(c, e.SuccessData(row))
}
