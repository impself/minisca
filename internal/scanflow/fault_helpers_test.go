package scanflow_test

import (
	"os/exec"
	"sync"
)

// killAndWaitSubprocess 返回一个幂等的强杀并回收子进程函数，供成功路径与 t.Cleanup 共用，
// 防止前置断言失败时只 Kill 未 Wait 留下孤儿/僵尸进程。
func killAndWaitSubprocess(cmd *exec.Cmd) func() error {
	var once sync.Once
	var waitErr error
	return func() error {
		once.Do(func() {
			if cmd != nil && cmd.Process != nil {
				_ = cmd.Process.Kill()
				waitErr = cmd.Wait()
			}
		})
		return waitErr
	}
}

const s12CommittedSignal = "S12_COMMITTED_BEFORE_ACK"
