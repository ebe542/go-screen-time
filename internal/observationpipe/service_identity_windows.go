package observationpipe

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// VerifyGoScreenTimeService checks that the connected pipe belongs to the running service.
func (s *Sender) VerifyGoScreenTimeService() error {
	return verifyServiceServer(s.ServerPID, queryServiceStatus)
}

func queryServiceStatus() (uint32, bool, error) {
	return queryNamedServiceStatus("GoScreenTime")
}

func queryNamedServiceStatus(serviceName string) (pid uint32, running bool, err error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, false, fmt.Errorf("open service control manager: %w", err)
	}
	defer windows.CloseServiceHandle(manager)

	name, err := windows.UTF16PtrFromString(serviceName)
	if err != nil {
		return 0, false, err
	}
	service, err := windows.OpenService(manager, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return 0, false, fmt.Errorf("open %s service: %w", serviceName, err)
	}
	defer windows.CloseServiceHandle(service)

	var status windows.SERVICE_STATUS_PROCESS
	var needed uint32
	err = windows.QueryServiceStatusEx(service, windows.SC_STATUS_PROCESS_INFO,
		(*byte)(unsafe.Pointer(&status)), uint32(unsafe.Sizeof(status)), &needed)
	if err != nil {
		return 0, false, err
	}
	return status.ProcessId, status.CurrentState == windows.SERVICE_RUNNING, nil
}

func verifyServiceServer(
	pipeServerPID func() (uint32, error),
	serviceStatus func() (pid uint32, running bool, err error),
) error {
	pipePID, err := pipeServerPID()
	if err != nil {
		return fmt.Errorf("query named-pipe server PID: %w", err)
	}

	servicePID, running, err := serviceStatus()
	if err != nil {
		return fmt.Errorf("query Windows service status: %w", err)
	}

	if !running || servicePID == 0 || pipePID != servicePID {
		return fmt.Errorf("pipe server PID %d does not match a running service (PID %d)", pipePID, servicePID)
	}

	return nil
}
