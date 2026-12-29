package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/monthcard"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestNewYearPaymentGates(t *testing.T) {
	r := gin.New()
	login := func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 9, AccountType: service.AccountTypePersonal})
		c.Next()
	}
	adminAuth := func(c *gin.Context) {
		if c.GetHeader("X-Test-Admin") != "admin" {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
		login(c)
	}
	RegisterPaymentRoutes(r.Group("/api/v1"), &handler.PaymentHandler{GroupBuy: handler.NewGroupBuyHandler(monthcard.NewStore(nil))},
		&handler.PaymentWebhookHandler{}, &admin.PaymentHandler{}, login, adminAuth, func(c *gin.Context) { c.Next() }, nil, nil, nil,
		func(c *gin.Context) { c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"reason": "STEP_UP_REQUIRED"}) })
	for _, path := range []string{"/payment/enterprise-rewards", "/payment/enterprise-rewards/1/stop", "/group-buy/gift-schedules", "/group-buy/gift-schedules/1/cancel"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin"+path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code, path)
		req.Header.Set("X-Test-Admin", "admin")
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code, path)
		require.Contains(t, w.Body.String(), "STEP_UP_REQUIRED")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/payment/enterprise-rewards/current", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"campaign":null`)
}
