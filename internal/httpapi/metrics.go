package httpapi

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func (a api) scanFlowMetrics(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()
	registry, err := scanflow.GatherMetrics(ctx, a.svc.Store.Pool())
	if err != nil {
		log.Printf("httpapi: collect ScanFlow metrics: %v", err)
		http.Error(c.Writer, "ScanFlow metrics unavailable", http.StatusServiceUnavailable)
		return
	}
	promhttp.HandlerFor(registry, promhttp.HandlerOpts{}).ServeHTTP(c.Writer, c.Request)
}

// registerMetricsRoutes 注册指标路由。
func (a api) registerMetricsRoutes(r gin.IRoutes) {
	r.GET("/metrics", a.scanFlowMetrics)
}
