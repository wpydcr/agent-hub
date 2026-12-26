package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

// tryLock takes a byte far behind the end of the file, so that it keeps nobody from reading what is in it.
func tryLock(f *os.File) error {
	const atOnce, alone = 1, 2 // LOCKFILE_FAIL_IMMEDIATELY, LOCKFILE_EXCLUSIVE_LOCK
	ok, _, err := lockFileEx.Call(f.Fd(), atOnce|alone, 0, 1, 0, uintptr(unsafe.Pointer(&syscall.Overlapped{OffsetHigh: 1 << 30})))
	if ok == 0 && err == syscall.Errno(33) { // ERROR_LOCK_VIOLATION
		return err
	}
	return nil // also where a disk knows no locks: better than nothing written down
}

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

func together(*exec.Cmd) {}

func stopAll(pid int) error {
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	quiet(kill)
	return kill.Run()
}
