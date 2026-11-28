//go:build !windows

package workerhost

import (
	"fmt"
	"os"
	"strings"
)

// processAlive 检查目标 PID 在 Linux 上是否仍存在（包括未回收的僵尸进程）。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	// 只要 /proc/<pid>/stat 仍在（哪怕处于 Z 僵尸态），均视为尚未完成回收。
	return strings.TrimSpace(string(data)) != ""
}
