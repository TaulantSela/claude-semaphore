package main

/*
#cgo LDFLAGS: -framework CoreServices
#include <CoreServices/CoreServices.h>
#include <stdlib.h>
#include <string.h>

// mayAutomate returns noErr when this process may already send Apple events
// to the app with the bundle id given. It never asks the user.
static int mayAutomate(const char *bundleID) {
	AEAddressDesc app;
	OSErr err = AECreateDesc(typeApplicationBundleID, bundleID, (Size)strlen(bundleID), &app);
	if (err != noErr) {
		return err;
	}
	OSStatus status = AEDeterminePermissionToAutomateTarget(&app, typeWildCard, typeWildCard, false);
	AEDisposeDesc(&app);
	return (int)status;
}
*/
import "C"

import (
	"path/filepath"
	"strings"
	"time"
	"unsafe"
)

// terminalApp is a terminal whose selected tab the tray can read.
type terminalApp struct {
	bundleID string
	script   string // prints the tty of its front window's selected tab
}

var terminalApps = map[string]terminalApp{
	"terminal.app": {"com.apple.Terminal", `tell application id "com.apple.Terminal" to get tty of selected tab of front window`},
	"iterm.app":    {"com.googlecode.iterm2", `tell application id "com.googlecode.iterm2" to get tty of current session of current window`},
	"iterm2.app":   {"com.googlecode.iterm2", `tell application id "com.googlecode.iterm2" to get tty of current session of current window`},
}

// frontTabs returns the sessions among ts whose tab is the selected tab of
// the frontmost app's front window.
func frontTabs(ts []termSession) []string {
	return frontTabsWith(ts, frontApp, mayAutomate, func(script string) string {
		out, err := run(5*time.Second, "/usr/bin/osascript", "-e", script)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	})
}

// frontTabsWith is frontTabs with its questions to macOS passed in: front
// returns the frontmost app's bundle id, may says whether the tray may
// already control an app, and ask runs an AppleScript.
func frontTabsWith(ts []termSession, front func() string, may func(string) bool, ask func(string) string) []string {
	id := front()
	var app terminalApp
	for _, t := range ts {
		if a, ok := terminalApps[strings.ToLower(filepath.Base(t.app))]; ok && strings.EqualFold(a.bundleID, id) {
			app = a
			break
		}
	}
	if app.script == "" || !may(app.bundleID) {
		return nil // no session's terminal is in front, or macOS would ask first
	}
	tty := ask(app.script)
	if tty == "" {
		return nil
	}
	var ids []string
	for _, t := range ts {
		if a := terminalApps[strings.ToLower(filepath.Base(t.app))]; a.bundleID == app.bundleID && t.tty == tty {
			ids = append(ids, t.id)
		}
	}
	return ids
}

// frontApp returns the bundle id of the frontmost app, or "". lsappinfo
// needs no permission.
func frontApp() string {
	asn, err := run(2*time.Second, "/usr/bin/lsappinfo", "front")
	if err != nil || strings.TrimSpace(asn) == "" {
		return ""
	}
	out, err := run(2*time.Second, "/usr/bin/lsappinfo", "info", "-only", "bundleid", strings.TrimSpace(asn))
	if err != nil {
		return ""
	}
	// "CFBundleIdentifier"="com.apple.Terminal"
	_, id, ok := strings.Cut(strings.TrimSpace(out), "=")
	if !ok {
		return ""
	}
	return strings.Trim(id, `"`)
}

// mayAutomate says whether macOS already lets the tray control the app with
// the bundle id given, so that asking it something brings up no prompt.
func mayAutomate(bundleID string) bool {
	cs := C.CString(bundleID)
	defer C.free(unsafe.Pointer(cs))
	return C.mayAutomate(cs) == 0
}
