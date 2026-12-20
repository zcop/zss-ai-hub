package desktop

import (
	"errors"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	createPicker        = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	clsidFileOpenDialog = windows.GUID{Data1: 0xdc1c5a9c, Data2: 0xe88a, Data3: 0x4dde, Data4: [8]byte{0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}}
	iidFileOpenDialog   = windows.GUID{Data1: 0xd57c7288, Data2: 0xd4ad, Data3: 0x4768, Data4: [8]byte{0xbe, 0x02, 0x9d, 0x96, 0x95, 0x32, 0xd9, 0x60}}
)

const (
	clsctxInprocServer = 1
	fosNoChangeDir     = 0x8
	fosPickFolders     = 0x20
	fosForceFileSystem = 0x40
	fosPathMustExist   = 0x800
	fosFileMustExist   = 0x1000
	fosDontAddToRecent = 0x02000000
	sigdnFileSysPath   = 0x80058000
	pickerCancelled    = 0x800704c7 // HRESULT_FROM_WIN32(ERROR_CANCELLED)
)

// Prefixes of the IFileOpenDialog and IShellItem vtables from shobjidl_core.h.
type fileOpenDialog struct {
	vt *struct {
		queryInterface, addRef, release                                        uintptr
		show, setFileTypes                                                     uintptr
		setFileTypeIndex, getFileTypeIndex, advise, unadvise                   uintptr
		setOptions, getOptions                                                 uintptr
		setDefaultFolder, setFolder, getFolder, getCurrentSelection            uintptr
		setFileName, getFileName, setTitle, setOKButtonLabel, setFileNameLabel uintptr
		getResult                                                              uintptr
	}
}

type pickerItem struct {
	vt *struct {
		queryInterface, addRef, release          uintptr
		bindToHandler, getParent, getDisplayName uintptr
	}
}

// pickImportPath returns a filesystem path only. The CLI validates and reads
// the selected login. Cancelling the dialog leaves the form untouched.
func pickImportPath(owner uintptr, folder bool) (string, error) {
	return withImportDialog(folder, func(dialog *fileOpenDialog) (string, error) {
		hr, _, _ := syscall.SyscallN(dialog.vt.show, uintptr(unsafe.Pointer(dialog)), owner)
		if uint32(hr) == pickerCancelled {
			return "", nil
		}
		if int32(hr) < 0 {
			return "", errors.New("could not show the Windows file picker")
		}
		var item *pickerItem
		hr, _, _ = syscall.SyscallN(dialog.vt.getResult, uintptr(unsafe.Pointer(dialog)), uintptr(unsafe.Pointer(&item)))
		if int32(hr) < 0 || item == nil {
			return "", errors.New("could not get the selected item")
		}
		defer syscall.SyscallN(item.vt.release, uintptr(unsafe.Pointer(item)))
		var path *uint16
		hr, _, _ = syscall.SyscallN(item.vt.getDisplayName, uintptr(unsafe.Pointer(item)), sigdnFileSysPath, uintptr(unsafe.Pointer(&path)))
		if int32(hr) < 0 || path == nil {
			return "", errors.New("choose a file or folder on the filesystem")
		}
		defer windows.CoTaskMemFree(unsafe.Pointer(path))
		return windows.UTF16PtrToString(path), nil
	})
}

func withImportDialog(folder bool, use func(*fileOpenDialog) (string, error)) (string, error) {
	// The shell dialog must be created, used and released in the same STA.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if err != nil && err != syscall.Errno(windows.S_FALSE) {
		return "", errors.New("could not initialize the Windows file picker")
	}
	defer windows.CoUninitialize()
	var dialog *fileOpenDialog
	hr, _, _ := createPicker.Call(uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidFileOpenDialog)), uintptr(unsafe.Pointer(&dialog)))
	if int32(hr) < 0 || dialog == nil {
		return "", errors.New("could not create the Windows file picker")
	}
	defer syscall.SyscallN(dialog.vt.release, uintptr(unsafe.Pointer(dialog)))
	if err := dialog.configure(folder); err != nil {
		return "", err
	}
	return use(dialog)
}

func (d *fileOpenDialog) configure(folder bool) error {
	var options uint32
	hr, _, _ := syscall.SyscallN(d.vt.getOptions, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(&options)))
	if int32(hr) < 0 {
		return errors.New("could not read Windows file picker options")
	}
	options |= fosNoChangeDir | fosForceFileSystem | fosPathMustExist | fosDontAddToRecent
	title := "Select the Codex auth.json file"
	if folder {
		options |= fosPickFolders
		title = "Select the saved profile folder"
	} else {
		options |= fosFileMustExist
		// SetFileTypes takes an array of COMDLG_FILTERSPEC pairs.
		var filter struct{ name, spec *uint16 }
		filter.name, _ = windows.UTF16PtrFromString("JSON files")
		filter.spec, _ = windows.UTF16PtrFromString("*.json")
		hr, _, _ = syscall.SyscallN(d.vt.setFileTypes, uintptr(unsafe.Pointer(d)), 1, uintptr(unsafe.Pointer(&filter)))
		if int32(hr) < 0 {
			return errors.New("could not set the JSON file filter")
		}
	}
	hr, _, _ = syscall.SyscallN(d.vt.setOptions, uintptr(unsafe.Pointer(d)), uintptr(options))
	if int32(hr) < 0 {
		return errors.New("could not configure the Windows file picker")
	}
	label, _ := windows.UTF16PtrFromString(title)
	hr, _, _ = syscall.SyscallN(d.vt.setTitle, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(label)))
	if int32(hr) < 0 {
		return errors.New("could not set the Windows file picker title")
	}
	return nil
}
