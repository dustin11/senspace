package auth_api

import (
	"net/http"
	"senspace/pkg/app"
	"senspace/pkg/bizerr"
	"senspace/pkg/e"
	"senspace/pkg/i18n"
	"senspace/pkg/logging"
	"senspace/pkg/setting/consts"
	"senspace/service/auth_service"
	"strings"

	"github.com/gin-gonic/gin"
)

// Session 在刷新 Cookie 的路径内探测登录状态。匿名访客不触发刷新，失效的访问凭据仍由客户端按原流程续期。
func Session(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	user, ok := c.Get("user")
	if !ok {
		if refresh, err := c.Cookie(consts.REFRESH_TOKEN); err == nil && refresh != "" {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
	}
	app.Response(c, e.SuccessData(user))
}

// @Summary 获取登录 Nonce
// @Tags 认证
// @Param		addr			path		string	true	"用户addr"
// @Success 200 {object} e.Error
// @Router /api/v1/auth/nonce/{addr} [get]
func GetNonce(c *gin.Context) {
	addr := c.Param("addr")
	// 参数校验改为统一抛出参数错误
	e.PanicIfParameterError(addr == "", "地址不能为空")
	e.PanicIfParameterError(!strings.HasPrefix(addr, "0x") || len(addr) != 42, "无效的钱包地址")

	nonce := auth_service.GenerateNonce(strings.ToLower(addr))

	app.Response(c, e.SuccessData(map[string]string{"nonce": nonce}))
}

// SIWE 登录请求。
type LoginReq struct {
	// Message 是待校验的 SIWE 标准消息。
	Message string `json:"message" binding:"required"`
	// Signature 是钱包对消息生成的签名。
	Signature string `json:"signature" binding:"required"`
}

// @Summary SIWE 登录
// @Tags 认证
// @Param data body LoginReq true "登录数据"
// @Success 200 {object} e.Error
// @Router /api/v1/auth/verify [post]
func Verify(c *gin.Context) {
	c.Header("X-Senspace-Auth-Verify", "v2")

	var req LoginReq
	if err := c.ShouldBindJSON(&req); err != nil {
		e.PanicIfParameterError(err != nil, "参数错误")
	}

	lang := i18n.GetLang(c)

	// auth_service 在内部遇到问题会直接 panic
	accessToken, refreshToken, user := auth_service.VerifyAndLogin(
		req.Message,
		req.Signature,
		c.ClientIP(),
		c.Request.UserAgent(),
		lang,
	)

	// 设置 Cookie
	setAuthCookies(c, accessToken, refreshToken)

	app.Response(c, e.SuccessData(map[string]interface{}{
		"user": user.ToJwtUser(),
	}))
}

// @Summary 刷新 Token
// @Tags 认证
// @Success 200 {object} e.Error
// @Router /api/v1/auth/refresh [post]
func Refresh(c *gin.Context) {
	refreshToken, err := c.Cookie(consts.REFRESH_TOKEN)
	if err != nil || refreshToken == "" {
		// Cookie 缺失时同步清理残留 Access Token，避免前端继续误判登录态。
		clearAuthCookies(c)
		e.PanicIfUnauthorizedErr(true, "缺少刷新令牌")
	}

	lang := i18n.GetLang(c)

	newAccess, newRefresh, refreshErr := auth_service.RefreshToken(
		refreshToken,
		c.ClientIP(),
		c.Request.UserAgent(),
		lang,
	)
	if refreshErr != nil {
		if bizerr.IsKind(refreshErr, bizerr.KindUnauthorized) {
			// 仅鉴权失败清理 Cookie；数据库等内部错误保留会话，允许稍后重试。
			clearAuthCookies(c)
		}
		bizerr.PanicHTTP(refreshErr)
	}

	setAuthCookies(c, newAccess, newRefresh)
	app.Response(c, e.Success)
}

// @Summary 登出
// @Tags 认证
// @Success 200 {object} e.Error
// @Router /api/v1/auth/logout [post]
func Logout(c *gin.Context) {
	refreshToken, _ := c.Cookie(consts.REFRESH_TOKEN)
	lang := i18n.GetLang(c)
	if refreshToken != "" {
		// 错误不中断登出流程
		if err := auth_service.Logout(refreshToken, lang); err != nil {
			logging.Error("Logout error:", err)
		}
	}
	clearAuthCookies(c)
	app.Response(c, e.Success)
}

// 设置 Cookie
// func setAuthCookies(c *gin.Context, access, refresh string) {
// 	// Access Token: 短期，HttpOnly 时间以秒为单位
// 	c.SetCookie(consts.ACCESS_TOKEN, access, 60*10, "/", "", false, true)
// 	// Refresh Token: 长期，HttpOnly, Path 限定在 refresh 接口更安全（可选）
// 	c.SetCookie(consts.REFRESH_TOKEN, refresh, 3600*24*30, "/", "", false, true)
// }

func setAuthCookies(ctx *gin.Context, access, refresh string) {
	// 使用 consts 中统一的过期配置，MaxAge 以秒为单位
	accessMaxAge := int(consts.AccessTokenTTL.Seconds())
	refreshMaxAge := int(consts.RefreshTokenTTL.Seconds())
	secure, sameSite := cookieSecurity(ctx)
	ctx.Header("X-Senspace-Auth-Cookie-Secure", boolHeader(secure))
	logging.Info("set auth cookies secure=", secure, " sameSite=", sameSite, " forwardedProto=", ctx.GetHeader("X-Forwarded-Proto"), " host=", ctx.Request.Host)

	// 清理历史上 path=/ 的 access_token，避免它继续污染静态资源请求。
	http.SetCookie(ctx.Writer, &http.Cookie{
		Name:     consts.ACCESS_TOKEN,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
		MaxAge:   -1,
	})

	// Access token cookie
	http.SetCookie(ctx.Writer, &http.Cookie{
		Name:     consts.ACCESS_TOKEN,
		Value:    access,
		Path:     "/api/v1",
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
		MaxAge:   accessMaxAge,
	})

	// Refresh token cookie（可限制 Path 到 refresh 接口以降低暴露面）
	http.SetCookie(ctx.Writer, &http.Cookie{
		Name:     consts.REFRESH_TOKEN,
		Value:    refresh,
		Path:     "/api/v1/auth", // 建议限定到刷新相关路径
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
		MaxAge:   refreshMaxAge,
	})
}

func cookieSecurity(ctx *gin.Context) (bool, http.SameSite) {
	secure := ctx.Request.TLS != nil || strings.EqualFold(ctx.GetHeader("X-Forwarded-Proto"), "https")
	if secure {
		return true, http.SameSiteNoneMode
	}
	return false, http.SameSiteLaxMode
}

func boolHeader(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// 清除 Cookie
func clearAuthCookies(c *gin.Context) {
	secure, sameSite := cookieSecurity(c)
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     consts.ACCESS_TOKEN,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
		MaxAge:   -1,
	})
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     consts.ACCESS_TOKEN,
		Value:    "",
		Path:     "/api/v1",
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
		MaxAge:   -1,
	})
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     consts.REFRESH_TOKEN,
		Value:    "",
		Path:     "/api/v1/auth",
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
		MaxAge:   -1,
	})
}
