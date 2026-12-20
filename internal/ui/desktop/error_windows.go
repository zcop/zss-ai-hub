//go:build windows

package desktop

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func ReportError(err error) {
	text, textErr := windows.UTF16PtrFromString(fmt.Sprintf("Z AI Hub desktop could not start.\n\n%s", err))
	caption, captionErr := windows.UTF16PtrFromString("Z AI Hub")
	if textErr == nil && captionErr == nil {
		_, _ = windows.MessageBox(0, text, caption, windows.MB_OK|windows.MB_ICONERROR)
		return
	}
	// This fallback is useful when the Windows API is unavailable during an
	// early process failure, such as a damaged system DLL.
	fmt.Println("zai-desktop:", err)
}
