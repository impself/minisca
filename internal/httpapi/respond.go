package httpapi

import (
	"encoding/json/v2"
	"log"
	"net/http"
	"strconv"
	"strings"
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

// pathUUID 校验一个 UUID 值；非法时按调用点指定的错误码与文案写回 400 并
// 返回 false。各入口的 invalid_scan_id / invalid_id 等码与文案有意不同，
// 由调用点保留。
func pathUUID(c *gin.Context, raw, code, message string) (string, bool) {
	if !validUUID(raw) {
		respondError(c, http.StatusBadRequest, code, message)
		return "", false
	}
	return raw, true
}

func scanIDParam(c *gin.Context) (string, bool) {
	return pathUUID(c, c.Param("id"), "invalid_scan_id", "会话编号须为 36 位 UUID")
}

func sessionIDParam(c *gin.Context) (string, bool) {
	return pathUUID(c, c.Param("id"), "invalid_session_id", "会话编号须为 36 位 UUID")
}

func skillIDParam(c *gin.Context) (string, bool) {
	return pathUUID(c, c.Param("skill_id"), "invalid_skill_id", "技能编号须为 36 位 UUID")
}

func runIDParam(c *gin.Context) (string, bool) {
	return pathUUID(c, c.Param("run_id"), "invalid_run_id", "运行编号须为 36 位 UUID")
}

// scanRunIDParams 校验会话与运行两个路径参数，二者共用调用点指定的错误码与文案。
func scanRunIDParams(c *gin.Context, code, message string) (scanID, runID string, ok bool) {
	scanID, runID = c.Param("id"), c.Param("run_id")
	if !validUUID(scanID) || !validUUID(runID) {
		respondError(c, http.StatusBadRequest, code, message)
		return "", "", false
	}
	return scanID, runID, true
}

// pageParams 解析分页参数；非法值写回 400 并返回 false。
func pageParams(c *gin.Context) (limit, offset int, ok bool) {
	return pageParamsLimit(c, defaultPageLimit, maxPageLimit, "limit 须为 1–100 的整数", false)
}

// pageParamsLimit 是 pageParams 的参数化版本：defaultLimit 为未传 limit 时的取值，
// maxLimit 为 limit 上限，limitMsg 为超限文案；trim 决定是否容忍参数两侧空白。
// findings 接口一直接受带空白的整数，且未传 limit 时取 0（store 层把 0 当作
// 返回全部，是兼容行为），这里保持原行为。
func pageParamsLimit(c *gin.Context, defaultLimit, maxLimit int, limitMsg string, trim bool) (limit, offset int, ok bool) {
	limit, offset = defaultLimit, 0
	if s := c.Query("limit"); s != "" {
		if trim {
			s = strings.TrimSpace(s)
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxLimit {
			respondError(c, http.StatusBadRequest, "invalid_limit", limitMsg)
			return 0, 0, false
		}
		limit = n
	}
	if s := c.Query("offset"); s != "" {
		if trim {
			s = strings.TrimSpace(s)
		}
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
