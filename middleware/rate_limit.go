package middleware

import (
	"fmt"
	"math"
	"net/http"
	"sync"
	"time"

	"senspace/pkg/app/security"
	"senspace/pkg/e"

	"github.com/gin-gonic/gin"
)

const (
	// 单个限流器允许驻留的最大键数量，避免伪造 IP 导致内存无限增长。
	maxRateLimitBuckets = 8192
	// 长时间未访问的令牌桶自动清理阈值。
	rateLimitBucketTTL = 10 * time.Minute
	// 两次清理之间的最小间隔。
	rateLimitSweepInterval = 2 * time.Minute
)

// rateLimitBucket 记录单个主体在令牌桶中的余量与最近访问时间。
type rateLimitBucket struct {
	tokens   float64
	lastSeen time.Time
}

// memoryRateLimiter 提供零外部依赖的进程内有界令牌桶限流器。
type memoryRateLimiter struct {
	mu            sync.Mutex
	refillPerSec  float64
	burst         float64
	maxBuckets    int
	bucketTTL     time.Duration
	sweepInterval time.Duration
	lastSweep     time.Time
	buckets       map[string]*rateLimitBucket
	now           func() time.Time
}

func newMemoryRateLimiter(refillPerMinute, burst int) *memoryRateLimiter {
	if refillPerMinute <= 0 {
		refillPerMinute = 1
	}
	if burst <= 0 {
		burst = 1
	}
	nowFn := time.Now
	return &memoryRateLimiter{
		refillPerSec:  float64(refillPerMinute) / 60.0,
		burst:         float64(burst),
		maxBuckets:    maxRateLimitBuckets,
		bucketTTL:     rateLimitBucketTTL,
		sweepInterval: rateLimitSweepInterval,
		lastSweep:     nowFn(),
		buckets:       make(map[string]*rateLimitBucket),
		now:           nowFn,
	}
}

func (l *memoryRateLimiter) allow(key string) (bool, time.Duration) {
	if key == "" {
		key = "anonymous"
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	if now.Sub(l.lastSweep) >= l.sweepInterval || len(l.buckets) >= l.maxBuckets {
		l.evictExpiredLocked(now)
	}
	bucket, exists := l.buckets[key]
	if !exists {
		if len(l.buckets) >= l.maxBuckets {
			l.evictOldestLocked()
		}
		l.buckets[key] = &rateLimitBucket{
			tokens:   l.burst - 1,
			lastSeen: now,
		}
		return true, 0
	}
	if elapsed := now.Sub(bucket.lastSeen).Seconds(); elapsed > 0 {
		bucket.tokens = math.Min(l.burst, bucket.tokens+elapsed*l.refillPerSec)
	}
	bucket.lastSeen = now
	if bucket.tokens >= 1 {
		bucket.tokens -= 1
		return true, 0
	}
	missing := 1 - bucket.tokens
	waitSeconds := missing / l.refillPerSec
	return false, time.Duration(math.Ceil(waitSeconds)) * time.Second
}

func (l *memoryRateLimiter) evictExpiredLocked(now time.Time) {
	for key, bucket := range l.buckets {
		if now.Sub(bucket.lastSeen) >= l.bucketTTL {
			delete(l.buckets, key)
		}
	}
	l.lastSweep = now
}

func (l *memoryRateLimiter) evictOldestLocked() {
	var oldestKey string
	var oldestTime time.Time
	first := true
	for key, bucket := range l.buckets {
		if first || bucket.lastSeen.Before(oldestTime) {
			oldestKey = key
			oldestTime = bucket.lastSeen
			first = false
		}
	}
	if !first {
		delete(l.buckets, oldestKey)
	}
}

// RateLimitByIP 按客户端 IP 生成限流键。
func RateLimitByIP(c *gin.Context) string {
	return "ip:" + c.ClientIP()
}

// RateLimitByUserOrIP 优先按已认证用户 ID 生成限流键，未认证时回退到客户端 IP。
func RateLimitByUserOrIP(c *gin.Context) string {
	if raw, exists := c.Get("user"); exists {
		switch user := raw.(type) {
		case *security.JwtUser:
			if user != nil && user.Id > 0 {
				return fmt.Sprintf("user:%d", user.Id)
			}
		case security.JwtUser:
			if user.Id > 0 {
				return fmt.Sprintf("user:%d", user.Id)
			}
		}
	}
	return RateLimitByIP(c)
}

// RateLimit 返回基于令牌桶的 Gin 限流中间件，超限时返回 HTTP 429。
func RateLimit(refillPerMinute, burst int, keyFunc func(*gin.Context) string) gin.HandlerFunc {
	limiter := newMemoryRateLimiter(refillPerMinute, burst)
	if keyFunc == nil {
		keyFunc = RateLimitByIP
	}
	return func(c *gin.Context) {
		allowed, retryAfter := limiter.allow(keyFunc(c))
		if !allowed {
			seconds := int(retryAfter.Seconds())
			if seconds < 1 {
				seconds = 1
			}
			c.Header("Retry-After", fmt.Sprintf("%d", seconds))
			c.AbortWithStatusJSON(http.StatusTooManyRequests, e.NewError(http.StatusTooManyRequests, 200429, "请求过于频繁，请稍后重试"))
			return
		}
		c.Next()
	}
}
