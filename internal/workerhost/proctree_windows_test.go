//go:build windows

package workerhost

import (
	"os/exec"
	"syscall"
	"testing"
)

const (
	synchronizeAccess = 0x00100000
	waitTimeout       = 0x00000102
)

// processAlive 检查目标 PID 在 Windows 上是否仍在运行。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(synchronizeAccess, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	event, err := syscall.WaitForSingleObject(h, 0)
	if err != nil {
		return false
	}
	return event == waitTimeout
}

// TestWindowsJobCloseIdempotentAndFailure 验证绑定失败返回错误，且正常退出后再次 Kill 不会重用已关闭句柄。
func TestWindowsJobCloseIdempotentAndFailure(t *testing.T) {
	if _, err := attachProcessTree(&exec.Cmd{}); err == nil {
		t.Fatal("expected error when attaching without started process")
	}
	// 启动真实 Python 进程并验证 Job 句柄有效；先关闭后再次 Kill，共用单次 CloseHandle 且无竞态。
	h, err := Start(t.Context(), probeConfig(t, "bad_json"), "e", "s", "sn", "handshake", "", "", nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if h.procTree == nil || h.procTree.job == 0 {
		t.Fatal("expected active Windows Job Object handle after Start")
	}
	h.procTree.Close()
	if err := h.Kill(); err != nil {
		t.Fatalf("Kill after Close: %v", err)
	}
	<-h.Done()
	if h.procTree.job != 0 {
		t.Fatalf("expected job handle cleared after exit, got %v", h.procTree.job)
	}
}
