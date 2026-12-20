package history

import (
	"encoding/binary"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func openPoint(path string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(p, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

// Build a mount-point REPARSE_DATA_BUFFER directly. No shell parsing,
// symlink privilege or Developer Mode is needed for a local NTFS junction.
func attach(m Mapping) error {
	if len(filepath.VolumeName(m.Source)) != 2 || len(filepath.VolumeName(m.Target)) != 2 {
		return ErrMapping
	}
	sub, err := windows.UTF16FromString(`\??\` + m.Source)
	if err != nil {
		return err
	}
	printName, err := windows.UTF16FromString(m.Source)
	if err != nil {
		return err
	}
	size := 16 + 2*(len(sub)+len(printName))
	if size > 16<<10 {
		return ErrMapping
	}
	data := make([]byte, size)
	le := binary.LittleEndian
	le.PutUint32(data, windows.IO_REPARSE_TAG_MOUNT_POINT)
	le.PutUint16(data[4:], uint16(size-8))
	le.PutUint16(data[10:], uint16(2*(len(sub)-1)))
	le.PutUint16(data[12:], uint16(2*len(sub)))
	le.PutUint16(data[14:], uint16(2*(len(printName)-1)))
	for i, v := range append(sub, printName...) {
		le.PutUint16(data[16+i*2:], v)
	}
	if err = os.Mkdir(m.Target, 0700); err != nil {
		return err
	}
	h, err := openPoint(m.Target, windows.GENERIC_WRITE)
	if err == nil {
		var n uint32
		err = windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &n, nil)
		windows.CloseHandle(h)
	}
	if err != nil {
		os.Remove(m.Target)
	}
	return err
}

func verify(m Mapping) bool {
	h, err := openPoint(m.Target, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var data [16 << 10]byte
	var n uint32
	if windows.DeviceIoControl(h, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &data[0], uint32(len(data)), &n, nil) != nil || n < 16 || binary.LittleEndian.Uint32(data[:]) != windows.IO_REPARSE_TAG_MOUNT_POINT {
		return false
	}
	target, err := os.Readlink(m.Target)
	return err == nil && same(target, m.Source)
}
