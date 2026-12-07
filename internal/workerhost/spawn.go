package workerhost

import (
	"os"
)

// whitelistedEnv 返回 Python 子进程允许的环境变量；Windows 运行必需
// 的系统项之外全部剔除。
func whitelistedEnv() []string {
	// PYTHONUTF8=1 强制子进程标准流使用 UTF-8：Windows 默认按系统代码页
	// 编码 stdout，协议消息里的中文会变成 GBK 字节。
	env := []string{"PYTHONUTF8=1"}
	for _, key := range []string{"PATH", "SystemRoot", "windir", "TEMP", "TMP", "APPDATA", "LOCALAPPDATA", "COMSPEC"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return env
}
