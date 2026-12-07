package workerhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"time"
)

// ProtocolVersion 与 Python 端 minisca_agent.PROTOCOL_VERSION 保持一致。
const (
	ProtocolVersion = "1"
	maxMessageBytes = 1 << 20
)

// Request 发送一条已授权执行请求（如 "tool.request"）并等待应答；
// payload 的键值并入消息体。
func (h *Host) Request(type_ string, payload map[string]any) (map[string]json.RawMessage, error) {
	body := map[string]any{
		"protocol_version": ProtocolVersion,
		"type":             type_,
		"request_id":       newRequestID(),
	}
	for k, v := range payload {
		body[k] = v
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	ch := h.register(body["request_id"].(string))
	if err := h.writeLine(raw); err != nil {
		h.drop(body["request_id"].(string))
		return nil, fmt.Errorf("%w: send %s: %w", ErrNotRunning, type_, err)
	}
	var timeoutCh <-chan time.Time
	if h.cfg.RequestTimeout > 0 {
		timer := time.NewTimer(h.cfg.RequestTimeout)
		defer timer.Stop()
		timeoutCh = timer.C
	}
	select {
	case reply := <-ch:
		var out map[string]json.RawMessage
		if err := json.Unmarshal(reply, &out); err != nil {
			return nil, fmt.Errorf("decode %s reply: %w", type_, err)
		}
		return out, nil
	case <-timeoutCh:
		h.drop(body["request_id"].(string))
		return nil, fmt.Errorf("%w: %s after %s", ErrTimeout, type_, h.cfg.RequestTimeout)
	case err := <-h.exited:
		return nil, fmt.Errorf("%w: python exited during %s: %v; stderr: %q",
			ErrNotRunning, type_, err, h.Stderr())
	}
}

// roundTrip 发送握手消息并等待同 request_id 的应答。
func (h *Host) roundTrip(ctx context.Context, request map[string]any, timeout time.Duration) (map[string]json.RawMessage, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	requestID := request["request_id"].(string)
	ch := h.register(requestID)
	if err := h.writeLine(raw); err != nil {
		h.drop(requestID)
		return nil, fmt.Errorf("%w: send %s: %w", ErrNotRunning, request["type"], err)
	}
	select {
	case <-ctx.Done():
		h.drop(requestID)
		return nil, ctx.Err()
	case <-h.failDone:
		return nil, h.FailErr()
	case reply := <-ch:
		var out map[string]json.RawMessage
		if err := json.Unmarshal(reply, &out); err != nil {
			return nil, fmt.Errorf("decode %s reply: %w", request["type"], err)
		}
		return out, nil
	case <-time.After(timeout):
		h.drop(requestID)
		return nil, fmt.Errorf("%w: %s after %s", ErrTimeout, request["type"], timeout)
	case err := <-h.exited:
		return nil, fmt.Errorf("%w: python exited during %s: %v; stderr: %q",
			ErrNotRunning, request["type"], err, h.Stderr())
	}
}

// dispatch 从 stdout 读 JSONL，按 request_id 交付应答；无法关联的输出
// 不伪造应答，直接丢弃（Python 协议错误由超时或退出暴露）。
func (h *Host) dispatch(stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	// 单条协议消息上限 1 MiB（UTF-8 字节）：超限触发 Scan 错误，
	// 终止分发并以错误结束本 Host。
	scanner.Buffer(make([]byte, 0, maxMessageBytes), maxMessageBytes)
	for scanner.Scan() {
		var head struct {
			ProtocolVersion string `json:"protocol_version"`
			RequestID       string `json:"request_id"`
			Type            string `json:"type"`
			RunID           string `json:"run_id"`
		}
		line := scanner.Bytes()
		if json.Unmarshal(line, &head) != nil || head.RequestID == "" {
			continue
		}
		// 应答：交付给等待方；请求：交给上行处理器独立执行后写回；
		// 事件：投递到 Events。三者按 request_id 是否处于等待表区分。
		if ch := h.drop(head.RequestID); ch != nil {
			ch <- append([]byte(nil), line...)
			continue
		}
		// 分派前核对协议版本。
		if string(head.ProtocolVersion) != ProtocolVersion {
			h.writeError(head.RequestID, "protocol_version_mismatch")
			continue
		}
		// 执行身份核对：绑定了 run_id 的会话，上行请求必须携带同一身份。
		if h.runID != "" && head.RunID != h.runID {
			h.writeError(head.RequestID, "identity_mismatch")
			continue
		}
		switch head.Type {
		case "tool.request", "model.request", "checkpoint.save", "round.report", "report.submit", "run.finish":
			if h.upHandler == nil {
				h.writeError(head.RequestID, "no_handler")
				continue
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(line, &body); err != nil {
				h.writeError(head.RequestID, "bad_request")
				continue
			}
			h.upSem <- struct{}{}
			go func(id string, msg map[string]json.RawMessage) {
				defer func() { <-h.upSem }()
				var response map[string]any
				func() {
					defer func() {
						if r := recover(); r != nil {
							log.Printf("workerhost: upHandler panic (request_id=%s): %v", id, r)
							response = map[string]any{"type": "error", "code": "handler_panic"}
						}
					}()
					response = h.upHandler(msg)
				}()
				if response == nil {
					response = map[string]any{"type": "error", "code": "handler_panic"}
				}
				response["protocol_version"] = ProtocolVersion
				response["request_id"] = id
				raw, err := json.Marshal(response)
				if err != nil {
					return
				}
				_ = h.writeLine(raw)
			}(head.RequestID, body)
		default:
			if strings.HasPrefix(head.Type, "import.") || head.Type == "run.finished" || head.Type == "check.result" || head.Type == "source_probe.result" || head.Type == "stage.result" {
				select {
				case h.Events <- body(line):
				default:
				}
				continue
			}
			// 未知消息类型：回写稳定错误，Python 端可见。
			h.writeError(head.RequestID, "unknown_type")
		}
	}
	h.recordScanError("stdout", scanner.Err())
}

func body(line []byte) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(line, &m)
	return m
}

func (h *Host) writeError(requestID, code string) {
	raw, _ := json.Marshal(map[string]any{
		"protocol_version": ProtocolVersion,
		"type":             "error",
		"request_id":       requestID,
		"code":             code,
	})
	_ = h.writeLine(raw)
}

const maxStderrLines = 1000

func (h *Host) consumeLogs(stderr io.Reader) {
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 0, 64<<10), maxMessageBytes)
	for scanner.Scan() {
		h.stderrMu.Lock()
		if len(h.stderr) >= maxStderrLines {
			copy(h.stderr, h.stderr[1:])
			h.stderr[len(h.stderr)-1] = scanner.Text()
		} else {
			h.stderr = append(h.stderr, scanner.Text())
		}
		h.stderrMu.Unlock()
	}
	h.recordScanError("stderr", scanner.Err())
}

// recordScanError 记录 Scanner 退出原因：协议违规导致的
// 分发终止同时触发进程失败结束流程——Host 标记 scannerErr，Request
// 等待路径据此立即返回错误而不是等到超时。
func (h *Host) recordScanError(where string, err error) {
	if err == nil || errors.Is(err, io.EOF) {
		return
	}
	h.stderrMu.Lock()
	h.stderr = append(h.stderr, where+" scanner error: "+err.Error())
	h.stderrMu.Unlock()
	h.fail(fmt.Errorf("%w: %s stream: %w", ErrProtocol, where, err))
}

// fail 记录首个失败原因并唤醒所有等待路径。关闭 failDone 使所有
// roundTrip 的等待方立即返回，failErr 的写与读都在 failOnce 保护内。
func (h *Host) fail(err error) {
	h.failOnce.Do(func() {
		h.failErr = err
		close(h.failDone)
	})
	// 关闭 stdin 触发 Python 退出（失败流程终止）。
	_ = h.stdin.Close()
	select {
	case h.exited <- err:
	default:
	}
}

// register 在写入请求前登记等待通道；dispatch 只交付已登记的应答，
// 因此注册必须先于写线（否则早到的应答会被当无法关联而丢弃）。
func (h *Host) register(requestID string) chan json.RawMessage {
	ch := make(chan json.RawMessage, 1)
	h.pendMu.Lock()
	h.pending[requestID] = ch
	h.pendMu.Unlock()
	return ch
}

// drop 移除尚未应答的登记，返回通道供清理使用。
func (h *Host) drop(requestID string) chan json.RawMessage {
	h.pendMu.Lock()
	defer h.pendMu.Unlock()
	ch := h.pending[requestID]
	delete(h.pending, requestID)
	return ch
}

func (h *Host) writeLine(raw []byte) error {
	h.stdinMu.Lock()
	defer h.stdinMu.Unlock()
	_, err := h.stdin.Write(append(raw, '\n'))
	return err
}
