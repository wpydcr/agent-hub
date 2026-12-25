package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	noWindow  = 0x08000000
	detached  = 0x00000008
	newGroup  = 0x00000200
	breakaway = 0x01000000 // out of the job object, so that the host ending a hook does not end the loop
)

func quiet(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: noWindow}
}

// startDetached starts a program that outlives this one.
func startDetached(exe string, args ...string) error {
	start := func(flags uint32) error {
		c := exec.Command(exe, args...)
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: flags}
		if err := c.Start(); err != nil {
			return err
		}
		return c.Process.Release()
	}
	if start(detached|newGroup|breakaway) == nil {
		return nil
	}
	return start(detached | newGroup) // some jobs do not let anything out
}

// ancestor finds the nearest program above this one whose name begins with name.
func ancestor(name string) string {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(snap)
	up, is := map[uint32]uint32{}, map[uint32]string{}
	var e syscall.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = syscall.Process32First(snap, &e); err == nil; err = syscall.Process32Next(snap, &e) {
		up[e.ProcessID], is[e.ProcessID] = e.ParentProcessID, syscall.UTF16ToString(e.ExeFile[:])
	}
	for p, n := uint32(os.Getppid()), 0; p != 0 && n < 12; p, n = up[p], n+1 {
		if strings.HasPrefix(strings.ToLower(is[p]), name) {
			if f := imagePath(p); strings.HasPrefix(strings.ToLower(filepath.Base(f)), name) {
				return f
			}
		}
	}
	return ""
}

func imagePath(pid uint32) string {
	h, err := syscall.OpenProcess(0x1000, false, pid) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
	b := make([]uint16, 1024)
	n := uint32(len(b))
	k := syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW")
	if r, _, _ := k.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(b[:n])
}
