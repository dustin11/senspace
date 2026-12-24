package terrain_api

import (
	"strconv"

	"senspace/pkg/app"
	"senspace/pkg/app/contextx"
	"senspace/pkg/bizerr"
	"senspace/pkg/e"
	"senspace/service/planet/terrain"

	"github.com/gin-gonic/gin"
)

func continentID(c *contextx.AppContext) uint64 {
	id, err := terrain.ParseContinentID(c.Gin.Param("id"))
	bizerr.PanicHTTP(err)
	return id
}

// 注册登录用户的独立大陆。
func CreateContinent(c *contextx.AppContext) {
	var req terrain.CreateContinentRequest
	e.PanicParameterError(c.Gin.ShouldBindJSON(&req))
	row, err := terrain.CreateContinent(req, c.User)
	bizerr.PanicHTTP(err)
	app.Response(c.Gin, e.SuccessData(row))
}

// 列出我的大陆，包括草稿和归档。
func ListMyContinents(c *contextx.AppContext) {
	rows, err := terrain.ListMyContinents(c.User)
	bizerr.PanicHTTP(err)
	app.Response(c.Gin, e.SuccessData(rows))
}

// 修改大陆名称、可见性或发布状态。
func UpdateContinentMeta(c *contextx.AppContext) {
	var req terrain.UpdateContinentRequest
	e.PanicParameterError(c.Gin.ShouldBindJSON(&req))
	row, err := terrain.UpdateContinentMeta(continentID(c), req, c.User)
	bizerr.PanicHTTP(err)
	app.Response(c.Gin, e.SuccessData(row))
}

// 返回本次操作实际产生的归档或删除状态。
func DeleteContinent(c *contextx.AppContext) {
	status, err := terrain.ConfirmContinentRemoval(continentID(c), c.User, c.Gin.Query("expectedAction"))
	bizerr.PanicHTTP(err)
	app.Response(c.Gin, e.SuccessData(map[string]string{"status": status}))
}

// 查询当前作者大陆的引用和删除影响。
func GetContinentReferences(c *contextx.AppContext) {
	result, err := terrain.GetContinentReferences(continentID(c), c.User)
	bizerr.PanicHTTP(err)
	app.Response(c.Gin, e.SuccessData(result))
}

// 公开按星球编号查询该星球下属独立大陆列表（本人可见草稿与归档，访客仅可见公开已发布大陆）。
func ListPlanetContinents(c *gin.Context) {
	raw := c.Param("planetId")
	planetID, err := strconv.ParseUint(raw, 10, 53)
	e.PanicIfParameterError(err != nil || strconv.FormatUint(planetID, 10) != raw, "星球编号无效")
	callerID := optionalCallerUserID(c)
	rows, err := terrain.ListPlanetContinents(planetID, callerID)
	bizerr.PanicHTTP(err)
	if callerID != 0 {
		c.Header("Cache-Control", "private, no-store")
	} else {
		c.Header("Vary", "Cookie")
		c.Header("Cache-Control", "public, max-age=30")
	}
	app.Response(c, e.SuccessData(rows))
}
