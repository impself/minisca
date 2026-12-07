package workerhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// errorsIsAny 判断 err 是否属于任一目标错误类型。
func errorsIsAny(err error, targets ...error) bool {
	for _, target := range targets {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// protocolProbe 是真实 Python 进程的协议探针脚本：按 stdin 指令回放
// 各类协议违规（无效 JSON、未知类型、超限行）。测的是协议处理路径，
// 不是审查效果。
const protocolProbeScript = `
import json, sys
mode = sys.argv[1]
w = sys.stdout.write
def send(obj):
    w(json.dumps(obj) + chr(10)); sys.stdout.flush()
while True:
    line = sys.stdin.readline()
    if not line:
        break
    try:
        m = json.loads(line)
    except Exception:
        send({"protocol_version": "1", "type": "error", "request_id": "x"})
        continue
    rid = m.get("request_id")
    t = m.get("type")
    if t == "hello":
        send({"protocol_version": "1", "type": "hello.ack", "request_id": rid, "agent_version": "probe"})
    elif t == "start":
        send({"protocol_version": "1", "type": "start.accepted", "request_id": rid})
    elif mode == "unknown_type":
        # 发一条未知类型（新编号，不属于任何等待中的应答），Go 应回
        # 稳定错误编号；把读到的编号作为 tool.result 转交给测试断言。
        send({"protocol_version": "1", "type": "bogus.type", "request_id": "new-rid-123"})
        import os as _os
        _raw = _os.read(0, 4096).decode("utf-8", "replace")
        import sys as _sys
        _sys.stderr.write("PROBE raw: " + _raw.strip()[:150] + chr(10))
        _sys.stderr.flush()
        line2 = _raw
        import sys as _sys
        _sys.stderr.write("PROBE got line: " + line2.strip()[:120] + chr(10))
        _sys.stderr.flush()
        resp = json.loads(line2)
        send({"protocol_version": "1", "type": "tool.result", "request_id": rid,
              "got_code": resp.get("code"), "ok": True})
    elif mode == "bad_json":
        sys.stdout.write("this is not json" + chr(10)); sys.stdout.flush()
    elif mode == "huge_line":
        sys.stdout.write("x" * (5 << 20) + chr(10)); sys.stdout.flush()
    elif mode == "spawn_and_hang":
        import os as _os, subprocess as _sp, time as _time
        child = _sp.Popen([sys.executable, "-c", "import time; time.sleep(300)"])
        send({"protocol_version": "1", "type": "tool.result", "request_id": rid,
              "parent_pid": _os.getpid(), "child_pid": child.pid, "ok": True})
        _time.sleep(300)
`

func probeConfig(t *testing.T, mode string) Config {
	t.Helper()
	pythonPath := os.Getenv("MINISCA_TEST_PYTHON")
	workDir := os.Getenv("MINISCA_TEST_WORKDIR")
	if pythonPath == "" || workDir == "" {
		root, err := filepath.Abs("../..")
		if err != nil {
			t.Fatal(err)
		}
		if pythonPath == "" {
			if runtime.GOOS == "windows" {
				pythonPath = filepath.Join(root, "agent", ".venv", "Scripts", "python.exe")
			} else {
				pythonPath = filepath.Join(root, "agent", ".venv", "bin", "python")
			}
		}
		if workDir == "" {
			workDir = filepath.Join(root, "data", "agent-work")
		}
	}
	return Config{
		PythonPath:     pythonPath,
		WorkDir:        workDir,
		StartTimeout:   10 * time.Second,
		RequestTimeout: 10 * time.Second,
		Args:           []string{"-c", protocolProbeScript, mode},
	}
}

// TestWriteErrorFormat 用真实管道调用 writeError，断言实际输出结构。
func TestWriteErrorFormat(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	h := &Host{stdin: writer}
	h.writeError("rid-1", "unknown_type")
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.NewDecoder(reader).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out["code"] != "unknown_type" || out["type"] != "error" || out["request_id"] != "rid-1" {
		t.Fatalf("错误输出不符：%v", out)
	}
	if out["protocol_version"] != protocolVersion {
		t.Fatalf("协议版本缺失：%v", out["protocol_version"])
	}
}

func TestBadJSONEndsStream(t *testing.T) {
	h, err := Start(t.Context(), probeConfig(t, "bad_json"), "e", "s", "sn", "handshake", "", "", nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = h.Kill() })
	_, err = h.roundTrip(t.Context(), map[string]any{
		"protocol_version": protocolVersion, "type": "tool.request", "request_id": newRequestID(), "tool": "tree",
	}, 10*time.Second)
	// 无效 JSON 无法关联应答：协议违规、请求超时或进程退出，都是明确失败。
	if err == nil {
		t.Fatal("无效 JSON 应导致明确失败")
	}
	if !errorsIsAny(err, errProtocol, errTimeout, errNotRunning) {
		t.Fatalf("失败类型不符: %v", err)
	}
}

func TestOversizeLineEndsStream(t *testing.T) {
	h, err := Start(t.Context(), probeConfig(t, "huge_line"), "e", "s", "sn", "handshake", "", "", nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = h.Kill() })
	_, err = h.roundTrip(t.Context(), map[string]any{
		"protocol_version": protocolVersion, "type": "tool.request", "request_id": newRequestID(), "tool": "tree",
	}, 10*time.Second)
	if err == nil {
		t.Fatal("超限行应导致明确失败")
	}
	if !errorsIsAny(err, errProtocol, errTimeout, errNotRunning) {
		t.Fatalf("失败类型不符: %v", err)
	}
}

func TestTimeoutReapsProcessTree(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	h, err := Start(ctx, probeConfig(t, "spawn_and_hang"), "e", "s", "sn", "handshake", "", "", nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = h.Kill() })

	reply, err := h.roundTrip(t.Context(), map[string]any{
		"protocol_version": protocolVersion, "type": "tool.request", "request_id": newRequestID(), "tool": "spawn",
	}, 10*time.Second)
	if err != nil {
		t.Fatalf("spawn request: %v", err)
	}
	var parentPID, childPID int
	if err := json.Unmarshal(reply["parent_pid"], &parentPID); err != nil || parentPID <= 0 {
		t.Fatalf("invalid parent_pid: %s (%v)", reply["parent_pid"], err)
	}
	if err := json.Unmarshal(reply["child_pid"], &childPID); err != nil || childPID <= 0 {
		t.Fatalf("invalid child_pid: %s (%v)", reply["child_pid"], err)
	}
	if !processAlive(parentPID) || !processAlive(childPID) {
		t.Fatalf("expected parent(%d) and child(%d) alive before timeout", parentPID, childPID)
	}

	// 等待任务上下文自然超时（context.DeadlineExceeded），触发 WorkerHost 自动回收整个进程树。
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", ctx.Err())
	}

	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout waiting for python main process %d exit", parentPID)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(parentPID) && !processAlive(childPID) {
			t.Logf("reaped process tree: parent=%d child=%d", parentPID, childPID)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("process leak after timeout: parent(%d) alive=%v, child(%d) alive=%v",
		parentPID, processAlive(parentPID), childPID, processAlive(childPID))
}
