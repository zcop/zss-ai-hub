package worker

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func openLease(root, name string, exclusive bool, busy error) (io.Closer, error) {
	invalid := errors.New("cannot acquire a private Antigravity worker lock")
	dir := filepath.Join(root, "agy-workers")
	if !filepath.IsAbs(root) {
		return nil, invalid
	}
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, invalid
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return nil, invalid
	}
	path, err := windows.UTF16PtrFromString(filepath.Join(dir, name))
	if err != nil {
		return nil, invalid
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, invalid
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		windows.CloseHandle(h)
		return nil, invalid
	}
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if err = windows.LockFileEx(h, flags, 0, 1, 0, &windows.Overlapped{}); err != nil {
		windows.CloseHandle(h)
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, busy
		}
		return nil, invalid
	}
	return os.NewFile(uintptr(h), "Antigravity worker lock"), nil
}
