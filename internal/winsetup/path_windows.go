//go:build windows

package winsetup

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32            = syscall.NewLazyDLL("advapi32.dll")
	procRegSetValueExW  = advapi32.NewProc("RegSetValueExW")
	user32              = syscall.NewLazyDLL("user32.dll")
	procSendMsgTimeoutW = user32.NewProc("SendMessageTimeoutW")
)

const (
	hwndBroadcast    = uintptr(0xffff)
	wmSettingChange  = uintptr(0x001a)
	smtoAbortIfHung  = uintptr(0x0002)
	notifyTimeoutMs  = uintptr(5000)
	envKeyAccessMask = syscall.KEY_QUERY_VALUE | syscall.KEY_SET_VALUE
)

// ApplyUserPath reads ONLY the Windows User PATH from HKCU\Environment (never
// Machine PATH), merges dirsToAdd via MergeUserPath, preserves Unicode and
// REG_EXPAND_SZ/REG_SZ value kinds, and broadcasts WM_SETTINGCHANGE when updated.
func ApplyUserPath(dirsToAdd []string) ([]string, error) {
	subkey, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return nil, fmt.Errorf("encode Environment key: %w", err)
	}
	var handle syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, subkey, 0, envKeyAccessMask, &handle); err != nil {
		return nil, fmt.Errorf("open HKCU\\Environment: %w", err)
	}
	defer syscall.RegCloseKey(handle)

	valName, err := syscall.UTF16PtrFromString("Path")
	if err != nil {
		return nil, fmt.Errorf("encode Path value name: %w", err)
	}

	existing, valType, err := queryRegString(handle, valName)
	if err != nil {
		return nil, fmt.Errorf("read User PATH: %w", err)
	}

	merged, added := MergeUserPath(existing, dirsToAdd)
	if len(added) == 0 {
		return nil, nil
	}

	// Preserve REG_EXPAND_SZ whenever already expandable or when the merged value
	// contains unexpanded %VAR% references; otherwise keep the existing string kind.
	writeType := valType
	if writeType != syscall.REG_SZ && writeType != syscall.REG_EXPAND_SZ {
		writeType = syscall.REG_EXPAND_SZ
	}
	if strings.Contains(merged, "%") {
		writeType = syscall.REG_EXPAND_SZ
	}

	if err := setRegString(handle, valName, writeType, merged); err != nil {
		return nil, fmt.Errorf("write User PATH: %w", err)
	}

	broadcastEnvChange()
	return added, nil
}

func queryRegString(handle syscall.Handle, name *uint16) (string, uint32, error) {
	var valType uint32
	var byteLen uint32
	err := syscall.RegQueryValueEx(handle, name, nil, &valType, nil, &byteLen)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return "", syscall.REG_EXPAND_SZ, nil
	}
	if err != nil {
		return "", 0, err
	}
	if byteLen == 0 {
		return "", valType, nil
	}
	buf := make([]uint16, (byteLen+1)/2)
	err = syscall.RegQueryValueEx(handle, name, nil, &valType, (*byte)(unsafe.Pointer(&buf[0])), &byteLen)
	if err != nil {
		return "", 0, err
	}
	return syscall.UTF16ToString(buf), valType, nil
}

func setRegString(handle syscall.Handle, name *uint16, valType uint32, val string) error {
	utf16Val, err := syscall.UTF16FromString(val)
	if err != nil {
		return err
	}
	byteLen := uint32(len(utf16Val) * 2)
	r1, _, _ := procRegSetValueExW.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(name)),
		0,
		uintptr(valType),
		uintptr(unsafe.Pointer(&utf16Val[0])),
		uintptr(byteLen),
	)
	if r1 != 0 {
		return syscall.Errno(r1)
	}
	return nil
}

func broadcastEnvChange() {
	envPtr, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	_, _, _ = procSendMsgTimeoutW.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(envPtr)),
		smtoAbortIfHung,
		notifyTimeoutMs,
		uintptr(unsafe.Pointer(&result)),
	)
}
