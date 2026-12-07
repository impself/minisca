package httpapi

import (
	"encoding/json/v2"
	"log"
	"net/http"
	"strconv"
	"uuid"

	"github.com/gin-gonic/gin"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 100
)

// validUUID 只接受带连字符的 36 字符 UUID；uuid.Parse 单独使用会接受
// URN 等变体。
func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	_, err := uuid.Parse(s)
	return err == nil
}

// pageParams 解析分页参数；非法值写回 400 并返回 false。
func pageParams(c *gin.Context) (limit, offset int, ok bool) {
	limit, offset = defaultPageLimit, 0
	if s := c.Query("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxPageLimit {
			respondError(c, http.StatusBadRequest, "invalid_limit", "limit 须为 1–100 的整数")
			return 0, 0, false
		}
		limit = n
	}
	if s := c.Query("offset"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			respondError(c, http.StatusBadRequest, "invalid_offset", "offset 须为非负整数")
			return 0, 0, false
		}
		offset = n
	}
	return limit, offset, true
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

func respondError(c *gin.Context, status int, code, message string) {
	respondJSON(c, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

// respondInternal 记录错误详情并返回稳定错误；错误文本不回传客户端，
// 避免数据库错误把内部信息带给调用方。
func respondInternal(c *gin.Context, err error) {
	log.Printf("httpapi: %v", err)
	respondError(c, http.StatusInternalServerError, "internal_error", "服务内部错误")
}

// respondJSON 统一用 encoding/json/v2 序列化，与平台导出保持同一 JSON 行为，
// 不依赖 Gin 内置序列化。
func respondJSON(c *gin.Context, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		log.Printf("httpapi: 序列化响应失败: %v", err)
		c.String(http.StatusInternalServerError, "服务内部错误")
		return
	}
	c.Data(status, "application/json; charset=utf-8", data)
}
