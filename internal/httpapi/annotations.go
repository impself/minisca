package httpapi

import (
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5"
)

// annotateRunItem 处理 POST /api/scans/:id/runs/:run_id/annotations：保存
// 用户对候选（确认／误报）或排除项（排除正确／有误）的人工判定。标注是
// 人工记录，不进入 Agent 的调查上下文。
func (a api) annotateRunItem(c *gin.Context) {
	scanID := c.Param("id")
	runID := c.Param("run_id")
	if !validUUID(scanID) || !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_id", "会话或运行编号须为 36 位 UUID")
		return
	}
	var body struct {
		Kind    string `json:"kind"`
		Index   int    `json:"item_index"`
		Verdict string `json:"verdict"`
		Note    string `json:"note"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || !store.ValidAnnotation(body.Kind, body.Verdict) {
		respondError(c, http.StatusBadRequest, "invalid_annotation", "标注须为合法的 kind 与 verdict 组合")
		return
	}
	if !utf8.ValidString(body.Note) || utf8.RuneCountInString(body.Note) > 500 {
		respondError(c, http.StatusBadRequest, "invalid_note", "标注理由必须是 UTF-8 文本且不超过 500 字")
		return
	}
	// 条目下标在报告条数范围内校验（报告不可变，下标稳定）。
	var count int
	err := a.svc.Store.Pool().QueryRow(c.Request.Context(),
		`SELECT jsonb_array_length(coalesce(report->CASE $2 WHEN 'candidate' THEN 'candidates' ELSE 'excluded' END, '[]'::jsonb))
		 FROM review_runs WHERE id=$1::uuid AND task_id=$3::uuid`, runID, body.Kind, scanID).Scan(&count)
	if errors.Is(err, pgx.ErrNoRows) {
		respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
		return
	}
	if err != nil {
		respondInternal(c, err)
		return
	}
	if body.Index < 0 || body.Index >= count {
		respondError(c, http.StatusBadRequest, "invalid_index", "条目下标超出报告范围")
		return
	}
	if err := a.svc.Store.UpsertAnnotation(c.Request.Context(), scanID, runID, store.Annotation{
		Kind: body.Kind, Index: body.Index, Verdict: body.Verdict, Note: body.Note,
	}); err != nil {
		if errors.Is(err, store.ErrEvidenceNotFound) {
			respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}
