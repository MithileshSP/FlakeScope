//go:build windows

package runner

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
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

// configureProcessTree sets a fallback kill handler; attachProcessTree upgrades
// termination to the Windows Job Object once the process handle exists.
func configureProcessTree(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return cmd.Process.Kill()
	}
}

// attachProcessTree creates a kill-on-close Job Object, assigns the started
// process to it, and replaces cmd.Cancel to terminate the whole job.
//
// Because standard os/exec does not expose CREATE_SUSPENDED, there is a small
// window between cmd.Start returning and AssignProcessToJobObject completing.
func attachProcessTree(cmd *exec.Cmd) func() {
	if cmd.Process == nil {
		return func() {}
	}

	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	createJobObject := kernel32.NewProc("CreateJobObjectW")
	setInfoJobObject := kernel32.NewProc("SetInformationJobObject")
	assignProcess := kernel32.NewProc("AssignProcessToJobObject")
	terminateJob := kernel32.NewProc("TerminateJobObject")

	job, _, _ := createJobObject.Call(0, 0)
	if job == 0 {
		return func() {}
	}

	info := jobObjectExtendedLimitInformationData{
		BasicLimitInformation: jobObjectBasicLimitInformation{
			LimitFlags: jobObjectLimitKillOnJobClose,
		},
	}
	ok, _, _ := setInfoJobObject.Call(
		job,
		uintptr(jobObjectExtendedLimitInformation),
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return func() {}
	}

	procHandle, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return func() {}
	}
	assigned, _, _ := assignProcess.Call(job, uintptr(procHandle))
	_ = syscall.CloseHandle(procHandle)
	if assigned == 0 {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return func() {}
	}

	cmd.Cancel = func() error {
		termOK, _, termErr := terminateJob.Call(job, 1)
		if termOK != 0 {
			return nil
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return termErr
	}

	return func() {
		_ = syscall.CloseHandle(syscall.Handle(job))
	}
}
