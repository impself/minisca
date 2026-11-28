//go:build windows

package workerhost

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW   = kernel32.NewProc("CreateJobObjectW")
	procSetInfoJobObject   = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJob = kernel32.NewProc("AssignProcessToJobObject")
)

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformationData struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type processTree struct {
	job  syscall.Handle
	once sync.Once
}

func prepareCommand(_ *exec.Cmd) {}

// attachProcessTree 将 Python 主进程绑定到匿名 Win32 Job Object（开启
// KILL_ON_JOB_CLOSE），任一步失败均返回系统错误，由调用方终止已启动进程。
func attachProcessTree(cmd *exec.Cmd) (*processTree, error) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil, errors.New("python process pid unavailable")
	}
	job, _, callErr := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return nil, fmt.Errorf("create job object: %w", callErr)
	}
	jobHandle := syscall.Handle(job)
	var info jobObjectExtendedLimitInformationData
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	ok, _, callErr := procSetInfoJobObject.Call(
		job,
		jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if ok == 0 {
		_ = syscall.CloseHandle(jobHandle)
		return nil, fmt.Errorf("set job object limits: %w", callErr)
	}
	procHandle, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = syscall.CloseHandle(jobHandle)
		return nil, fmt.Errorf("open python process %d: %w", cmd.Process.Pid, err)
	}
	defer syscall.CloseHandle(procHandle)
	assigned, _, callErr := procAssignProcessToJob.Call(job, uintptr(procHandle))
	if assigned == 0 {
		_ = syscall.CloseHandle(jobHandle)
		return nil, fmt.Errorf("assign python process %d to job object: %w", cmd.Process.Pid, callErr)
	}
	return &processTree{job: jobHandle}, nil
}

// Kill 与 Close 共用一次 CloseHandle：Job 已启用 KILL_ON_JOB_CLOSE，
// 首次关闭时由内核原子终止所属全部进程并释放句柄，避免重复操作已关闭句柄。
func (p *processTree) Kill() {
	p.Close()
}

func (p *processTree) Close() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		if p.job != 0 {
			_ = syscall.CloseHandle(p.job)
			p.job = 0
		}
	})
}
