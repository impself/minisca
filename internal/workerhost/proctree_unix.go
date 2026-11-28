//go:build !windows

package workerhost

import (
	"errors"
	"os/exec"
	"sync"
	"syscall"
)

type processTree struct {
	pgid int
	once sync.Once
}

// prepareCommand 将任务启动的 Python 进程放入独立进程组（PGID = PID），
// 使超时或中止时可一次性向整个进程组投递 SIGKILL，回收所有派生子进程。
func prepareCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachProcessTree(cmd *exec.Cmd) (*processTree, error) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil, errors.New("python process pid unavailable")
	}
	return &processTree{pgid: cmd.Process.Pid}, nil
}

func (p *processTree) Kill() {
	if p == nil || p.pgid <= 0 {
		return
	}
	p.once.Do(func() {
		_ = syscall.Kill(-p.pgid, syscall.SIGKILL)
	})
}

func (p *processTree) Close() {}
