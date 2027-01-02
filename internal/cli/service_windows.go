// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/bbotella/NemoTerminal/internal/wintrust"
	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"
	"golang.org/x/term"
)

const serviceSwitch = "--windows-service"

type serviceAccount struct {
	name, account string
	sid           *windows.SID
}

func ownService() (serviceAccount, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return serviceAccount{}, err
	}
	sid := u.User.Sid
	if sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinLocalServiceSid) || sid.IsWellKnown(windows.WinNetworkServiceSid) {
		return serviceAccount{}, errors.New("a personal Windows account is required")
	}
	user, domain, kind, err := sid.LookupAccount("")
	if err != nil {
		return serviceAccount{}, err
	}
	if kind != windows.SidTypeUser || user == "" || domain == "" {
		return serviceAccount{}, errors.New("cannot determine a personal Windows account")
	}
	return serviceAccount{"NemoServer-" + sid.String(), domain + `\` + user, sid}, nil
}

// Check existence with connect and query permissions only. A non-admin
// must be able to install the sign-in entry when no boot service exists.
func (a serviceAccount) exists() (bool, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false, err
	}
	defer windows.CloseServiceHandle(scm)
	name, err := windows.UTF16PtrFromString(a.name)
	if err != nil {
		return false, err
	}
	service, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return false, nil
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	windows.CloseServiceHandle(service)
	return true, nil
}

func (a serviceAccount) inspect(service *mgr.Service) (mgr.Config, []string, error) {
	cfg, err := service.Config()
	if err != nil {
		return cfg, nil, err
	}
	sid, _, _, err := windows.LookupSID("", cfg.ServiceStartName)
	if err != nil || !a.sid.Equals(sid) {
		return cfg, nil, errors.New("refusing to change a service for another account")
	}
	flags, err := startupFlags(cfg.BinaryPathName, "run")
	if err != nil || len(flags) == 0 || flags[0] != serviceSwitch {
		return cfg, nil, errors.New("unrecognized Windows service, leaving it untouched")
	}
	return cfg, flags[1:], nil
}

// The right belongs to the account, not to an individual service. It is
// granted only on explicit boot installation and never removed on uninstall.
func grantServiceLogon(sid *windows.SID) error {
	lib := windows.NewLazySystemDLL("advapi32.dll")
	var handle windows.Handle
	var obj windows.OBJECT_ATTRIBUTES
	obj.Length = uint32(unsafe.Sizeof(obj))
	const policyCreateAccount = 0x10
	const policyLookupNames = 0x800
	status, _, _ := lib.NewProc("LsaOpenPolicy").Call(0, uintptr(unsafe.Pointer(&obj)), policyCreateAccount|policyLookupNames, uintptr(unsafe.Pointer(&handle)))
	if status != 0 {
		return windows.NTStatus(status)
	}
	defer lib.NewProc("LsaClose").Call(uintptr(handle))
	right, err := windows.NewNTUnicodeString("SeServiceLogonRight")
	if err != nil {
		return err
	}
	status, _, _ = lib.NewProc("LsaAddAccountRights").Call(uintptr(handle), uintptr(unsafe.Pointer(sid)), uintptr(unsafe.Pointer(right)), 1)
	if status != 0 {
		return windows.NTStatus(status)
	}
	return nil
}

func (a serviceAccount) install(g *globals, ctx context.Context, k registry.Key, exe string, flags []string, keep, exists bool) (*localInstall, error) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return nil, errors.New("boot installation needs an administrator console, or use --user at sign-in")
	}
	for _, p := range []string{exe, filepath.Dir(exe)} {
		sd, e := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if e != nil || wintrust.Check(sd, windows.SE_FILE_OBJECT, a.sid) != nil {
			return nil, errors.New("install nemo.exe in a directory writable only by your account and administrators")
		}
	}
	scm, err := mgr.Connect()
	if err != nil {
		return nil, err
	}
	defer scm.Disconnect()
	_, saved, err := signInEntry(k)
	if err != nil {
		return nil, err
	}
	var service *mgr.Service
	var config mgr.Config
	if exists {
		service, err = scm.OpenService(a.name)
		if err != nil {
			return nil, err
		}
		defer service.Close()
		config, saved, err = a.inspect(service)
		if err != nil {
			return nil, err
		}
	}
	if keep {
		flags = saved
	}
	if err = validateWindowsFlags(flags, false); err != nil {
		return nil, err
	}
	r := &localInstall{Unit: a.name, Status: "current", AtBoot: true, Flags: flags, Linger: "skipped"}
	args := append([]string{"server", "run", serviceSwitch}, flags...)
	line := windows.ComposeCommandLine(append([]string{exe}, args...))
	if !exists {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return nil, errors.New("service installation requires an interactive password prompt")
		}
		fmt.Fprintf(g.stderr, "Install %s at boot for %s and grant log on as a service. Windows password: ", a.name, a.account)
		password, e := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(g.stderr)
		defer clear(password)
		if e != nil || len(password) == 0 {
			return nil, errors.New("a nonempty account password is required")
		}
		config = mgr.Config{ServiceStartName: a.account, Password: string(password), DisplayName: "Nemo Terminal (" + a.account + ")", StartType: mgr.StartAutomatic, DelayedAutoStart: true, ErrorControl: mgr.ErrorNormal}
		service, err = scm.CreateService(a.name, exe, config, args...)
		config.Password = ""
		clear(password)
		if err != nil {
			return nil, err
		}
		defer service.Close()
		if err = grantServiceLogon(a.sid); err != nil {
			_ = service.Delete()
			return nil, fmt.Errorf("cannot grant log on as a service: %w", err)
		}
		if err = eventlog.InstallAsEventCreate(a.name, eventlog.Error|eventlog.Warning|eventlog.Info); err != nil {
			r.Notes = append(r.Notes, "Could not register the event source. Use nemo server logs.")
		}
		r.Status = "written"
	} else if config.BinaryPathName != line || config.StartType != mgr.StartAutomatic || !config.DelayedAutoStart {
		config.BinaryPathName = line
		config.StartType = mgr.StartAutomatic
		config.DelayedAutoStart = true
		// Leave the stored account and its password with the service manager.
		config.ServiceStartName = ""
		if err = service.UpdateConfig(config); err != nil {
			return nil, err
		}
		r.Status = "written"
	}
	if err = removeSignIn(k); err != nil {
		return r, err
	}
	if g.serverAnswers(ctx) {
		r.Running = true
		r.Notes = append(r.Notes, "Existing sessions kept. Updated settings take effect on the next service start.")
		return r, nil
	}
	if err = service.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return r, err
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if g.serverAnswers(ctx) {
			r.Running = true
			return r, nil
		}
		state, e := service.Query()
		if e != nil {
			return r, e
		}
		if state.State == svc.Stopped {
			break
		}
		select {
		case <-ctx.Done():
			return r, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return r, errors.New("service registered, but startup failed. Check the Application event log and nemo server logs")
}

func (a serviceAccount) uninstall() error {
	scm, e := mgr.Connect()
	if e != nil {
		return e
	}
	defer scm.Disconnect()
	service, e := scm.OpenService(a.name)
	if e != nil {
		return e
	}
	defer service.Close()
	if _, _, e = a.inspect(service); e != nil {
		return e
	}
	state, e := service.Query()
	if e != nil {
		return e
	}
	if state.State != svc.Stopped && state.State != svc.StopPending {
		state, e = service.Control(svc.Stop)
		if e != nil {
			return e
		}
	}
	end := time.Now().Add(20 * time.Second)
	for state.State != svc.Stopped {
		if time.Now().After(end) {
			return errors.New("service did not stop in time")
		}
		time.Sleep(150 * time.Millisecond)
		state, e = service.Query()
		if e != nil {
			return e
		}
	}
	if e = service.Delete(); e != nil {
		return e
	}
	_ = eventlog.Remove(a.name)
	return nil
}

func init() {
	serviceEntry = func(flags []string) error {
		ok, err := svc.IsWindowsService()
		if err != nil || !ok {
			return errors.New("only the Windows service manager may run this entry point")
		}
		a, err := ownService()
		if err != nil {
			return err
		}
		if err = validateWindowsFlags(flags, false); err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		return svc.Run(a.name, &personalService{name: a.name, flags: flags, exe: exe})
	}
}

type personalService struct {
	name, exe string
	flags     []string
}

// Service control runs separately from the account's restricted server.
// Never stop an independently started server that won the startup race.
func (s *personalService) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	var log *eventlog.Log
	if s.name != "" {
		log, _ = eventlog.Open(s.name)
	}
	if log != nil {
		defer log.Close()
		_ = log.Info(1, "Starting the personal server")
	}
	fail := func(reason string) (bool, uint32) {
		if log != nil {
			_ = log.Error(5, reason)
		}
		return false, uint32(windows.ERROR_SERVICE_SPECIFIC_ERROR)
	}
	changes <- svc.Status{State: svc.StartPending, WaitHint: 20000}
	child, err := launchServerProcess(s.exe, os.Environ(), s.flags)
	if err != nil {
		return fail("Failed to start the account process")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := waitForServer(ctx, child.exited, func() (*clientcore.Conn, error) {
		return clientcore.Dial(ctx, defaultEndpoint(), clientcore.DefaultClientInfo(Version))
	})
	if err != nil {
		_ = child.process.Kill()
		return fail("Server did not start in time")
	}
	var status struct{ PID int }
	if conn.Call(ctx, "server.status", nil, &status) != nil || status.PID != child.pid {
		conn.Close()
		_ = child.process.Kill()
		return fail("Another server is already running")
	}
	// The control connection is held only during startup and shutdown.
	conn.Close()
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	changes <- running
	if log != nil {
		_ = log.Info(2, "Personal server is running")
	}
	for {
		select {
		case e := <-child.exited:
			if e != nil {
				return fail("Personal server stopped unexpectedly")
			}
			if log != nil {
				_ = log.Info(4, "Personal server stopped")
			}
			return false, 0
		case req, ok := <-requests:
			if ok && req.Cmd == svc.Interrogate {
				changes <- running
				continue
			}
			if ok && req.Cmd != svc.Stop && req.Cmd != svc.Shutdown {
				continue
			}
			changes <- svc.Status{State: svc.StopPending, WaitHint: 16000}
			if log != nil {
				_ = log.Info(3, "Stop requested")
			}
			return s.stop(child, log)
		}
	}
}

func (s *personalService) stop(child *serverLaunch, log *eventlog.Log) (bool, uint32) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if c, e := clientcore.Dial(ctx, defaultEndpoint(), clientcore.DefaultClientInfo(Version)); e == nil {
		var status struct{ PID int }
		if c.Call(ctx, "server.status", nil, &status) == nil && status.PID == child.pid {
			_ = c.Call(ctx, "server.stop", nil, nil)
		}
		c.Close()
	}
	select {
	case <-child.exited:
		if log != nil {
			_ = log.Info(4, "Personal server stopped")
		}
		return false, 0
	case <-ctx.Done():
		_ = child.process.Kill()
		return false, uint32(windows.ERROR_TIMEOUT)
	}
}
