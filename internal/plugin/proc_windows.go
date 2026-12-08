//go:build windows

package plugin

import (
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	processPowerThrottling = 4
	powerThrottlingVersion = 1
	powerThrottlingEcoQoS  = 0x1
)

type processPowerThrottlingState struct {
	Version     uint32
	ControlMask uint32
	StateMask   uint32
}

var (
	modKernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procSetProcessInformation = modKernel32.NewProc("SetProcessInformation")
)

// prepareHiddenCommand suppresses console window flashing on Windows GUI apps.
func prepareHiddenCommand(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

// processTree binds a child process and all of its descendants to a Windows Job Object
// configured with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so Koma never leaves orphan
// processes or held file locks on crash, restart, or plugin uninstall.
type processTree struct {
	job  windows.Handle
	proc windows.Handle
}

func attachProcessTree(pid int) *processTree {
	if pid <= 0 {
		return nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil
	}
	access := uint32(windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE | windows.PROCESS_SET_INFORMATION)
	hProc, err := windows.OpenProcess(access, false, uint32(pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil
	}
	if err := windows.AssignProcessToJobObject(job, hProc); err != nil {
		_ = windows.CloseHandle(hProc)
		_ = windows.CloseHandle(job)
		return nil
	}
	return &processTree{job: job, proc: hProc}
}

// SetEfficiencyMode toggles Windows EcoQoS efficiency mode for a warm background host.
func (t *processTree) SetEfficiencyMode(on bool) {
	if t == nil || t.proc == 0 {
		return
	}
	st := processPowerThrottlingState{
		Version:     powerThrottlingVersion,
		ControlMask: powerThrottlingEcoQoS,
	}
	if on {
		st.StateMask = powerThrottlingEcoQoS
	}
	_, _, _ = procSetProcessInformation.Call(
		uintptr(t.proc),
		processPowerThrottling,
		uintptr(unsafe.Pointer(&st)),
		unsafe.Sizeof(st),
	)
}

// Kill terminates the entire process tree immediately and releases all handles.
func (t *processTree) Kill() {
	if t == nil {
		return
	}
	if t.job != 0 {
		_ = windows.TerminateJobObject(t.job, 1)
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
	if t.proc != 0 {
		_ = windows.CloseHandle(t.proc)
		t.proc = 0
	}
}

// Close releases OS handles without force-terminating (used after normal exit).
func (t *processTree) Close() {
	if t == nil {
		return
	}
	if t.proc != 0 {
		_ = windows.CloseHandle(t.proc)
		t.proc = 0
	}
	if t.job != 0 {
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
}
