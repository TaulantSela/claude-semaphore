package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func procInfo(pid int) (int, string, bool) {
	dir := "/proc/" + strconv.Itoa(pid)
	raw, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return 0, "", false
	}
	// "pid (comm) state ppid …": comm may hold spaces and parentheses, so
	// count fields from its last ')'.
	s := string(raw)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, "", false
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0, "", false
	}
	ppid, err := strconv.Atoi(f[1])
	if err != nil {
		return 0, "", false
	}
	exe, _ := os.Readlink(dir + "/exe")
	return ppid, strings.TrimSuffix(exe, " (deleted)"), true
}

func openFiles(pid int) []string {
	dir := "/proc/" + strconv.Itoa(pid) + "/fd"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var files []string
	for _, e := range entries {
		if p, err := os.Readlink(filepath.Join(dir, e.Name())); err == nil && strings.HasPrefix(p, "/") {
			files = append(files, p)
		}
	}
	return files
}

// Terminal tabs are only scripted on macOS.
func ttyOf(int) string { return "" }

// runningExes lists the executables of the running processes, one entry per
// program.
func runningExes() []string {
	links, _ := filepath.Glob("/proc/[0-9]*/exe")
	var exes []string
	seen := map[string]bool{}
	for _, l := range links {
		if p, err := os.Readlink(l); err == nil {
			p = strings.TrimSuffix(p, " (deleted)")
			if !seen[p] {
				seen[p] = true
				exes = append(exes, p)
			}
		}
	}
	return exes
}

func jump(t target) error {
	if t.url == "" {
		return nil
	}
	_, err := run(10*time.Second, "xdg-open", t.url)
	return err
}

func openURL(u string) error {
	_, err := run(10*time.Second, "xdg-open", u)
	return err
}
