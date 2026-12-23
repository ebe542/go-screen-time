package main

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	shortcutOLE32            = windows.NewLazySystemDLL("ole32.dll")
	shortcutCoInitializeEx   = shortcutOLE32.NewProc("CoInitializeEx")
	shortcutCoUninitialize   = shortcutOLE32.NewProc("CoUninitialize")
	shortcutCoCreateInstance = shortcutOLE32.NewProc("CoCreateInstance")
	shortcutPropVariantClear = shortcutOLE32.NewProc("PropVariantClear")
	shortcutCLSID            = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	shortcutShellLinkIID     = windows.GUID{Data1: 0x000214f9, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	shortcutPersistFileIID   = windows.GUID{Data1: 0x0000010b, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	shortcutPropertyStoreIID = windows.GUID{Data1: 0x886d8eeb, Data2: 0x8cf2, Data3: 0x4446, Data4: [8]byte{0x8d, 0x02, 0xcd, 0xba, 0x1d, 0xbd, 0xcf, 0x99}}
)

const (
	shortcutInProcessServer   = 1
	shortcutApartmentThreaded = 2
	shortcutRawPath           = 4
	shortcutVTEmpty           = 0
	shortcutVTLPWSTR          = 31

	shellLinkGetPath      = 3
	shellLinkGetArguments = 10
	shellLinkSetArguments = 11
	shellLinkSetPath      = 20
	persistFileLoad       = 5
	persistFileSave       = 6
	propertyStoreGetValue = 5
	propertyStoreSetValue = 6
	propertyStoreCommit   = 7
)

type shortcutPropertyKey struct {
	format windows.GUID
	id     uint32
}

var shortcutAppIDKey = shortcutPropertyKey{
	format: windows.GUID{
		Data1: 0x9f4c2855, Data2: 0x9f79, Data3: 0x4b39,
		Data4: [8]byte{0xa8, 0xd0, 0xe1, 0xd4, 0x2d, 0xe1, 0xd5, 0xf3},
	},
	id: 5,
}

// The PROPVARIANT union occupies two pointer-sized words and starts at offset 8.
type shortcutPropVariant struct {
	kind uint16
	_    [3]uint16
	text *uint16
	_    uintptr
}

type shortcutCOMObject struct {
	vtable *[21]uintptr
}

func (o *shortcutCOMObject) release() {
	syscall.SyscallN(o.vtable[toastRelease], uintptr(unsafe.Pointer(o)))
}

func (o *shortcutCOMObject) queryInterface(iid *windows.GUID) (*shortcutCOMObject, error) {
	var result *shortcutCOMObject
	hr, _, _ := syscall.SyscallN(o.vtable[toastQueryInterface], uintptr(unsafe.Pointer(o)),
		uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&result)))
	return result, toastHRESULT("query Shell Link interface", hr)
}

func withNativeShellLink(use func(*shortcutCOMObject) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := shortcutCoInitializeEx.Call(0, shortcutApartmentThreaded)
	if err := toastHRESULT("CoInitializeEx for toast shortcut", hr); err != nil {
		return err
	}
	defer shortcutCoUninitialize.Call()

	var link *shortcutCOMObject
	hr, _, _ = shortcutCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&shortcutCLSID)), 0, shortcutInProcessServer,
		uintptr(unsafe.Pointer(&shortcutShellLinkIID)), uintptr(unsafe.Pointer(&link)),
	)
	if err := toastHRESULT("create Shell Link", hr); err != nil {
		return err
	}
	defer link.release()
	return use(link)
}

func readNativeToastShortcut(path string) (toastShortcut, error) {
	if _, err := os.Stat(path); err != nil {
		return toastShortcut{}, err
	}
	filename, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return toastShortcut{}, err
	}

	var result toastShortcut
	err = withNativeShellLink(func(link *shortcutCOMObject) error {
		file, err := link.queryInterface(&shortcutPersistFileIID)
		if err != nil {
			return err
		}
		defer file.release()
		hr, _, _ := syscall.SyscallN(file.vtable[persistFileLoad], uintptr(unsafe.Pointer(file)),
			uintptr(unsafe.Pointer(filename)), 0)
		if err := toastHRESULT("load toast shortcut", hr); err != nil {
			return err
		}

		var buffer [32768]uint16
		hr, _, _ = syscall.SyscallN(link.vtable[shellLinkGetPath], uintptr(unsafe.Pointer(link)),
			uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), 0, shortcutRawPath)
		if err := toastHRESULT("read toast shortcut target", hr); err != nil {
			return err
		}
		result.Target = windows.UTF16ToString(buffer[:])

		clear(buffer[:])
		hr, _, _ = syscall.SyscallN(link.vtable[shellLinkGetArguments], uintptr(unsafe.Pointer(link)),
			uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
		if err := toastHRESULT("read toast shortcut arguments", hr); err != nil {
			return err
		}
		result.Arguments = windows.UTF16ToString(buffer[:])

		properties, err := link.queryInterface(&shortcutPropertyStoreIID)
		if err != nil {
			return err
		}
		defer properties.release()
		var value shortcutPropVariant
		hr, _, _ = syscall.SyscallN(properties.vtable[propertyStoreGetValue], uintptr(unsafe.Pointer(properties)),
			uintptr(unsafe.Pointer(&shortcutAppIDKey)), uintptr(unsafe.Pointer(&value)))
		if err := toastHRESULT("read toast shortcut app ID", hr); err != nil {
			return err
		}
		defer func() {
			shortcutPropVariantClear.Call(uintptr(unsafe.Pointer(&value)))
		}()
		switch value.kind {
		case shortcutVTEmpty:
		case shortcutVTLPWSTR:
			result.AppID = windows.UTF16PtrToString(value.text)
		default:
			return fmt.Errorf("unexpected toast shortcut app ID type %d", value.kind)
		}
		return nil
	})
	if err != nil {
		return toastShortcut{}, err
	}
	return result, nil
}

func writeNativeToastShortcut(path string, shortcut toastShortcut) error {
	filename, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(shortcut.Target)
	if err != nil {
		return err
	}
	arguments, err := windows.UTF16PtrFromString(shortcut.Arguments)
	if err != nil {
		return err
	}
	appID, err := windows.UTF16PtrFromString(shortcut.AppID)
	if err != nil {
		return err
	}

	return withNativeShellLink(func(link *shortcutCOMObject) error {
		hr, _, _ := syscall.SyscallN(link.vtable[shellLinkSetPath], uintptr(unsafe.Pointer(link)),
			uintptr(unsafe.Pointer(target)))
		if err := toastHRESULT("set toast shortcut target", hr); err != nil {
			return err
		}
		hr, _, _ = syscall.SyscallN(link.vtable[shellLinkSetArguments], uintptr(unsafe.Pointer(link)),
			uintptr(unsafe.Pointer(arguments)))
		if err := toastHRESULT("set toast shortcut arguments", hr); err != nil {
			return err
		}

		properties, err := link.queryInterface(&shortcutPropertyStoreIID)
		if err != nil {
			return err
		}
		defer properties.release()
		value := shortcutPropVariant{kind: shortcutVTLPWSTR, text: appID}
		hr, _, _ = syscall.SyscallN(properties.vtable[propertyStoreSetValue], uintptr(unsafe.Pointer(properties)),
			uintptr(unsafe.Pointer(&shortcutAppIDKey)), uintptr(unsafe.Pointer(&value)))
		runtime.KeepAlive(appID)
		if err := toastHRESULT("set toast shortcut app ID", hr); err != nil {
			return err
		}
		hr, _, _ = syscall.SyscallN(properties.vtable[propertyStoreCommit], uintptr(unsafe.Pointer(properties)))
		if err := toastHRESULT("commit toast shortcut properties", hr); err != nil {
			return err
		}

		file, err := link.queryInterface(&shortcutPersistFileIID)
		if err != nil {
			return err
		}
		defer file.release()
		hr, _, _ = syscall.SyscallN(file.vtable[persistFileSave], uintptr(unsafe.Pointer(file)),
			uintptr(unsafe.Pointer(filename)), 1)
		return toastHRESULT("save toast shortcut", hr)
	})
}
