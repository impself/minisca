package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/store"
)

// listFindings 实现 GET /api/findings：跨审查会话聚合漏洞候选、复核状态与人工判定。
func (a api) listFindings(c *gin.Context) {
	scope := strings.TrimSpace(c.Query("scope"))
	switch scope {
	case "", "latest", "all":
		if scope == "" {
			scope = "latest"
		}
	default:
		respondError(c, http.StatusBadRequest, "invalid_scope", "scope 须为 latest 或 all")
		return
	}

	projectID := strings.TrimSpace(c.Query("project_id"))
	if projectID != "" && projectID != "__personal" && !validUUID(projectID) {
		respondError(c, http.StatusBadRequest, "invalid_project_id", "project_id 须为空、__personal 或 36 位 UUID")
		return
	}

	verdict := strings.TrimSpace(c.Query("verdict"))
	switch verdict {
	case "", "pending", "confirmed", "false_positive":
	default:
		respondError(c, http.StatusBadRequest, "invalid_verdict", "verdict 须为 pending、confirmed 或 false_positive")
		return
	}

	reviewStatus := strings.TrimSpace(c.Query("review_status"))
	switch reviewStatus {
	case "", "confirmed_both", "disputed", "unverified":
	default:
		respondError(c, http.StatusBadRequest, "invalid_review_status", "review_status 须为 confirmed_both、disputed 或 unverified")
		return
	}

	query := strings.TrimSpace(c.Query("q"))
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) > 100 {
		respondError(c, http.StatusBadRequest, "invalid_query", "搜索词超过长度限制")
		return
	}

	var limit, offset int
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			respondError(c, http.StatusBadRequest, "invalid_limit", "limit 须为 1–500 之间的整数")
			return
		}
		limit = n
	}
	if raw := strings.TrimSpace(c.Query("offset")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			respondError(c, http.StatusBadRequest, "invalid_offset", "offset 须为非负整数")
			return
		}
		offset = n
	}

	result, err := a.svc.Store.ListFindings(c.Request.Context(), store.FindingsFilter{
		Scope:        scope,
		ProjectID:    projectID,
		Verdict:      verdict,
		ReviewStatus: reviewStatus,
		Query:        query,
		Limit:        limit,
		Offset:       offset,
	})
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, result)
}

// usageSummary 实现 GET /api/usage：集中返回模型调用次数、Token 与异常分布。
func (a api) usageSummary(c *gin.Context) {
	overview, err := a.svc.Store.UsageOverviewStats(c.Request.Context())
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, overview)
}
