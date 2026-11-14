package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"regexp"

	"github.com/impself/dropnote/access"
	"github.com/impself/dropnote/store"
)

// shareIDPattern 限制分享 ID 形态，生成端与路由共用同一规则。
var shareIDPattern = regexp.MustCompile(`^[a-z0-9]{8}$`)

// Server 组装路由。生产部署应放在反向代理之后。
type Server struct {
	store  *store.Store
	tokens *access.TokenService
	mux    *http.ServeMux
}

func NewServer(dataDir string) *Server {
	s := &Server{
		store:  store.New(dataDir),
		tokens: access.NewTokenService(),
		mux:    http.NewServeMux(),
	}
	s.mux.HandleFunc("POST /notes", s.createShare)
	s.mux.HandleFunc("GET /notes/{id}", s.readShare)
	s.mux.HandleFunc("POST /notes/{id}", s.updateShare)
	s.mux.HandleFunc("DELETE /notes/{id}", s.deleteShare)
	s.mux.HandleFunc("GET /admin/notes", s.listShares)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	log.Printf("%s %s %s", r.Method, r.URL.Path, r.URL.RawQuery)
	s.mux.ServeHTTP(w, r)
}

// createShare 保存正文并返回分享 ID 与编辑令牌。
func (s *Server) createShare(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "读取请求失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	note, err := s.store.Create(string(body))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":    note.ID,
		"url":   "/notes/" + note.ID,
		"token": s.tokens.Issue(note.ID),
	})
}

// readShare 返回未过期的分享内容。
func (s *Server) readShare(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !shareIDPattern.MatchString(id) {
		http.Error(w, "分享编号无效", http.StatusBadRequest)
		return
	}
	note, err := s.store.Load(id)
	if err != nil {
		http.Error(w, "加载分享失败: "+err.Error(), http.StatusNotFound)
		return
	}
	if note.Expired() {
		http.Error(w, "分享已过期", http.StatusGone)
		return
	}
	writeJSON(w, http.StatusOK, note)
}

// updateShare 携带编辑令牌更新正文。
func (s *Server) updateShare(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "读取请求失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	token := r.Header.Get("X-Edit-Token")
	if !s.tokens.Valid(id, token) {
		http.Error(w, "编辑令牌无效", http.StatusForbidden)
		return
	}
	if err := s.store.Update(id, string(body)); err != nil {
		http.Error(w, "更新失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteShare 携带编辑令牌删除分享。令牌也允许放在查询串里，方便 curl 调用。
func (s *Server) deleteShare(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	token := r.URL.Query().Get("token")
	if !s.tokens.Valid(id, token) {
		http.Error(w, "编辑令牌无效", http.StatusForbidden)
		return
	}
	if err := s.store.Delete(id); err != nil {
		http.Error(w, "删除失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listShares 供运维查看当前分享概况，不含正文。
func (s *Server) listShares(w http.ResponseWriter, r *http.Request) {
	notes, err := s.store.List()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, notes)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("encode response: %v", err)
	}
}
