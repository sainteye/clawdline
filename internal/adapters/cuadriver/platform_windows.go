package cuadriver

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                   = windows.NewLazySystemDLL("user32.dll")
	getProcessWindowStation  = user32.NewProc("GetProcessWindowStation")
	getUserObjectInformation = user32.NewProc("GetUserObjectInformationW")
)

func inspectPlatform() (Status, []string) {
	if currentTarget() == "" {
		return unsupportedPlatform(), nil
	}
	var sessionID uint32
	err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sessionID)
	if err != nil || sessionID == 0 || !visibleWindowStation() {
		return desktopStatus("windows", "windows-non-interactive", false, false), nil
	}
	return desktopStatus("windows", "windows-interactive", true, true), nil
}

func visibleWindowStation() bool {
	const uoiFlags = 1
	const wsfVisible = 1
	station, _, _ := getProcessWindowStation.Call()
	if station == 0 {
		return false
	}
	var flags struct {
		Inherit  int32
		Reserved int32
		Flags    uint32
	}
	var needed uint32
	ok, _, _ := getUserObjectInformation.Call(station, uoiFlags, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags), uintptr(unsafe.Pointer(&needed)))
	return ok != 0 && flags.Flags&wsfVisible != 0
}
