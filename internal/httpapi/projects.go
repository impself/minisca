package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/store"
)

// optionalRef 把请求体中的可空关联字段转成 store 参数；空串表示清空关联。
func optionalRef(s string) (*string, bool) {
	if s == "" {
		return nil, true
	}
	if !validUUID(s) {
		return nil, false
	}
	return &s, true
}

type projectBody struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func parseProjectBody(c *gin.Context) (store.ProjectInput, bool) {
	var body projectBody
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return store.ProjectInput{}, false
	}
	in := store.ProjectInput{
		Name:        strings.TrimSpace(body.Name),
		Description: strings.TrimSpace(body.Description),
	}
	if in.Name == "" || !validField(in.Name, maxProjectNameRunes) || !validField(in.Description, maxDescriptionRunes) {
		respondError(c, http.StatusBadRequest, "invalid_project", "项目名称与描述须为合法 UTF-8 文本且不超过长度限制")
		return store.ProjectInput{}, false
	}
	return in, true
}

func (a api) createProject(c *gin.Context) {
	in, ok := parseProjectBody(c)
	if !ok {
		return
	}
	p, err := a.svc.Store.CreateProject(c.Request.Context(), in)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusCreated, p)
}

func (a api) listProjects(c *gin.Context) {
	query := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(query) > 100 {
		respondError(c, http.StatusBadRequest, "invalid_query", "搜索词超过长度限制")
		return
	}
	projects, total, err := a.svc.Store.ListProjects(c.Request.Context(), 200, 0, query)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"projects": projects, "total": total})
}

func (a api) updateProject(c *gin.Context) {
	id, ok := pathUUID(c, c.Param("id"), "invalid_project_id", "项目编号须为 36 位 UUID")
	if !ok {
		return
	}
	in, ok := parseProjectBody(c)
	if !ok {
		return
	}
	if _, err := a.svc.Store.UpdateProject(c.Request.Context(), id, in); err != nil {
		if errors.Is(err, store.ErrProjectNotFound) {
			respondError(c, http.StatusNotFound, "project_not_found", "项目不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}

func (a api) deleteProject(c *gin.Context) {
	id, ok := pathUUID(c, c.Param("id"), "invalid_project_id", "项目编号须为 36 位 UUID")
	if !ok {
		return
	}
	if err := a.svc.Store.DeleteProject(c.Request.Context(), id); err != nil {
		if errors.Is(err, store.ErrProjectNotFound) {
			respondError(c, http.StatusNotFound, "project_not_found", "项目不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}

// registerProjectRoutes 注册项目路由。
func (a api) registerProjectRoutes(r gin.IRoutes) {
	r.GET("/api/projects", a.listProjects)
	r.POST("/api/projects", limitBody(smallJSONBodyBytes), a.createProject)
	r.PUT("/api/projects/:id", limitBody(smallJSONBodyBytes), a.updateProject)
	r.DELETE("/api/projects/:id", a.deleteProject)
}
