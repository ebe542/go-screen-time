package main

import (
	"context"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	toastCombase = windows.NewLazySystemDLL("combase.dll")

	toastRoInitialize           = toastCombase.NewProc("RoInitialize")
	toastRoUninitialize         = toastCombase.NewProc("RoUninitialize")
	toastRoActivateInstance     = toastCombase.NewProc("RoActivateInstance")
	toastRoGetActivationFactory = toastCombase.NewProc("RoGetActivationFactory")
	toastWindowsCreateString    = toastCombase.NewProc("WindowsCreateString")
	toastWindowsDeleteString    = toastCombase.NewProc("WindowsDeleteString")

	iidToastXMLDocument = windows.GUID{
		Data1: 0xf7f3a506, Data2: 0x1e87, Data3: 0x42d6,
		Data4: [8]byte{0xbc, 0xfb, 0xb8, 0xc8, 0x09, 0xfa, 0x54, 0x94},
	}
	iidToastXMLDocumentIO = windows.GUID{
		Data1: 0x6cd0e74e, Data2: 0xee65, Data3: 0x4489,
		Data4: [8]byte{0x9e, 0xbf, 0xca, 0x43, 0xe8, 0x7b, 0xa6, 0x37},
	}
	iidToastFactory = windows.GUID{
		Data1: 0x04124b20, Data2: 0x82c6, Data3: 0x4229,
		Data4: [8]byte{0xb1, 0x09, 0xfd, 0x9e, 0xd4, 0x66, 0x2b, 0x53},
	}
	iidToastManager = windows.GUID{
		Data1: 0x50ac103f, Data2: 0xd235, Data3: 0x4598,
		Data4: [8]byte{0xbb, 0xef, 0x98, 0xfe, 0x4d, 0x1a, 0x3a, 0xd4},
	}
)

const (
	toastQueryInterface = 0
	toastRelease        = 2

	// IInspectable occupies the first six vtable slots.
	toastLoadXML                 = 6
	toastCreateNotification      = 6
	toastCreateNotifierWithAppID = 7
	toastShow                    = 6
	toastMultithreadedApartment  = 1
)

type toastWinRTObject struct {
	vtable *[8]uintptr
}

func (o *toastWinRTObject) release() {
	syscall.SyscallN(o.vtable[toastRelease], uintptr(unsafe.Pointer(o)))
}

func (o *toastWinRTObject) queryInterface(iid *windows.GUID) (*toastWinRTObject, error) {
	var result *toastWinRTObject
	hr, _, _ := syscall.SyscallN(
		o.vtable[toastQueryInterface], uintptr(unsafe.Pointer(o)),
		uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&result)),
	)
	return result, toastHRESULT("QueryInterface", hr)
}

func showNativeWarningToast(ctx context.Context, appID string, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := toastRoInitialize.Call(toastMultithreadedApartment)
	if err := toastHRESULT("RoInitialize", hr); err != nil {
		return err
	}
	defer toastRoUninitialize.Call()

	document, err := loadNativeToastXML(payload)
	if err != nil {
		return err
	}
	defer document.release()

	factory, err := nativeToastFactory("Windows.UI.Notifications.ToastNotification", &iidToastFactory)
	if err != nil {
		return err
	}
	defer factory.release()

	var notification *toastWinRTObject
	hr, _, _ = syscall.SyscallN(
		factory.vtable[toastCreateNotification], uintptr(unsafe.Pointer(factory)),
		uintptr(unsafe.Pointer(document)), uintptr(unsafe.Pointer(&notification)),
	)
	if err := toastHRESULT("CreateToastNotification", hr); err != nil {
		return err
	}
	defer notification.release()

	manager, err := nativeToastFactory("Windows.UI.Notifications.ToastNotificationManager", &iidToastManager)
	if err != nil {
		return err
	}
	defer manager.release()

	appIDString, err := newToastHString(appID)
	if err != nil {
		return err
	}
	defer toastWindowsDeleteString.Call(appIDString)

	var notifier *toastWinRTObject
	hr, _, _ = syscall.SyscallN(
		manager.vtable[toastCreateNotifierWithAppID], uintptr(unsafe.Pointer(manager)),
		appIDString, uintptr(unsafe.Pointer(&notifier)),
	)
	if err := toastHRESULT("CreateToastNotifierWithId", hr); err != nil {
		return err
	}
	defer notifier.release()

	if err := ctx.Err(); err != nil {
		return err
	}
	hr, _, _ = syscall.SyscallN(
		notifier.vtable[toastShow], uintptr(unsafe.Pointer(notifier)),
		uintptr(unsafe.Pointer(notification)),
	)
	return toastHRESULT("Show", hr)
}

func loadNativeToastXML(payload []byte) (*toastWinRTObject, error) {
	className, err := newToastHString("Windows.Data.Xml.Dom.XmlDocument")
	if err != nil {
		return nil, err
	}
	defer toastWindowsDeleteString.Call(className)

	var instance *toastWinRTObject
	hr, _, _ := toastRoActivateInstance.Call(className, uintptr(unsafe.Pointer(&instance)))
	if err := toastHRESULT("activate XmlDocument", hr); err != nil {
		return nil, err
	}
	defer instance.release()

	xmlIO, err := instance.queryInterface(&iidToastXMLDocumentIO)
	if err != nil {
		return nil, fmt.Errorf("get XML loader: %w", err)
	}
	defer xmlIO.release()

	xmlText, err := newToastHString(string(payload))
	if err != nil {
		return nil, err
	}
	defer toastWindowsDeleteString.Call(xmlText)

	hr, _, _ = syscall.SyscallN(
		xmlIO.vtable[toastLoadXML], uintptr(unsafe.Pointer(xmlIO)), xmlText,
	)
	if err := toastHRESULT("LoadXml", hr); err != nil {
		return nil, err
	}
	return instance.queryInterface(&iidToastXMLDocument)
}

func nativeToastFactory(class string, iid *windows.GUID) (*toastWinRTObject, error) {
	className, err := newToastHString(class)
	if err != nil {
		return nil, err
	}
	defer toastWindowsDeleteString.Call(className)

	var factory *toastWinRTObject
	hr, _, _ := toastRoGetActivationFactory.Call(
		className, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&factory)),
	)
	return factory, toastHRESULT("get activation factory for "+class, hr)
}

func newToastHString(value string) (uintptr, error) {
	text, err := windows.UTF16FromString(value)
	if err != nil {
		return 0, fmt.Errorf("encode toast string: %w", err)
	}
	var handle uintptr
	hr, _, _ := toastWindowsCreateString.Call(
		uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)-1), uintptr(unsafe.Pointer(&handle)),
	)
	return handle, toastHRESULT("WindowsCreateString", hr)
}

func toastHRESULT(operation string, result uintptr) error {
	code := uint32(result)
	if int32(code) < 0 {
		return fmt.Errorf("%s failed with HRESULT 0x%08X", operation, code)
	}
	return nil
}
