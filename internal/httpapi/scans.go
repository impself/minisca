// Package httpapi 提供 Gin 路由、上传导入与会话查询。只读查询不领取执行资格。
package httpapi

import (
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
)

// NewRouter 组装当前已交付的路由。
func NewRouter(svc *app.Service) *gin.Engine {
	return newRouter(svc, defaultSSEPoll, defaultSSEHeartbeat)
}

// newRouter 供测试注入较短的 SSE 轮询与心跳间隔。
func newRouter(svc *app.Service, ssePoll, sseHeartbeat time.Duration) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	a := api{svc: svc, ssePoll: ssePoll, sseHeartbeat: sseHeartbeat}
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())
	protection := http.NewCrossOriginProtection()
	r.Use(func(c *gin.Context) {
		if err := protection.Check(c.Request); err != nil {
			respondError(c, http.StatusForbidden, "invalid_origin", "请求来源不受允许")
			c.Abort()
			return
		}
		c.Next()
	})
	// 路由按资源分组，各自在所属资源文件里注册；新增接口只改对应的那一组。
	a.registerScanRoutes(r)
	a.registerRunRoutes(r)
	a.registerSkillRoutes(r)
	a.registerAgentRoutes(r)
	a.registerProjectRoutes(r)
	a.registerModelProfileRoutes(r)
	a.registerFindingRoutes(r)
	a.registerWorkspaceRoutes(r)
	a.registerMetricsRoutes(r)
	a.registerGitHubRoutes(r)
	serveStatic(r)
	return r
}

// registerScanRoutes 注册源码导入与扫描查询路由。
func (a api) registerScanRoutes(r gin.IRoutes) {
	r.POST("/api/scans", limitBody(maxUploadBytes), a.createScan)
	r.POST("/api/scans/git", limitBody(smallJSONBodyBytes), a.createGitScan)
	r.POST("/api/scans/sample", limitBody(smallJSONBodyBytes), a.createSample)
	r.GET("/api/scans", a.listScans)
	r.GET("/api/scans/:id", a.scanDetails)
	r.DELETE("/api/scans/:id", a.deleteScan)
	r.GET("/api/scans/:id/files", a.listSnapshotFiles)
	r.GET("/api/scans/:id/file", a.browseSnapshotFile)
	r.GET("/api/scans/:id/events", a.scanEvents)
	r.GET("/api/scans/:id/recommended-skills", a.recommendSkills)
	r.POST("/api/scans/:id/project", limitBody(smallJSONBodyBytes), a.setTaskProject)
}

// serveStatic 在存在 web/dist 构建产物时提供生产页面，页面与 API 同源；
// 产物不存在时不注册，开发模式由 Vite dev server 提供页面并代理 API。
func serveStatic(r *gin.Engine) {
	const dist = "web/dist"
	if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
		return
	}
	r.Static("/assets", filepath.Join(dist, "assets"))
	r.StaticFile("/", filepath.Join(dist, "index.html"))
	r.StaticFile("/index.html", filepath.Join(dist, "index.html"))
}

type api struct {
	svc *app.Service
	// SSE 轮询与心跳间隔，测试用短间隔；生产默认在 NewRouter 设置。
	ssePoll      time.Duration
	sseHeartbeat time.Duration
}
