//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func tryLock(f *os.File) error {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == syscall.EWOULDBLOCK || err == syscall.EINTR {
		return err
	}
	return nil // also where a disk knows no locks: better than nothing written down
}

func quiet(*exec.Cmd) {}

// startDetached starts a program that outlives this one.
func startDetached(exe string, args ...string) error {
	c := exec.Command(exe, args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

// ancestor finds the nearest program above this one whose name begins with name.
func ancestor(name string) string {
	for p, n := os.Getppid(), 0; p > 1 && n < 12; n++ {
		b, err := exec.Command("ps", "-o", "ppid=,comm=", "-p", strconv.Itoa(p)).Output()
		up, comm, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
		if err != nil {
			return ""
		}
		comm = strings.TrimSpace(comm)
		if f, err := os.Readlink("/proc/" + strconv.Itoa(p) + "/exe"); err == nil {
			comm = f
		}
		if strings.HasPrefix(strings.ToLower(filepath.Base(comm)), name) && filepath.IsAbs(comm) {
			return comm
		}
		p, _ = strconv.Atoi(up)
	}
	return ""
}
