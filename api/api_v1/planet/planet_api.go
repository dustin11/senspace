package planet_api

import (
	"strconv"

	"senspace/pkg/app"
	"senspace/pkg/bizerr"
	"senspace/pkg/e"
	"senspace/service/planet/planet"

	"github.com/gin-gonic/gin"
)

// 公开查询已登记的星球，拒绝保留号、前导零及超出浏览器安全整数范围的编号。
func GetMeta(c *gin.Context) {
	raw := c.Param("planetId")
	id, err := strconv.ParseUint(raw, 10, 53)
	e.PanicIfParameterError(err != nil || strconv.FormatUint(id, 10) != raw, "星球编号无效")
	meta, err := planet.GetMeta(id)
	bizerr.PanicHTTP(err)
	app.Response(c, e.SuccessData(meta))
}
