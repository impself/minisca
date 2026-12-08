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
	r.POST("/api/scans", limitBody(maxUploadBytes), a.createScan)
	r.POST("/api/scans/git", limitBody(smallJSONBodyBytes), a.createGitScan)
	r.POST("/api/scans/sample", limitBody(smallJSONBodyBytes), a.createSample)
	r.POST("/api/scans/:id/runs", limitBody(jsonBodyBytes), a.startScanRun)
	r.POST("/api/scans/:id/runs/:run_id/resume", limitBody(smallJSONBodyBytes), a.resumeScanRun)
	r.POST("/api/scans/:id/runs/:run_id/stop", limitBody(smallJSONBodyBytes), a.stopPausedRun)
	r.POST("/api/scans/:id/runs/:run_id/pause", limitBody(smallJSONBodyBytes), a.pauseRunningRun)
	r.POST("/api/scans/:id/runs/:run_id/cancel", limitBody(smallJSONBodyBytes), a.cancelRunningRun)
	r.POST("/api/scans/:id/controls", limitBody(smallJSONBodyBytes), a.controlScanFlow)
	r.GET("/api/scans", a.listScans)
	r.GET("/api/scans/:id/files", a.listSnapshotFiles)
	r.GET("/api/scans/:id/file", a.browseSnapshotFile)
	r.GET("/api/skills", a.listSkills)
	r.POST("/api/skills", limitBody(jsonBodyBytes), a.createSkill)
	r.POST("/api/skills/import", limitBody(skillImportBytes), a.importSkill)
	r.GET("/api/skills/:skill_id", a.getSkill)
	r.PUT("/api/skills/:skill_id", limitBody(jsonBodyBytes), a.updateSkill)
	r.DELETE("/api/skills/:skill_id", a.deleteSkill)
	r.GET("/api/skills/:skill_id/export.zip", a.exportSkillZip)
	r.GET("/api/skills/:skill_id/file", a.getSkillFile)
	r.PUT("/api/skills/:skill_id/file", limitBody(jsonBodyBytes), a.upsertSkillFile)
	r.DELETE("/api/skills/:skill_id/file", a.deleteSkillFile)
	r.GET("/api/tools", a.listTools)
	r.GET("/api/scans/:id", a.scanDetails)
	r.GET("/api/scans/:id/recommended-skills", a.recommendSkills)
	r.DELETE("/api/scans/:id", a.deleteScan)
	r.GET("/api/scans/:id/events", a.scanEvents)
	r.GET("/api/scans/:id/runs/:run_id/report", a.runReport)
	r.GET("/api/scans/:id/runs/:run_id/report.json", a.runDownload("json"))
	r.GET("/api/scans/:id/runs/:run_id/report.md", a.runDownload("md"))
	r.GET("/api/scans/:id/runs/:run_id/report.sarif", a.runDownload("sarif"))
	r.POST("/api/scans/:id/runs/:run_id/annotations", limitBody(smallJSONBodyBytes), a.annotateRunItem)
	r.POST("/api/scans/:id/runs/:run_id/findings/:index/skill-draft", limitBody(smallJSONBodyBytes), a.createFindingSkillDraft)
	r.GET("/api/scans/:id/runs/:run_id/evidence/:evidence_id", a.scanEvidence)
	r.GET("/api/scans/:id/runs/:run_id/work-items/:work_id", a.workItemDetails)
	r.GET("/api/scans/:id/runs/:run_id/agent-plan", a.agentPlan)
	r.POST("/api/agent/sessions", limitBody(maxAgentBodyBytes), a.createAgentSession)
	r.GET("/api/agent/sessions", a.listAgentSessions)
	r.GET("/api/agent/sessions/:id", a.agentSessionDetail)
	r.DELETE("/api/agent/sessions/:id", a.deleteAgentSession)
	r.POST("/api/agent/sessions/:id/messages", limitBody(maxAgentBodyBytes), a.sendAgentMessage)
	r.POST("/api/agent/sessions/:id/cancel", limitBody(smallJSONBodyBytes), a.cancelAgentCall)
	r.GET("/api/agent/sessions/:id/events", a.agentSessionEvents)
	r.GET("/api/projects", a.listProjects)
	r.POST("/api/projects", limitBody(smallJSONBodyBytes), a.createProject)
	r.PUT("/api/projects/:id", limitBody(smallJSONBodyBytes), a.updateProject)
	r.DELETE("/api/projects/:id", a.deleteProject)
	r.GET("/api/model-profiles", a.listModelProfiles)
	r.POST("/api/model-profiles", limitBody(smallJSONBodyBytes), a.createModelProfile)
	r.POST("/api/model-profiles/test", limitBody(smallJSONBodyBytes), a.testModelConnection)
	r.PUT("/api/model-profiles/:id", limitBody(smallJSONBodyBytes), a.updateModelProfile)
	r.POST("/api/model-profiles/:id/activate", a.activateModelProfile)
	r.DELETE("/api/model-profiles/:id", a.deleteModelProfile)
	r.POST("/api/agent/sessions/:id/project", limitBody(smallJSONBodyBytes), a.setAgentSessionProject)
	r.POST("/api/agent/sessions/:id/model", limitBody(smallJSONBodyBytes), a.setAgentSessionModel)
	r.POST("/api/scans/:id/project", limitBody(smallJSONBodyBytes), a.setTaskProject)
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
