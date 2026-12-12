package httpapi

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/workspace"
)

var githubRepository = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}$`)

func (a api) registerGitHubRoutes(r gin.IRoutes) {
	r.POST("/api/integrations/github/reviews", githubAuthorization, limitBody(smallJSONBodyBytes), a.startGitHubReview)
	r.GET("/api/integrations/github/reviews/:id", githubAuthorization, a.githubReviewStatus)
}

func githubAuthorization(c *gin.Context) {
	secret := os.Getenv("MINISCA_GITHUB_BRIDGE_SECRET")
	if len(secret) < 32 {
		respondError(c, http.StatusServiceUnavailable, "github_not_configured", "GitHub 接入尚未配置")
		c.Abort()
		return
	}
	if subtle.ConstantTimeCompare([]byte(c.GetHeader("Authorization")), []byte("Bearer "+secret)) != 1 {
		respondError(c, http.StatusUnauthorized, "github_unauthorized", "GitHub 接入凭据无效")
		c.Abort()
		return
	}
	c.Next()
}

func githubRepoAllowed(repository, permitted string) bool {
	if !githubRepository.MatchString(repository) || strings.HasSuffix(repository, "/.") || strings.HasSuffix(repository, "/..") {
		return false
	}
	for name := range strings.SplitSeq(permitted, ",") {
		if strings.EqualFold(repository, strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

func (a api) startGitHubReview(c *gin.Context) {
	var body struct {
		Repository string `json:"repository"`
		Number     int    `json:"number"`
	}
	token := c.GetHeader("X-MiniSCA-GitHub-Token")
	if err := c.ShouldBindJSON(&body); err != nil || body.Number <= 0 || len(token) == 0 || len(token) > 1024 {
		respondError(c, http.StatusBadRequest, "invalid_github_review", "需要仓库、正数合并请求编号及 GitHub 临时凭据")
		return
	}
	if !githubRepoAllowed(body.Repository, os.Getenv("MINISCA_GITHUB_REPOSITORIES")) {
		respondError(c, http.StatusForbidden, "github_repository_forbidden", "仓库未获准接入 MiniSCA")
		return
	}
	task, err := a.svc.StartGitHubReview(c.Request.Context(), body.Repository, body.Number, token)
	switch {
	case err == nil:
		respondJSON(c, http.StatusAccepted, gin.H{"task_id": task.ID, "commit": task.GitCommit})
	case errors.Is(err, app.ErrGitHubPRSkipped):
		c.Status(http.StatusNoContent)
	case errors.Is(err, app.ErrGitHubAutoRun):
		respondError(c, http.StatusServiceUnavailable, "github_auto_review_unavailable", err.Error())
	case errors.Is(err, app.ErrGitHubRequest), errors.Is(err, workspace.ErrGitFetchFailed):
		respondError(c, http.StatusBadGateway, "github_source_unavailable", "GitHub 合并请求或对应源码无法读取")
	default:
		if !respondImportError(c, err, "源码分析范围无效", "GitHub 源码超过大小限制或路径无效") {
			respondInternal(c, err)
		}
	}
}

func (a api) githubReviewStatus(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "审查任务编号无效")
		return
	}
	status, err := a.svc.GitHubReview(c.Request.Context(), id)
	switch {
	case errors.Is(err, store.ErrTaskNotFound):
		respondError(c, http.StatusNotFound, "github_review_not_found", "找不到 GitHub 审查任务")
	case err != nil:
		respondInternal(c, err)
	default:
		respondJSON(c, http.StatusOK, status)
	}
}
