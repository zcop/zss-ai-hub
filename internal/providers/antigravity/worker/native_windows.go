package worker

import (
	"os"
	"os/exec"
	"path/filepath"

	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func prepare(cmd *exec.Cmd, home, temp string) {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = os.Getenv("WINDIR")
	}
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home,
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		"APPDATA=" + filepath.Join(home, "AppData", "Roaming"),
		"LOCALAPPDATA=" + filepath.Join(home, "AppData", "Local"),
		"PATH=" + filepath.Join(root, "System32") + ";" + root,
		"SystemRoot=" + root, "WINDIR=" + root,
		"COMSPEC=" + filepath.Join(root, "System32", "cmd.exe"),
		"PATHEXT=.COM;.EXE;.BAT;.CMD",
		"TEMP=" + temp, "TMP=" + temp, "TMPDIR=" + temp}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED, HideWindow: true}
}

// Assign the suspended worker to a kill-on-close job before it can start
// tools. Closing the relay also releases the OS handle on abnormal exit.
func (p *nativeProcess) attach() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return ErrWorkerFailed
	}
	defer func() {
		if p.job == 0 {
			windows.CloseHandle(job)
		}
	}()
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return ErrWorkerFailed
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(p.pid))
	if err != nil {
		return ErrWorkerFailed
	}
	defer windows.CloseHandle(proc)
	if windows.AssignProcessToJobObject(job, proc) != nil {
		return ErrWorkerFailed
	}
	// The primary thread is the only thread of a freshly suspended process.
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return ErrWorkerFailed
	}
	defer windows.CloseHandle(snapshot)
	var e windows.ThreadEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Thread32First(snapshot, &e); err == nil; err = windows.Thread32Next(snapshot, &e) {
		if e.OwnerProcessID != uint32(p.pid) {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, e.ThreadID)
		if err != nil {
			return ErrWorkerFailed
		}
		defer windows.CloseHandle(thread)
		if _, err = windows.ResumeThread(thread); err != nil {
			return ErrWorkerFailed
		}
		p.job = uintptr(job)
		return nil
	}
	return ErrWorkerFailed
}
func (p *nativeProcess) killGroup() {
	p.killOnce.Do(func() { windows.CloseHandle(windows.Handle(p.job)) })
}
func (p *nativeProcess) reap(cmd *exec.Cmd) {
	_ = cmd.Wait()
	p.killGroup()
	close(p.done)
}
