package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"senspace/pkg/app/security"

	"github.com/gin-gonic/gin"
)

func TestMemoryRateLimiterAllowsBurstRefillsAndEvicts(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	limiter := newMemoryRateLimiter(60, 2)
	limiter.now = func() time.Time { return now }
	limiter.maxBuckets = 2

	if ok, _ := limiter.allow("user:1"); !ok {
		t.Fatal("第 1 次请求应放行")
	}
	if ok, _ := limiter.allow("user:1"); !ok {
		t.Fatal("第 2 次突发请求应放行")
	}
	if ok, wait := limiter.allow("user:1"); ok || wait < time.Second {
		t.Fatalf("超出突发配额应被拦截，got ok=%v wait=%v", ok, wait)
	}

	now = now.Add(time.Second)
	if ok, _ := limiter.allow("user:1"); !ok {
		t.Fatal("补充令牌后应放行")
	}

	now = now.Add(time.Second)
	limiter.allow("user:2")
	now = now.Add(time.Second)
	limiter.allow("user:3")
	if len(limiter.buckets) > 2 {
		t.Fatalf("令牌桶数量未受 maxBuckets 限制: %d", len(limiter.buckets))
	}
	if _, exists := limiter.buckets["user:1"]; exists {
		t.Fatal("最久未访问的桶应被淘汰")
	}
}

func TestRateLimitMiddlewareReturns429AndKeysByUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/ping", func(c *gin.Context) {
		if c.GetHeader("X-Test-User") == "7" {
			c.Set("user", &security.JwtUser{Id: 7})
		} else if c.GetHeader("X-Test-User") == "8" {
			c.Set("user", &security.JwtUser{Id: 8})
		}
		c.Next()
	}, RateLimit(60, 1, RateLimitByUserOrIP), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	doReq := func(userHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("X-Test-User", userHeader)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	if rec := doReq("7"); rec.Code != http.StatusOK {
		t.Fatalf("用户 7 首次请求期望 200，got %d", rec.Code)
	}
	// 同 IP 的不同用户应独立计数。
	if rec := doReq("8"); rec.Code != http.StatusOK {
		t.Fatalf("用户 8 首次请求期望 200，got %d", rec.Code)
	}
	rec := doReq("7")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("用户 7 超限期望 429，got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 响应缺少 Retry-After 头")
	}
	var payload struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Code != 200429 {
		t.Fatalf("429 响应体无效: %s (%v)", rec.Body.String(), err)
	}
}
