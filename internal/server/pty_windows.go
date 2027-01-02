// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"unsafe"

	"github.com/creack/pty"
	"golang.org/x/sys/windows"
)

// ConPTY has a separate synchronous pipe per direction. The terminal's read
// and write goroutines must remain independent while it drains on shutdown.
type terminalDevice struct {
	input, output *os.File
	mu            sync.Mutex
	console, job  windows.Handle
	pid           int
	close         sync.Once
}

func (d *terminalDevice) Read(p []byte) (int, error)  { return d.output.Read(p) }
func (d *terminalDevice) Write(p []byte) (int, error) { return d.input.Write(p) }
func (d *terminalDevice) Fd() uintptr                 { return d.input.Fd() }
func (d *terminalDevice) Close() error {
	d.close.Do(func() {
		d.finish()
		_ = d.output.Close()
	})
	return nil
}

// Closing the job first ends descendants that inherited console handles.
// ClosePseudoConsole may wait for output consumption on older Windows, so
// never run it on the reader, or under a server or terminal lock.
func (d *terminalDevice) finish() {
	d.mu.Lock()
	job, console := d.job, d.console
	d.job, d.console = 0, 0
	d.mu.Unlock()
	if job != 0 {
		consoleLaunches.Delete(d.pid)
		_ = windows.CloseHandle(job)
	}
	if console != 0 {
		go func() {
			windows.ClosePseudoConsole(console)
			_ = d.input.Close()
		}()
	}
}

func (t *termBlock) closeTTY() {
	if t.ptmx != nil {
		t.ptmx.finish()
	}
}
func (t *termBlock) endProgram() { t.closeTTY() }

func consoleSize(ws *pty.Winsize) windows.Coord {
	return windows.Coord{X: int16(max(1, min(ws.Cols, 32767))), Y: int16(max(1, min(ws.Rows, 32767)))}
}

func resizePTY(d *terminalDevice, ws *pty.Winsize) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.console == 0 {
		return os.ErrClosed
	}
	return windows.ResizePseudoConsole(d.console, consoleSize(ws))
}

func startPTY(cmd *exec.Cmd, ws *pty.Winsize) (*terminalDevice, *os.File, error) {
	if cmd.Err != nil {
		return nil, nil, cmd.Err
	}
	in, write, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer in.Close()
	read, out, err := os.Pipe()
	if err != nil {
		write.Close()
		return nil, nil, err
	}
	defer out.Close()
	d := &terminalDevice{input: write, output: read}
	if err = windows.CreatePseudoConsole(consoleSize(ws), windows.Handle(in.Fd()), windows.Handle(out.Fd()), 0, &d.console); err != nil {
		read.Close()
		write.Close()
		return nil, nil, fmt.Errorf("creating Windows pseudoconsole: %w", err)
	}
	if err = d.launch(cmd); err != nil {
		d.Close()
		return nil, nil, err
	}
	return d, nil, nil
}

// The environment is a sorted, double-NUL-terminated UTF-16 block. Resolve
// overrides case-insensitively with the same last-value rule as os/exec.
func consoleEnv(env []string) ([]uint16, error) {
	if env == nil {
		env = os.Environ()
	}
	byName := make(map[string]string, len(env))
	for _, kv := range env {
		if kv == "" || strings.IndexByte(kv, 0) >= 0 {
			return nil, errors.New("invalid environment entry")
		}
		i := strings.IndexByte(kv[1:], '=')
		if i < 0 {
			return nil, errors.New("invalid environment name")
		}
		byName[strings.ToUpper(kv[:i+1])] = kv
	}
	keys := make([]string, 0, len(byName))
	for k := range byName {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var result []uint16
	for _, k := range keys {
		entry, err := windows.UTF16FromString(byName[k])
		if err != nil {
			return nil, err
		}
		result = append(result, entry...)
	}
	if len(result) == 0 {
		result = append(result, 0)
	}
	return append(result, 0), nil
}

func (d *terminalDevice) launch(cmd *exec.Cmd) error {
	path, err := windows.UTF16PtrFromString(cmd.Path)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(consoleCommandLine(cmd.Args))
	if err != nil {
		return err
	}
	var dir *uint16
	if cmd.Dir != "" {
		if dir, err = windows.UTF16PtrFromString(cmd.Dir); err != nil {
			return err
		}
	}
	env, err := consoleEnv(cmd.Env)
	if err != nil {
		return err
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return err
	}
	defer attrs.Delete()
	// The pseudoconsole attribute takes the pointer-sized HPCON itself.
	console := *(*unsafe.Pointer)(unsafe.Pointer(&d.console))
	if err = attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, console, unsafe.Sizeof(d.console)); err != nil {
		return err
	}
	d.job, err = windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(d.job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return err
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	// Explicit null handles select the console's own streams. Otherwise
	// Windows can copy a redirected server log into the child even when
	// handle inheritance is disabled (microsoft/terminal issue 11276).
	si.Flags = windows.STARTF_USESTDHANDLES
	si.ProcThreadAttributeList = attrs.List()
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_SUSPENDED)
	var pi windows.ProcessInformation
	if err = windows.CreateProcess(path, line, nil, nil, false, flags, &env[0], dir, &si.StartupInfo, &pi); err != nil {
		return err
	}
	defer windows.CloseHandle(pi.Thread)
	defer windows.CloseHandle(pi.Process)
	// Assign before the first instruction. An application must never spawn a
	// descendant outside the lifetime of this pane.
	if err = windows.AssignProcessToJobObject(d.job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		return err
	}
	d.pid = int(pi.ProcessId)
	child, err := os.FindProcess(d.pid)
	if err != nil {
		return err
	}
	if _, err = windows.ResumeThread(pi.Thread); err != nil {
		child.Release()
		return err
	}
	d.remember(cmd.Args, cmd.Env, cmd.Dir)
	cmd.Process = child
	return nil
}

// cmd consumes a single command line after /c or /k, without CRT unescaping.
func consoleCommandLine(args []string) string {
	if len(args) >= 3 && windowsShellKind(args[0]) == "cmd" {
		for i, s := range args[1 : len(args)-1] {
			if strings.EqualFold(s, "/c") || strings.EqualFold(s, "/k") {
				if i+3 == len(args) {
					return windows.ComposeCommandLine(args[:i+2]) + " " + args[i+2]
				}
				break
			}
		}
	}
	return windows.ComposeCommandLine(args)
}
