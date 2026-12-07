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
	r.POST("/api/scans", limitBody(), a.createScan)
	r.POST("/api/scans/git", limitSmallBody(), a.createGitScan)
	r.POST("/api/scans/sample", limitSmallBody(), a.createSample)
	r.POST("/api/scans/:id/runs", limitJSONBody(), a.startScanRun)
	r.POST("/api/scans/:id/runs/:run_id/resume", limitSmallBody(), a.resumeScanRun)
	r.POST("/api/scans/:id/runs/:run_id/stop", limitSmallBody(), a.stopPausedRun)
	r.POST("/api/scans/:id/runs/:run_id/pause", limitSmallBody(), a.pauseRunningRun)
	r.POST("/api/scans/:id/runs/:run_id/cancel", limitSmallBody(), a.cancelRunningRun)
	r.POST("/api/scans/:id/controls", limitSmallBody(), a.controlScanFlow)
	r.GET("/api/scans", a.listScans)
	r.GET("/api/scans/:id/files", a.listSnapshotFiles)
	r.GET("/api/scans/:id/file", a.browseSnapshotFile)
	r.GET("/api/skills", a.listSkills)
	r.POST("/api/skills", limitJSONBody(), a.createSkill)
	r.POST("/api/skills/import", limitSkillImportBody(), a.importSkill)
	r.GET("/api/skills/:skill_id", a.getSkill)
	r.PUT("/api/skills/:skill_id", limitJSONBody(), a.updateSkill)
	r.DELETE("/api/skills/:skill_id", a.deleteSkill)
	r.GET("/api/skills/:skill_id/export.zip", a.exportSkillZip)
	r.GET("/api/skills/:skill_id/file", a.getSkillFile)
	r.PUT("/api/skills/:skill_id/file", limitJSONBody(), a.upsertSkillFile)
	r.DELETE("/api/skills/:skill_id/file", a.deleteSkillFile)
	r.GET("/api/tools", a.listTools)
	r.GET("/api/scans/:id", a.scanDetails)
	r.GET("/api/scans/:id/recommended-skills", a.recommendSkills)
	r.DELETE("/api/scans/:id", a.deleteScan)
	r.GET("/api/scans/:id/events", a.scanEvents)
	r.GET("/api/scans/:id/runs/:run_id/report", a.runReport)
	r.GET("/api/scans/:id/runs/:run_id/report.json", a.runDownload("json"))
	r.GET("/api/scans/:id/runs/:run_id/report.md", a.runDownload("md"))
	r.POST("/api/scans/:id/runs/:run_id/annotations", limitSmallBody(), a.annotateRunItem)
	r.POST("/api/scans/:id/runs/:run_id/findings/:index/skill-draft", limitSmallBody(), a.createFindingSkillDraft)
	r.GET("/api/scans/:id/runs/:run_id/evidence/:evidence_id", a.scanEvidence)
	r.GET("/api/scans/:id/runs/:run_id/work-items/:work_id", a.workItemDetails)
	r.GET("/api/scans/:id/runs/:run_id/agent-plan", a.agentPlan)
	r.POST("/api/agent/sessions", limitAgentBody(), a.createAgentSession)
	r.GET("/api/agent/sessions", a.listAgentSessions)
	r.GET("/api/agent/sessions/:id", a.agentSessionDetail)
	r.DELETE("/api/agent/sessions/:id", a.deleteAgentSession)
	r.POST("/api/agent/sessions/:id/messages", limitAgentBody(), a.sendAgentMessage)
	r.POST("/api/agent/sessions/:id/cancel", limitSmallBody(), a.cancelAgentCall)
	r.GET("/api/agent/sessions/:id/events", a.agentSessionEvents)
	r.GET("/api/projects", a.listProjects)
	r.POST("/api/projects", limitSmallBody(), a.createProject)
	r.PUT("/api/projects/:id", limitSmallBody(), a.updateProject)
	r.DELETE("/api/projects/:id", a.deleteProject)
	r.GET("/api/model-profiles", a.listModelProfiles)
	r.POST("/api/model-profiles", limitSmallBody(), a.createModelProfile)
	r.POST("/api/model-profiles/test", limitSmallBody(), a.testModelConnection)
	r.PUT("/api/model-profiles/:id", limitSmallBody(), a.updateModelProfile)
	r.POST("/api/model-profiles/:id/activate", a.activateModelProfile)
	r.DELETE("/api/model-profiles/:id", a.deleteModelProfile)
	r.POST("/api/agent/sessions/:id/project", limitSmallBody(), a.setAgentSessionProject)
	r.POST("/api/agent/sessions/:id/model", limitSmallBody(), a.setAgentSessionModel)
	r.POST("/api/scans/:id/project", limitSmallBody(), a.setTaskProject)
	r.GET("/api/findings", a.listFindings)
	r.GET("/api/usage", a.usageSummary)
	r.GET("/metrics", a.scanFlowMetrics)
	serveStatic(r)
	return r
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
