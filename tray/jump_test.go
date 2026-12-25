package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

type fakeProc struct {
	ppid int
	exe  string
}

func fakeProcs(table map[int]fakeProc, files map[int][]string, ttys map[int]string) procs {
	return procs{
		info: func(pid int) (int, string, bool) {
			p, ok := table[pid]
			return p.ppid, p.exe, ok
		},
		files: func(pid int) []string { return files[pid] },
		tty:   func(pid int) string { return ttys[pid] },
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeVSCode lays out a macOS VS Code bundle and returns it with the path of
// its extension host executable.
func fakeVSCode(t *testing.T) (app, exthost string) {
	app = filepath.Join(t.TempDir(), "Visual Studio Code.app")
	writeFile(t, filepath.Join(app, "Contents", "Resources", "app", "product.json"),
		`{"nameShort":"Code","urlProtocol":"vscode"}`)
	exthost = filepath.Join(app, "Contents", "Frameworks", "Code Helper (Plugin).app", "Contents", "MacOS", "Code Helper (Plugin)")
	return app, exthost
}

const sid = "dfa1e957-66dd-4426-9736-9fb6d50fefbe"

func TestVSCodeSessionOpensInItsOwnWindow(t *testing.T) {
	app, exthost := fakeVSCode(t)
	p := fakeProcs(map[int]fakeProc{
		500: {ppid: 400, exe: "/Users/me/.vscode/extensions/anthropic.claude-code-2.1.322-darwin-arm64/resources/native-binary/claude"},
		400: {ppid: 100, exe: exthost},
		100: {ppid: 1, exe: filepath.Join(app, "Contents", "MacOS", "Code")},
	}, map[int][]string{
		400: {
			"/Users/me/Library/Application Support/Code/User/globalStorage/state.vscdb",
			"/Users/me/Library/Application Support/Code/logs/20261110T192211/window3/exthost/exthost.log",
			"/Users/me/Library/Application Support/Code/logs/20261110T192211/window3/exthost/Anthropic.claude-code/Claude VSCode.log",
		},
	}, nil)
	got := resolve(session{id: sid, pid: 500, host: "claude-vscode"}, p, "")
	want := "vscode://anthropic.claude-code/open?session=" + sid + "&windowId=3"
	if got.url != want || got.app != app || got.window != 3 {
		t.Fatalf("target = %+v, want url %s in %s", got, want, app)
	}
	if logs := "/Users/me/Library/Application Support/Code/logs/20261110T192211/window3"; got.logs != logs {
		t.Errorf("logs = %q, want %q", got.logs, logs)
	}
	if s := got.String(); s != "Visual Studio Code, window 3" {
		t.Errorf("String() = %q", s)
	}
}

// Without the window id VS Code would deliver the link to its last focused
// window, which would resume the session as a second copy: bring the app
// forward instead.
func TestVSCodeSessionWithoutAKnownWindowGetsNoLink(t *testing.T) {
	app, exthost := fakeVSCode(t)
	p := fakeProcs(map[int]fakeProc{
		500: {ppid: 400, exe: "/x/claude"},
		400: {ppid: 100, exe: exthost},
	}, nil, nil)
	got := resolve(session{id: sid, pid: 500, host: "claude-vscode"}, p, t.TempDir())
	if got.url != "" || got.app != app {
		t.Fatalf("target = %+v, want just the app %s", got, app)
	}
}

func TestVSCodeWindowFromRendererLogsWhenFilesAreUnknown(t *testing.T) {
	_, exthost := fakeVSCode(t)
	cfg := t.TempDir()
	logs := filepath.Join(cfg, "Code", "logs")
	// An older run of VS Code, where the same pid once lived in window 1.
	writeFile(t, filepath.Join(logs, "20261101T090000", "window1", "renderer.log"),
		"2026-11-01 09:00:01.000 [info] Started local extension host with pid 400.\n")
	writeFile(t, filepath.Join(logs, "20261110T192211", "window1", "renderer.log"),
		"2026-11-10 19:22:13.134 [info] Started local extension host with pid 4000.\n")
	writeFile(t, filepath.Join(logs, "20261110T192211", "window2", "renderer.2.log"),
		"2026-11-16 14:23:20.833 [info] Started local extension host with pid 400.\n")
	writeFile(t, filepath.Join(logs, "20261110T192211", "window2", "renderer.log"), "rotated\n")
	// A later `code` CLI call leaves an empty run folder behind.
	if err := os.MkdirAll(filepath.Join(logs, "20261123T184601"), 0o755); err != nil {
		t.Fatal(err)
	}

	p := fakeProcs(map[int]fakeProc{500: {ppid: 400, exe: "/x/claude"}, 400: {ppid: 100, exe: exthost}}, nil, nil)
	got := resolve(session{id: sid, pid: 500, host: "claude-vscode"}, p, cfg)
	if got.window != 2 {
		t.Fatalf("window = %d, want 2 (newest run, exact pid)", got.window)
	}
	if want := filepath.Join(logs, "20261110T192211", "window2"); got.logs != want {
		t.Errorf("logs = %q, want %q", got.logs, want)
	}

	// The same pid logged by two windows of the current run: no answer.
	writeFile(t, filepath.Join(logs, "20261110T192211", "window3", "renderer.log"),
		"2026-11-20 10:00:00.000 [info] Started local extension host with pid 400.\n")
	if got := resolve(session{id: sid, pid: 500, host: "claude-vscode"}, p, cfg); got.url != "" {
		t.Fatalf("ambiguous renderer logs gave %s", got.url)
	}
}

func TestWindowFromFilesMustBeUnambiguous(t *testing.T) {
	cases := []struct {
		files []string
		want  int
		dir   string
	}{
		{nil, 0, ""},
		{[]string{"/a/logs/20261110T192211/window12/exthost/exthost.log"}, 12, "/a/logs/20261110T192211/window12"},
		{[]string{`C:\Users\me\AppData\Roaming\Code\logs\20261110T192211\window2\exthost\exthost.log`}, 2,
			`C:\Users\me\AppData\Roaming\Code\logs\20261110T192211\window2`},
		{[]string{"/a/logs/r/window1/exthost/x.log", "/a/logs/r/window2/exthost/y.log"}, 0, ""},
		// Two runs of the editor.
		{[]string{"/a/logs/r/window1/exthost/x.log", "/a/logs/s/window1/exthost/y.log"}, 0, ""},
		// Not an extension host file.
		{[]string{"/a/logs/r/window1/renderer.log"}, 0, ""},
	}
	for _, c := range cases {
		if got, dir := windowFromFiles(c.files); got != c.want || dir != c.dir {
			t.Errorf("windowFromFiles(%q) = %d, %q, want %d, %q", c.files, got, dir, c.want, c.dir)
		}
	}
}

// The link is the Claude Code extension's: a session some other host
// started under an extension host must not be resumed in a new tab.
func TestOnlyExtensionSessionsGetTheLink(t *testing.T) {
	app, exthost := fakeVSCode(t)
	p := fakeProcs(map[int]fakeProc{500: {ppid: 400, exe: "/x/claude"}, 400: {ppid: 100, exe: exthost}},
		map[int][]string{400: {"/a/logs/r/window3/exthost/exthost.log"}}, nil)
	for _, host := range []string{"", "cli", "sdk-ts"} {
		got := resolve(session{id: sid, pid: 500, host: host}, p, "")
		if got.url != "" || got.app != app {
			t.Errorf("host %q: target = %+v, want just the app", host, got)
		}
	}
}

func TestWrappedClaudeStillFindsItsWindow(t *testing.T) {
	_, exthost := fakeVSCode(t)
	p := fakeProcs(map[int]fakeProc{
		500: {ppid: 450, exe: "/x/claude"},
		450: {ppid: 400, exe: "/bin/bash"}, // claudeCode.claudeProcessWrapper
		400: {ppid: 100, exe: exthost},
	}, map[int][]string{400: {"/a/logs/r/window5/exthost/exthost.log"}}, nil)
	if got := resolve(session{id: sid, pid: 500, host: "claude-vscode"}, p, ""); got.window != 5 {
		t.Fatalf("target = %+v, want window 5", got)
	}
}

func TestTerminalSessionGoesToItsTab(t *testing.T) {
	term := "/System/Applications/Utilities/Terminal.app"
	p := fakeProcs(map[int]fakeProc{
		500: {ppid: 490, exe: "/Users/me/.local/share/claude/versions/2.1.204"},
		490: {ppid: 480, exe: "/bin/zsh"},
		480: {ppid: 470, exe: "/usr/bin/login"},
		470: {ppid: 1, exe: term + "/Contents/MacOS/Terminal"},
	}, nil, map[int]string{500: "/dev/ttys003"})
	got := resolve(session{id: sid, pid: 500}, p, "")
	if got.app != term || got.tty != "/dev/ttys003" || got.url != "" {
		t.Fatalf("target = %+v", got)
	}
	if s := got.String(); s != "Terminal, /dev/ttys003" {
		t.Errorf("String() = %q", s)
	}
}

func TestNowhereToGo(t *testing.T) {
	p := fakeProcs(map[int]fakeProc{500: {ppid: 490, exe: "/x/claude"}, 490: {ppid: 1, exe: "/usr/bin/tmux"}}, nil, nil)
	for _, s := range []session{{id: sid}, {id: sid, pid: 500}} {
		if got := resolve(s, p, ""); got != (target{}) {
			t.Errorf("resolve(%+v) = %+v, want nothing", s, got)
		}
	}
	if s := (target{}).String(); s != "nowhere to go" {
		t.Errorf("String() = %q", s)
	}
}

func TestEditorOfReadsProductJSON(t *testing.T) {
	// Linux: resources next to the executable.
	dir := filepath.Join(t.TempDir(), "code")
	writeFile(t, filepath.Join(dir, "resources", "app", "product.json"), `{"nameShort":"Code - Insiders","urlProtocol":"vscode-insiders"}`)
	if ed, ok := editorOf(filepath.Join(dir, "code")); !ok || ed.scheme != "vscode-insiders" || ed.name != "Code - Insiders" {
		t.Errorf("linux layout: %+v %v", ed, ok)
	}
	// Windows: resources in a per-version folder.
	win := filepath.Join(t.TempDir(), "Cursor")
	writeFile(t, filepath.Join(win, "a1b2c3", "resources", "app", "product.json"), `{"nameShort":"Cursor","urlProtocol":"cursor"}`)
	if ed, ok := editorOf(filepath.Join(win, "Cursor.exe")); !ok || ed.scheme != "cursor" {
		t.Errorf("versioned layout: %+v %v", ed, ok)
	}
	// Not an editor, or a product.json whose scheme could not be a URL scheme.
	bad := filepath.Join(t.TempDir(), "bad")
	writeFile(t, filepath.Join(bad, "resources", "app", "product.json"), `{"urlProtocol":"x y"}`)
	for _, exe := range []string{"/bin/zsh", filepath.Join(bad, "bad"), ""} {
		if ed, ok := editorOf(exe); ok {
			t.Errorf("editorOf(%q) = %+v", exe, ed)
		}
	}
}

func TestSessionsCarryTheirProcess(t *testing.T) {
	ss := build(
		map[string]hookFile{"h": {state: stOrange, mtime: now, pid: 77}},
		map[string]regEntry{"r": {PID: 88, SessionID: "r", Status: "busy", Entrypoint: "claude-vscode", StatusUpdatedAt: ms(now)}},
	)
	for _, s := range ss {
		switch s.id {
		case "h":
			if s.pid != 77 || s.host != "" {
				t.Errorf("hook session = %+v", s)
			}
		case "r":
			if s.pid != 88 || s.host != "claude-vscode" {
				t.Errorf("registry session = %+v", s)
			}
		}
	}
}

// fakeCodexServer is the path of the codex binary Codex's VS Code extension
// ships and starts as its app server.
const fakeCodexServer = "/Users/me/.vscode/extensions/openai.chatgpt-26.1218.51550-darwin-arm64/bin/macos-aarch64/codex"

func TestCodexThreadOpensInItsOwnWindow(t *testing.T) {
	app, exthost := fakeVSCode(t)
	p := fakeProcs(map[int]fakeProc{
		600: {ppid: 400, exe: fakeCodexServer},
		400: {ppid: 100, exe: exthost},
		100: {ppid: 1, exe: filepath.Join(app, "Contents", "MacOS", "Code")},
	}, map[int][]string{
		400: {"/Users/me/Library/Application Support/Code/logs/20261223T181255/window2/exthost/exthost.log"},
	}, nil)
	got := resolve(session{id: sid, pid: 600, agent: agentCodex}, p, "")
	want := "vscode://openai.chatgpt/local/" + sid + "?windowId=2"
	if got.url != want || got.app != app || got.window != 2 {
		t.Fatalf("target = %+v, want url %s in %s", got, want, app)
	}
}

func TestCodexThreadWithoutAKnownWindowGetsNoLink(t *testing.T) {
	app, exthost := fakeVSCode(t)
	p := fakeProcs(map[int]fakeProc{600: {ppid: 400, exe: fakeCodexServer}, 400: {ppid: 100, exe: exthost}}, nil, nil)
	got := resolve(session{id: sid, pid: 600, agent: agentCodex}, p, t.TempDir())
	if got.url != "" || got.app != app {
		t.Fatalf("target = %+v, want just the app %s", got, app)
	}
}

// The Codex CLI in VS Code's terminal: its shell's parent, the terminal's
// pty host, lives in the editor's bundle too, and its window is known. The
// panel there would load the CLI's thread a second time, so no link.
func TestCodexCLIInAnEditorTerminalGetsNoLink(t *testing.T) {
	app, exthost := fakeVSCode(t)
	ptyHost := filepath.Join(app, "Contents", "Frameworks", "Code Helper.app", "Contents", "MacOS", "Code Helper")
	p := fakeProcs(map[int]fakeProc{
		600: {ppid: 590, exe: "/opt/homebrew/bin/codex"},
		590: {ppid: 580, exe: "/bin/zsh"},
		580: {ppid: 100, exe: ptyHost},
		400: {ppid: 100, exe: exthost},
		100: {ppid: 1, exe: filepath.Join(app, "Contents", "MacOS", "Code")},
	}, map[int][]string{
		580: {"/a/logs/r/window2/exthost/exthost.log"},
		400: {"/a/logs/r/window2/exthost/exthost.log"},
	}, map[int]string{600: "/dev/ttys009"})
	got := resolve(session{id: sid, pid: 600, agent: agentCodex}, p, "")
	if got.url != "" || got.app != app || got.tty != "/dev/ttys009" {
		t.Fatalf("target = %+v, want the editor and the CLI's tty, no link", got)
	}
}

func TestCodexCLIGoesToItsTerminalTab(t *testing.T) {
	iterm := "/Applications/iTerm.app"
	p := fakeProcs(map[int]fakeProc{
		600: {ppid: 590, exe: "/opt/homebrew/bin/codex"},
		590: {ppid: 580, exe: "/bin/zsh"},
		580: {ppid: 1, exe: iterm + "/Contents/MacOS/iTerm2"},
	}, nil, map[int]string{600: "/dev/ttys004"})
	got := resolve(session{id: sid, pid: 600, agent: agentCodex}, p, "")
	if got.app != iterm || got.tty != "/dev/ttys004" || got.url != "" {
		t.Fatalf("target = %+v", got)
	}
}

// Threads the Codex CLI's managed app-server daemon runs have no window or
// tab of their own.
func TestCodexDaemonThreadGoesNowhere(t *testing.T) {
	daemon := "/Users/me/.codex/packages/app-server-daemon/releases/0.180.0-aarch64-apple-darwin/bin/codex"
	p := fakeProcs(map[int]fakeProc{600: {ppid: 590, exe: daemon}, 590: {ppid: 1, exe: daemon}}, nil, nil)
	if got := resolve(session{id: sid, pid: 600, agent: agentCodex}, p, ""); got != (target{}) {
		t.Fatalf("target = %+v, want nothing", got)
	}
}

// remoteEditor lays out VS Code with the current run's windows, each of which
// logged the connection given for it, as VS Code logs a Remote-SSH window's
// extension host socket. Its processes are all the tray sees running.
func remoteEditor(t *testing.T, logged map[int]string) (cfg, app string, p procs) {
	app, exthost := fakeVSCode(t)
	cfg = t.TempDir()
	logs := filepath.Join(cfg, "Code", "logs")
	// An older run, whose window 3 had the same connection.
	writeFile(t, filepath.Join(logs, "20261201T080000", "window3", "renderer.log"),
		"Creating a socket (renderer-ExtensionHost-2231aaf3-0000-0000-0000-000000000000)...\n")
	for n, conn := range logged {
		writeFile(t, filepath.Join(logs, "20261218T111531", "window"+strconv.Itoa(n), "renderer.log"),
			"2026-12-24 17:29:33.100 [info] Creating a socket (renderer-ExtensionHost-"+conn+"-a8bb-4dc8-9cd8-c1d470279cf2)...\n")
	}
	p = procs{exes: func() []string {
		return []string{"/sbin/launchd", exthost, filepath.Join(app, "Contents", "MacOS", "Code"), "/usr/bin/ssh"}
	}}
	return cfg, app, p
}

const thread = "01a2a8e5-debd-7263-8042-21a067d55f9c"

func TestRemoteCodexChatOpensInItsWindow(t *testing.T) {
	cfg, app, p := remoteEditor(t, map[int]string{10: "fd88b6e6", 11: "2231aaf3"})
	s := session{id: thread, remote: "devbox", agent: agentCodex, via: viaPanel, window: "2231aaf3",
		windows: []string{"2231aaf3", "fd88b6e6"}}
	got := resolve(s, p, cfg)
	want := "vscode://openai.chatgpt/local/" + thread + "?windowId=11"
	if got.url != want || got.app != app || got.window != 11 || got.front {
		t.Fatalf("target = %+v, want %s", got, want)
	}
	if s := got.String(); s != "Visual Studio Code, window 11" {
		t.Errorf("String() = %q", s)
	}
}

func TestRemoteClaudeChatOpensInItsWindow(t *testing.T) {
	cfg, _, p := remoteEditor(t, map[int]string{11: "2231aaf3"})
	s := session{id: sid, remote: "devbox", via: viaPanel, window: "2231aaf3"}
	want := "vscode://anthropic.claude-code/open?session=" + sid + "&windowId=11"
	if got := resolve(s, p, cfg); got.url != want {
		t.Fatalf("url = %q, want %q", got.url, want)
	}
}

// No link selects a terminal; one the Git extension ignores still brings the
// window to the front.
func TestRemoteTerminalBringsItsWindowToTheFront(t *testing.T) {
	cfg, _, p := remoteEditor(t, map[int]string{10: "fd88b6e6", 11: "2231aaf3"})
	s := session{id: thread, remote: "devbox", agent: agentCodex, via: viaTerminal, window: "fd88b6e6",
		windows: []string{"2231aaf3", "fd88b6e6"}}
	got := resolve(s, p, cfg)
	if got.url != "vscode://vscode.git/semaphore?windowId=10" || got.window != 10 || !got.front {
		t.Fatalf("target = %+v", got)
	}
	if s := got.String(); s != "Visual Studio Code, window 10, to the front" {
		t.Errorf("String() = %q", s)
	}
}

// A terminal started before its window was reloaded has lost its window, but
// a machine with one window has only one place to be.
func TestRemoteTerminalFallsBackToTheMachinesOnlyWindow(t *testing.T) {
	cfg, _, p := remoteEditor(t, map[int]string{11: "2231aaf3"})
	s := session{id: thread, remote: "devbox", agent: agentCodex, via: viaTerminal, windows: []string{"2231aaf3"}}
	if got := resolve(s, p, cfg); got.window != 11 || !got.front {
		t.Fatalf("one window: target = %+v, want window 11", got)
	}
	s.windows = []string{"2231aaf3", "fd88b6e6"}
	if got := resolve(s, p, cfg); got != (target{}) {
		t.Fatalf("two windows: target = %+v, want nowhere", got)
	}
}

func TestRemoteSessionWithoutAWindowHereGoesNowhere(t *testing.T) {
	cfg, _, p := remoteEditor(t, map[int]string{10: "2231aaf3", 11: "2231aaf3", 12: "fd88b6e6"})
	for name, s := range map[string]session{
		"not logged here":       {id: thread, remote: "devbox", agent: agentCodex, via: viaPanel, window: "deadbeef"},
		"logged by two windows": {id: thread, remote: "devbox", agent: agentCodex, via: viaPanel, window: "2231aaf3"},
		"not in an editor":      {id: thread, remote: "devbox", agent: agentCodex, window: "fd88b6e6"},
		"panel, window unknown": {id: thread, remote: "devbox", agent: agentCodex, via: viaPanel, windows: []string{"fd88b6e6"}},
	} {
		if got := resolve(s, p, cfg); got != (target{}) {
			t.Errorf("%s: target = %+v, want nowhere", name, got)
		}
	}
	// No editor running here at all.
	s := session{id: thread, remote: "devbox", agent: agentCodex, via: viaPanel, window: "fd88b6e6"}
	if got := resolve(s, procs{exes: func() []string { return []string{"/usr/bin/ssh"} }}, cfg); got != (target{}) {
		t.Errorf("no editor: target = %+v", got)
	}
}

// The id comes from the far machine: one that is not shaped like a session id
// never goes into a link, so the click only brings the window forward.
func TestRemoteChatWithAnOddIDOnlyComesToTheFront(t *testing.T) {
	cfg, _, p := remoteEditor(t, map[int]string{11: "2231aaf3"})
	s := session{id: "x?windowId=1&y", remote: "devbox", agent: agentCodex, via: viaPanel, window: "2231aaf3"}
	if got := resolve(s, p, cfg); got.url != "vscode://vscode.git/semaphore?windowId=11" || !got.front {
		t.Fatalf("target = %+v", got)
	}
}
