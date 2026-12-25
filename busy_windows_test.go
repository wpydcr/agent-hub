package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// busy holds a file for a moment the way a virus scanner may: nobody else can open it until then.
func busy(t *testing.T, path string) {
	t.Helper()
	p, _ := syscall.UTF16PtrFromString(path)
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { syscall.CloseHandle(h) })
}

// What is in a file that nobody can read for a moment is still in it after something was added, or after we
// have given up on that.
func TestBusyFiles(t *testing.T) {
	long := patience
	defer func() { patience = long }()
	for _, patience = range []time.Duration{long, 150 * time.Millisecond} {
		a, b := project(t), project(t)
		add := func(root, name string) { editTree(root, "you", []Op{{Do: "add", ID: "x", Name: name}}) }
		has := func(got, was, added string) {
			t.Helper()
			if !strings.Contains(got, was) || patience == long && !strings.Contains(got, added) {
				t.Errorf("after waiting %s %q is left of %q and %q", patience, got, was, added)
			}
		}

		evs := []Event{{Kind: "user", Text: "No nuts in any cake, ever. Letters to my landlord are always polite."}}
		keepWords([]string{"No nuts in any cake, ever"}, evs)
		busy(t, wordsFile())
		keepWords([]string{"Letters to my landlord are always polite"}, evs)
		has(strings.Join(keptWords(), " "), "No nuts", "always polite")

		add(a, "Menu")
		busy(t, filepath.Join(treeDir(a), "A.md"))
		add(a, "Lights")
		has(readTree(a).overview(nil, overviewMax), "Menu", "Lights")

		busy(t, projectsFile())
		add(b, "Move out")
		has(strings.Join(projects(), " "), a, b)
	}
}
