package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Run the installed CLI directly. Its private console handles provider
// prompts, including device codes and pasted answers. Only JSON reaches Gio.
func signInCommand(ctx context.Context, executable string, args []string) ([]byte, error) {
	if len(args) < 2 || (args[0] != "login" && args[0] != "relogin") || (args[0] == "relogin" && len(args) < 3) {
		return nil, errors.New("invalid sign-in command")
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, errors.New("could not create sign-in session")
	}
	defer windows.CloseHandle(job)
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, errors.New("could not protect sign-in session")
	}

	cmd := exec.CommandContext(ctx, executable, append(args, "--json")...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE}
	cmd.Env = append(cmd.Environ(), "ZAI_DESKTOP_SIGNIN=1")
	var stdout, stderr output
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	control, err := cmd.StdinPipe()
	if err != nil {
		return nil, errors.New("could not create sign-in console")
	}
	cmd.Cancel = control.Close
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("could not start sign-in console")
	}
	// The CLI waits for a byte before starting any provider children. Assign
	// it to the job first, so a forced shutdown cannot strand an auth prompt.
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, process)
		windows.CloseHandle(process)
	}
	if err == nil {
		_, err = control.Write([]byte{1})
	}
	if err != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if err != nil && parent.Err() == nil {
		return nil, errors.New("could not connect to sign-in console")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if waitErr != nil || !json.Valid(stdout.data.Bytes()) {
		msg := stderr.data.String()
		if strings.Contains(msg, "profile ") && strings.Contains(msg, "already exists") {
			return nil, errProfileExists
		}
		if strings.Contains(strings.ToLower(msg), "not eligible for antigravity") {
			return nil, errAccountIneligible
		}
		return nil, errors.New("sign-in did not complete")
	}
	return stdout.data.Bytes(), nil
}
