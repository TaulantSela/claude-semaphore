package main

// Jumping to a session: clicking one in the menu brings its tab forward.
//
//   - VS Code and its forks. The Claude Code extension handles the link
//     <scheme>://anthropic.claude-code/open?session=<id>: it reveals the
//     session's tab, or reopens it if the tab was closed. VS Code hands such a
//     link to its last focused window unless the link names one with
//     windowId=<N>, and a window that does not host the session would resume
//     it as a second copy. So the link only goes out with the hosting
//     window's id; when that is unknown, the app is just brought forward.
//     The id comes from the session's extension host, which keeps its
//     window's log folder (<user data>/logs/<run>/window<N>/exthost/) open,
//     or, where open files cannot be listed, from the renderer log line that
//     recorded the extension host's pid.
//   - Codex in VS Code and its forks. The Codex extension handles
//     <scheme>://openai.chatgpt/<route> by showing that route in its panel,
//     and /local/<thread id> is a thread's chat. Each window's extension host
//     starts its own codex app server, and the hooks of every thread in that
//     window run under it, so the app server's parent tells the window. The
//     same rule as for Claude Code holds: no window id, no link, because
//     another window would load the thread as a second copy.
//   - Terminal and iTerm2 on macOS: the tab whose tty runs the session.
//   - Anything else on macOS: the app that hosts the session.
//   - A session on another machine (remote.go): the editor window here that
//     is connected to it. Its forwarder names the window by the connection
//     that the editor's server there logged, and the editor here logged the
//     same connection in that window's renderer log. A chat in the agent's
//     panel gets its link; a program in the window's terminal, which no link
//     can select, gets a link only to bring the window to the front.
//
// The per-OS pieces (procInfo, openFiles, ttyOf, runningExes, jump) live in
// jump_*.go.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	claudeExtension = "anthropic.claude-code"
	codexExtension  = "openai.chatgpt"
)

// target is where a session lives and how to bring it forward.
type target struct {
	app    string // app bundle (macOS) or executable hosting the session
	url    string // link that reveals the session in its editor window
	window int    // that editor window's id
	tty    string // terminal device running the session
	front  bool   // the link only brings the window to the front
	logs   string // that editor window's log folder, when known (seen.go)
}

func (t target) String() string {
	name := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(t.app), ".app"), ".exe")
	switch {
	case t.url != "" && t.front:
		return fmt.Sprintf("%s, window %d, to the front", name, t.window)
	case t.url != "":
		return fmt.Sprintf("%s, window %d", name, t.window)
	case t.tty != "":
		return fmt.Sprintf("%s, %s", name, t.tty)
	case t.app != "":
		return name
	}
	return "nowhere to go"
}

// procs is the part of the process table the lookup reads; tests fake it.
type procs struct {
	info  func(pid int) (ppid int, exe string, ok bool)
	files func(pid int) []string // paths the process holds open; nil if unknown
	tty   func(pid int) string   // its terminal device; "" if none
	exes  func() []string        // executables of the running processes; nil if unknown
}

var system = procs{info: procInfo, files: openFiles, tty: ttyOf, exes: runningExes}

type proc struct {
	pid int
	exe string
}

// ancestors returns up to n processes above pid, nearest first.
func (p procs) ancestors(pid, n int) []proc {
	var out []proc
	ppid, _, ok := p.info(pid)
	for ok && ppid > 1 && len(out) < n {
		var next int
		var exe string
		if next, exe, ok = p.info(ppid); ok {
			out = append(out, proc{ppid, exe})
			ppid = next
		}
	}
	return out
}

// resolve works out where session s lives. userConfig is the folder that
// holds editors' user data (os.UserConfigDir). The zero target means there is
// nowhere to go.
func resolve(s session, p procs, userConfig string) target {
	if s.remote != "" {
		return resolveRemote(s, p, userConfig)
	}
	if s.pid <= 0 {
		return target{}
	}
	chain := p.ancestors(s.pid, 8)
	if s.host == "claude-vscode" {
		// The extension starts claude directly, or through the wrapper set
		// in claudeCode.claudeProcessWrapper, so its host is close by.
		for _, a := range chain[:min(len(chain), 3)] {
			ed, ok := editorOf(a.exe)
			if !ok {
				continue
			}
			t := target{app: ed.app}
			if n, dir := windowOf(a.pid, ed, p, userConfig); n > 0 {
				t.window, t.logs = n, dir
				t.url = fmt.Sprintf("%s://%s/open?session=%s&windowId=%d",
					ed.scheme, claudeExtension, url.QueryEscape(s.id), n)
			}
			return t
		}
	}
	if s.agent == agentCodex && len(chain) > 0 {
		// Only the direct parent counts. The Codex CLI's parent is a shell,
		// and in an editor's integrated terminal that shell's parent is an
		// editor process too, but the panel there would load the CLI's
		// thread as a second copy.
		if ed, ok := editorOf(chain[0].exe); ok {
			t := target{app: ed.app}
			if n, dir := windowOf(chain[0].pid, ed, p, userConfig); n > 0 {
				t.window, t.logs = n, dir
				t.url = fmt.Sprintf("%s://%s/local/%s?windowId=%d",
					ed.scheme, codexExtension, url.PathEscape(s.id), n)
			}
			return t
		}
	}
	// A terminal session: the nearest app above it is the terminal (or the
	// editor whose integrated terminal runs it).
	for _, a := range chain {
		if app := bundleOf(a.exe); app != "" {
			return target{app: app, tty: p.tty(s.pid)}
		}
	}
	return target{}
}

// editor is VS Code or a fork (Insiders, Cursor, VSCodium, …), known by the
// product.json it ships.
type editor struct {
	app    string // bundle (macOS) or executable
	scheme string // product.json urlProtocol, e.g. "vscode"
	name   string // product.json nameShort, e.g. "Code": names its user data folder
}

var schemeRe = regexp.MustCompile(`^[a-z][a-z0-9+.-]*$`)

func editorOf(exe string) (editor, bool) {
	var products []string
	app := bundleOf(exe)
	if app != "" {
		products = []string{filepath.Join(app, "Contents", "Resources", "app", "product.json")}
	} else if exe != "" {
		app = exe
		dir := filepath.Dir(exe)
		products = []string{filepath.Join(dir, "resources", "app", "product.json")}
		// Some Windows installs keep resources in a per-version folder.
		more, _ := filepath.Glob(filepath.Join(dir, "*", "resources", "app", "product.json"))
		products = append(products, more...)
	}
	for _, f := range products {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var p struct {
			URLProtocol string `json:"urlProtocol"`
			NameShort   string `json:"nameShort"`
		}
		if json.Unmarshal(raw, &p) == nil && schemeRe.MatchString(p.URLProtocol) {
			return editor{app: app, scheme: p.URLProtocol, name: p.NameShort}, true
		}
	}
	return editor{}, false
}

// bundleOf returns the outermost .app bundle that contains exe, or "".
var bundleRe = regexp.MustCompile(`^(.*?\.app)[\\/]`)

func bundleOf(exe string) string {
	if m := bundleRe.FindStringSubmatch(exe); m != nil {
		return m[1]
	}
	return ""
}

// windowOf returns the id of the editor window whose extension host is pid,
// and that window's log folder, or 0 when it cannot be sure.
func windowOf(pid int, ed editor, p procs, userConfig string) (int, string) {
	if n, dir := windowFromFiles(p.files(pid)); n > 0 {
		return n, dir
	}
	if userConfig == "" || ed.name == "" {
		return 0, ""
	}
	return windowFromRendererLogs(filepath.Join(userConfig, ed.name, "logs"), pid)
}

// exthostLogRe matches a file in a window's extension host log folder; the
// first group is the window's log folder, the second its id.
var exthostLogRe = regexp.MustCompile(`^(.*[\\/]logs[\\/][^\\/]+[\\/]window(\d+))[\\/]exthost[\\/]`)

// windowFromFiles reads the window id, and the window's log folder, off the
// log files an extension host holds open. They must all agree.
func windowFromFiles(files []string) (int, string) {
	found, dir := 0, ""
	for _, f := range files {
		m := exthostLogRe.FindStringSubmatch(f)
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[2])
		if err != nil || (found != 0 && (n != found || m[1] != dir)) {
			return 0, ""
		}
		found, dir = n, m[1]
	}
	return found, dir
}

// windowFromRendererLogs finds the window whose renderer logged "Started
// local extension host with pid <pid>." in the running instance's logs. The
// line can rotate out of a long-lived window's logs, and a pid can be reused,
// so anything but exactly one window is no answer.
func windowFromRendererLogs(logs string, pid int) (int, string) {
	return windowLogging(logs, []byte(fmt.Sprintf(" extension host with pid %d.", pid)))
}

// windowLogging returns the window of the running editor instance whose
// renderer log holds needle, and that window's log folder, or 0 unless
// exactly one window does.
func windowLogging(logs string, needle []byte) (int, string) {
	// Run folders are timestamps (20261110T192211). The running instance's
	// is the newest one with windows: every `code` CLI call adds an empty one.
	runs, _ := os.ReadDir(logs) // sorted by name, so oldest first
	var windows []string
	for i := len(runs) - 1; i >= 0 && len(windows) == 0; i-- {
		if runs[i].IsDir() {
			windows, _ = filepath.Glob(filepath.Join(logs, runs[i].Name(), "window*"))
		}
	}
	found, dir := 0, ""
	for _, w := range windows {
		n, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(w), "window"))
		if err != nil {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(w, "renderer*.log"))
		for _, f := range files {
			if raw, err := os.ReadFile(f); err == nil && bytes.Contains(raw, needle) {
				if found != 0 && found != n {
					return 0, ""
				}
				found, dir = n, w
				break
			}
		}
	}
	return found, dir
}

// threadIDRe is the shape of the session ids a link to an agent's panel may
// carry: Claude Code's and Codex's are UUIDs.
var threadIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// resolveRemote works out where a session on another machine shows: in the
// window of an editor here that is connected to that machine (see the top of
// this file). What the report says is only trusted as far as remote.go
// checked it: the link always names a window an editor here logged.
func resolveRemote(s session, p procs, userConfig string) target {
	conn := s.window
	if conn == "" && s.via == viaTerminal && len(s.windows) == 1 {
		// A terminal that started before its window was last reloaded holds
		// an address that no longer leads to the window, but a machine with
		// one editor window has only one window it can be in.
		conn = s.windows[0]
	}
	if conn == "" || s.via == "" || p.exes == nil || userConfig == "" {
		return target{}
	}
	ed, n := remoteWindow(conn, p.exes(), userConfig)
	if n == 0 {
		return target{}
	}
	t := target{app: ed.app, window: n}
	switch {
	case s.via == viaPanel && s.agent == agentCodex && threadIDRe.MatchString(s.id):
		t.url = fmt.Sprintf("%s://%s/local/%s?windowId=%d", ed.scheme, codexExtension, s.id, n)
	case s.via == viaPanel && s.agent == "" && threadIDRe.MatchString(s.id):
		t.url = fmt.Sprintf("%s://%s/open?session=%s&windowId=%d", ed.scheme, claudeExtension, s.id, n)
	default:
		// A program in the window's terminal: no link selects a terminal, but
		// a window that handles a link comes to the front. The Git extension
		// ignores every link but /clone, and VS Code lets it open links
		// without asking first.
		t.url = fmt.Sprintf("%s://vscode.git/semaphore?windowId=%d", ed.scheme, n)
		t.front = true
	}
	return t
}

// remoteWindow finds, among the editors that are running here, the window
// whose renderer logged the connection conn (it names its extension host's
// socket "renderer-ExtensionHost-<connection id>"). Anything but exactly one
// window is no answer.
func remoteWindow(conn string, exes []string, userConfig string) (editor, int) {
	needle := []byte("renderer-ExtensionHost-" + conn)
	var found editor
	foundN := 0
	tried := map[string]bool{}  // app bundles and folders already looked at
	logged := map[string]bool{} // user data folders already searched
	for _, exe := range exes {
		key := bundleOf(exe)
		if key == "" {
			key = filepath.Dir(exe)
		}
		if tried[key] {
			continue
		}
		tried[key] = true
		ed, ok := editorOf(exe)
		if !ok || ed.name == "" || logged[ed.name] {
			continue
		}
		logged[ed.name] = true
		if n, _ := windowLogging(filepath.Join(userConfig, ed.name, "logs"), needle); n > 0 {
			if foundN != 0 {
				return editor{}, 0
			}
			found, foundN = ed, n
		}
	}
	return found, foundN
}

// goTo brings session s forward. It shells out, so it runs off the tray's
// event loop.
func goTo(s session) error {
	cfg, _ := os.UserConfigDir()
	return jump(resolve(s, system, cfg))
}

// run executes a helper command and returns its output.
func run(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second // an app it launches must not hold our pipe open
	out, err := cmd.Output()
	return string(out), err
}
