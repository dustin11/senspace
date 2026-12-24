package auth_api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"senspace/pkg/app/security"
	"senspace/pkg/setting/consts"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSession(t *testing.T) {
	for _, tc := range []struct {
		name          string
		user, refresh bool
		status        int
	}{
		{"guest", false, false, 200}, {"refresh", false, true, 401}, {"logged in", true, true, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", nil)
			c.Request.Header.Set("Accept", "application/json")
			if tc.user {
				c.Set("user", &security.JwtUser{Id: 123})
			}
			if tc.refresh {
				c.Request.AddCookie(&http.Cookie{Name: consts.REFRESH_TOKEN, Value: "test"})
			}
			Session(c)
			require.Equal(t, tc.status, w.Code)
			require.Contains(t, w.Header().Get("Cache-Control"), "no-store")
			if tc.user {
				require.Contains(t, w.Body.String(), "123")
			} else if !tc.refresh {
				require.Contains(t, w.Body.String(), `"data":null`)
			}
		})
	}
}
