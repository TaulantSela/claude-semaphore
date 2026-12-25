package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Lines as the extensions log them.
const (
	focusedMsg = `Received message from webview: {"type":"request","requestId":"t0fmqtp91h","request":{"type":"webview_focused","hasScreenReader":"<boolean>"}}`
	blurredMsg = `Received message from webview: {"type":"webview_blurred"}`
	unreadMsg  = `Received message from webview: {"type":"request","requestId":"ecy1r7g8etu","request":{"type":"set_session_unread","sessionKey":"[REDACTED]","unread":true}}`
	readMsg    = `Received message from webview: {"type":"request","requestId":"x8n6b8j1ps","request":{"type":"set_session_unread","sessionKey":"[REDACTED]","unread":false}}`
	tabMsg     = `Received message from webview: {"type":"request","requestId":"6gjch1m5t2h","request":{"type":"rename_tab","title":"<string>","hasPendingPermissions":false,"hasUnseenCompletion":true}}`
	claudeMsg  = `From claude: 2026-12-25T11:52:54.298Z [INFO] [Stall] tool_dispatch_start tool=Bash toolUseId=toolu_01XEGm73UuPQRCajCmNhRHoA permissionDecisionMs=3`
)

const codexThread = "01a2a8e4-e672-7b11-b26d-6809d951c18b"

func codexMsg(active, id string) string {
	return "[extension-app-server-manager] thread_stream_view_activity_changed active=" + active +
		" conversationId=" + id + " historyAttached=true resumeState=resumed"
}

// t0 is when the sessions in these tests finish, give or take.
var t0 = time.Date(2026, 12, 25, 12, 51, 1, 0, time.Local)

func at(d time.Duration) time.Time { return t0.Add(d) }

func logLine(when time.Time, msg string) string {
	return when.Format(logTimeLayout) + " [info] " + msg + "\n"
}

func appendFile(t *testing.T, path, body string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
}

func TestParseEvent(t *testing.T) {
	when := at(578 * time.Millisecond)
	cases := []struct {
		line string
		kind eventKind
		id   string
	}{
		{logLine(when, focusedMsg), evFocused, ""},
		{logLine(when, blurredMsg), evBlurred, ""},
		{logLine(when, unreadMsg), evUnread, ""},
		{logLine(when, codexMsg("true", codexThread)), evOpened, codexThread},
		// A click on a permission card counts as focus too.
		{logLine(when, `Received message from webview: {"type":"request","requestId":"a","request":{"type":"webview_focused","isCardClick":"<boolean>","hasScreenReader":"<boolean>"}}`), evFocused, ""},
		{logLine(when, readMsg), 0, ""},
		{logLine(when, tabMsg), 0, ""},
		{logLine(when, claudeMsg), 0, ""},
		{logLine(when, codexMsg("false", codexThread)), 0, ""},
		// What claude prints is no message from the webview.
		{logLine(when, `From claude: {"type":"webview_blurred"}`), 0, ""},
		// The cut-off end of a line has no time.
		{`Received message from webview: {"type":"webview_blurred"}`, 0, ""},
		{"", 0, ""},
	}
	for _, c := range cases {
		e, ok := parseEvent([]byte(strings.TrimSuffix(c.line, "\n")))
		if ok != (c.kind != 0) || e.kind != c.kind || e.id != c.id {
			t.Errorf("parseEvent(%q) = %+v, %v; want kind %d id %q", c.line, e, ok, c.kind, c.id)
			continue
		}
		if ok && !e.at.Equal(when) {
			t.Errorf("parseEvent(%q) at %v, want %v", c.line, e.at, when)
		}
	}
}

func ev(kind eventKind, d time.Duration) logEvent { return logEvent{at: at(d), kind: kind} }

func TestFocusAt(t *testing.T) {
	s := time.Second
	cases := []struct {
		name string
		base bool
		evs  []logEvent
		at   time.Duration
		want bool
	}{
		{"nothing logged", false, nil, 0, false},
		{"focus before", false, []logEvent{ev(evFocused, -s)}, 0, true},
		{"focus only after", false, []logEvent{ev(evFocused, s)}, 0, false},
		{"focus, then blur", false, []logEvent{ev(evFocused, -2*s), ev(evBlurred, -s)}, 0, false},
		{"blur after does not count", false, []logEvent{ev(evFocused, -s), ev(evBlurred, s)}, 0, true},
		{"switching tabs: blur, focus", false, []logEvent{ev(evBlurred, -s), ev(evFocused, -s)}, 0, true},
		{"switching tabs: focus, blur", false, []logEvent{ev(evFocused, -s), ev(evBlurred, -s)}, 0, true},
		{"focused before the events", true, []logEvent{ev(evUnread, -s)}, 0, true},
		{"focused before, blurred since", true, []logEvent{ev(evBlurred, -s)}, 0, false},
	}
	for _, c := range cases {
		if got := focusAt(c.base, c.evs, at(c.at)); got != c.want {
			t.Errorf("%s: focusAt = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestFocusedAfter(t *testing.T) {
	s := time.Second
	if focusedAfter([]logEvent{ev(evFocused, -s), ev(evBlurred, s), ev(evUnread, 2*s)}, t0) {
		t.Error("a focus before the turn ended counts")
	}
	if !focusedAfter([]logEvent{ev(evBlurred, -s), ev(evFocused, 8*s)}, t0) {
		t.Error("a focus after the turn ended does not count")
	}
}

func TestWatchedTheEnd(t *testing.T) {
	s, ms := time.Second, time.Millisecond
	cases := []struct {
		name string
		base bool
		evs  []logEvent
		want bool
	}{
		{"focused when it ended", false, []logEvent{ev(evFocused, -60*s)}, true},
		{"left right after", false, []logEvent{ev(evFocused, -60*s), ev(evBlurred, s)}, true},
		{"away when it ended", false, []logEvent{ev(evFocused, -60*s), ev(evBlurred, -30*s)}, false},
		{"marked unread as it ended", false, []logEvent{ev(evFocused, -60*s), ev(evUnread, 13*ms)}, false},
		{"marked unread just before green", false, []logEvent{ev(evFocused, -60*s), ev(evUnread, -1500*ms)}, false},
		{"a turn marked unread later on", false, []logEvent{ev(evFocused, -60*s), ev(evUnread, 10*s)}, false},
		{"a turn marked unread long before", false, []logEvent{ev(evUnread, -60*s), ev(evFocused, -30*s)}, true},
		{"focus known only from before the events kept", true, nil, true},
	}
	for _, c := range cases {
		if got := watchedTheEnd(c.base, c.evs, t0); got != c.want {
			t.Errorf("%s: watchedTheEnd = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSettledCountsFromWhenATurnIsFirstSeen(t *testing.T) {
	s := time.Second
	w := &seenWatch{green: map[string]greenSince{}}
	turn := session{id: "a", since: at(-time.Minute)}
	for _, c := range []struct {
		at   time.Duration
		want bool
	}{{0, false}, {3 * s, false}, {4 * s, true}} {
		if got := w.settled(turn, at(c.at)); got != c.want {
			t.Errorf("first turn, %v after first seen: settled = %v", c.at, got)
		}
	}
	next := session{id: "a", since: at(5 * s)}
	if w.settled(next, at(6*s)) {
		t.Error("the next turn counts as settled at once")
	}
	if !w.settled(next, at(10*s)) {
		t.Error("the next turn does not settle")
	}
}

func TestThreadOpened(t *testing.T) {
	evs := []logEvent{
		{at: at(-time.Minute), kind: evOpened, id: codexThread},
		{at: at(time.Second), kind: evOpened, id: "01a288a6-6ebb-7920-996f-2571e95dac84"},
	}
	if threadOpened(evs, codexThread, t0) {
		t.Error("a chat opened before the turn ended counts")
	}
	evs = append(evs, logEvent{at: at(2 * time.Second), kind: evOpened, id: strings.ToUpper(codexThread)})
	if !threadOpened(evs, codexThread, t0) {
		t.Error("the chat opened after the turn ended does not count")
	}
}

func TestExtLogFollowsTheLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Claude VSCode.log")
	appendFile(t, path, logLine(at(-3*time.Second), claudeMsg)+logLine(at(-2*time.Second), focusedMsg))
	var l extLog
	kinds := func() []eventKind {
		var out []eventKind
		for _, e := range l.events {
			out = append(out, e.kind)
		}
		return out
	}
	expect := func(step string, want ...eventKind) {
		t.Helper()
		if got := kinds(); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: events %v, want %v", step, got, want)
		}
	}

	l.catchUp(path)
	expect("first read", evFocused)

	// A line still being written waits until it is whole.
	line := logLine(at(-time.Second), blurredMsg)
	appendFile(t, path, line[:30])
	l.catchUp(path)
	expect("half a line", evFocused)
	appendFile(t, path, line[30:])
	l.catchUp(path)
	expect("the whole line", evFocused, evBlurred)

	// Windows ends lines with CRLF.
	appendFile(t, path, strings.TrimSuffix(logLine(at(0), unreadMsg), "\n")+"\r\n")
	l.catchUp(path)
	expect("a CRLF line", evFocused, evBlurred, evUnread)

	// VS Code rotates the log: the old file moves aside, a new one starts.
	if err := os.Rename(path, filepath.Join(dir, "Claude VSCode.1.log")); err != nil {
		t.Fatal(err)
	}
	appendFile(t, path, logLine(at(time.Second), focusedMsg))
	l.catchUp(path)
	expect("after rotating", evFocused, evBlurred, evUnread, evFocused)

	// A log cut short is read again from its start.
	if err := os.WriteFile(path, []byte(logLine(at(2*time.Second), blurredMsg)), 0o644); err != nil {
		t.Fatal(err)
	}
	l.catchUp(path)
	expect("after truncating", evFocused, evBlurred, evUnread, evFocused, evBlurred)

	// A log that went away leaves what was read.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	l.catchUp(path)
	expect("gone", evFocused, evBlurred, evUnread, evFocused, evBlurred)
}

func TestExtLogFirstReadStartsNearTheEnd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Claude VSCode.log")
	focus := logLine(at(-time.Hour), focusedMsg)
	filler := logLine(at(-time.Hour), claudeMsg)
	blur := logLine(at(-time.Second), blurredMsg)
	var b strings.Builder
	b.WriteString(focus) // too far back to read
	for b.Len() < 4096 {
		b.WriteString(filler)
	}
	// The read starts 10 bytes into this focus, within its time: the rest of
	// the line must not count.
	b.WriteString(focus)
	tail := firstRead + 10 - len(focus) // what the read covers after it
	n := 0
	for n+len(filler)+len(blur) < tail {
		b.WriteString(filler)
		n += len(filler)
	}
	b.WriteString(strings.Repeat("x", tail-n-len(blur)-1) + "\n")
	b.WriteString(blur)
	appendFile(t, path, b.String())

	var l extLog
	l.catchUp(path)
	if len(l.events) != 1 || l.events[0].kind != evBlurred || l.base {
		t.Fatalf("first read: base %v, events %+v; want only the blur", l.base, l.events)
	}
	if info, _ := os.Stat(path); l.offset != info.Size() {
		t.Fatalf("offset %d, want the end, %d", l.offset, info.Size())
	}
}

func TestTrimFoldsFocusIntoBase(t *testing.T) {
	s := time.Second
	l := extLog{events: []logEvent{ev(evFocused, -3*s), ev(evBlurred, -2*s), ev(evFocused, -s)}}
	l.trim(at(-1500 * time.Millisecond))
	if l.base || len(l.events) != 1 {
		t.Fatalf("after a focus and a blur: base %v, events %+v", l.base, l.events)
	}
	l.trim(at(0))
	if !l.base || len(l.events) != 0 {
		t.Fatalf("after the last focus: base %v, events %+v", l.base, l.events)
	}
}

func TestExtensionLogFindsItsFolder(t *testing.T) {
	window := filepath.Join(t.TempDir(), "window4")
	writeFile(t, filepath.Join(window, "exthost", "Anthropic.claude-code", "Claude VSCode.log"), "")
	want := filepath.Join(window, "exthost", "Anthropic.claude-code", "Claude VSCode.log")
	if got := extensionLog(window, claudeExtension, "Claude VSCode.log"); got != want {
		t.Errorf("extensionLog = %q, want %q", got, want)
	}
	if got := extensionLog(window, codexExtension, "Codex.log"); got != "" {
		t.Errorf("extensionLog for a missing extension = %q", got)
	}
}

// A window's log folder with the two extensions' logs.
func fakeWindow(t *testing.T, root, name, claude, codex string) string {
	dir := filepath.Join(root, name)
	writeFile(t, filepath.Join(dir, "exthost", "Anthropic.claude-code", "Claude VSCode.log"), claude)
	writeFile(t, filepath.Join(dir, "exthost", "openai.chatgpt", "Codex.log"), codex)
	return dir
}

func TestSeenWatchCheck(t *testing.T) {
	s := time.Second
	root := t.TempDir()
	// In window 1 a Claude tab gained focus after the sessions finished.
	w1 := fakeWindow(t, root, "window1",
		logLine(at(-60*s), blurredMsg)+logLine(at(8*s), focusedMsg),
		"")
	// Window 2 has been in the background throughout, but a Codex thread's
	// chat opened there.
	w2 := fakeWindow(t, root, "window2",
		logLine(at(-60*s), blurredMsg)+logLine(at(300*time.Millisecond), unreadMsg),
		logLine(at(5*s), codexMsg("true", codexThread)))
	// In windows 3 and 4 a Claude tab has had focus since before the
	// sessions ended. Window 4 runs another Claude session, which may have
	// been the one in front.
	w3 := fakeWindow(t, root, "window3", logLine(at(-60*s), focusedMsg), "")
	w4 := fakeWindow(t, root, "window4", logLine(at(-60*s), focusedMsg), "")

	g := stGreen
	sessions := []session{
		{id: "claude-in-w1", pid: 11, host: "claude-vscode", state: g, since: t0},
		{id: "codex-in-w1", pid: 12, agent: agentCodex, state: g, since: t0},
		{id: "claude-in-w2", pid: 21, host: "claude-vscode", state: g, since: t0},
		{id: codexThread, pid: 22, agent: agentCodex, state: g, since: t0},
		{id: "other-codex-in-w2", pid: 23, agent: agentCodex, state: g, since: t0},
		{id: "terminal-in-front", pid: 31, state: g, since: t0},
		{id: "terminal-behind", pid: 32, state: g, since: t0},
		{id: "nowhere", pid: 41, state: g, since: t0},
		{id: "claude-watched-in-w3", pid: 51, host: "claude-vscode", state: g, since: t0},
		{id: "codex-in-w3", pid: 52, agent: agentCodex, state: stOrange, since: t0},
		{id: "claude-in-w4", pid: 61, host: "claude-vscode", state: g, since: t0},
		{id: "busy-claude-in-w4", pid: 62, host: "claude-vscode", state: stOrange, since: t0},
		{id: "busy-claude-in-w1", pid: 14, host: "claude-vscode", state: stOrange, since: t0},
	}
	targets := map[int]target{
		11: {logs: w1}, 12: {logs: w1},
		21: {logs: w2}, 22: {logs: w2}, 23: {logs: w2},
		31: {app: "/System/Applications/Utilities/Terminal.app", tty: "/dev/ttys003"},
		32: {app: "/System/Applications/Utilities/Terminal.app", tty: "/dev/ttys004"},
		51: {logs: w3}, 52: {logs: w3},
		61: {logs: w4}, 62: {logs: w4},
		14: {logs: w1},
	}
	resolved := map[int]int{}
	var asked []termSession
	w := &seenWatch{
		resolve: func(s session) target { resolved[s.pid]++; return targets[s.pid] },
		front: func(ts []termSession) []string {
			asked = ts
			return []string{"terminal-in-front"}
		},
		targets: map[string]knownTarget{},
		logs:    map[string]*extLog{},
		green:   map[string]greenSince{},
	}

	got := w.check(sessions, at(10*s))
	want := []seenMark{{"claude-in-w1", t0}, {"codex-in-w1", t0}, {codexThread, t0}, {"terminal-in-front", t0}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("check = %v\nwant    %v", got, want)
	}
	if len(asked) != 2 || asked[0].tty != "/dev/ttys003" || asked[1].id != "terminal-behind" {
		t.Errorf("asked about terminal tabs %+v", asked)
	}

	// The session watched as it finished waits until the extension has had
	// time to mark it unread, counted from when a check first saw it green.
	if got := w.check(sessions, at(11*s)); len(got) != 4 {
		t.Errorf("a second later: %v", got)
	}
	got = w.check(sessions, at(14*s))
	if len(got) != 5 || got[3] != (seenMark{"claude-watched-in-w3", t0}) {
		t.Errorf("4 seconds after it was first seen green: %v", got)
	}

	// Where a session lives is looked up once, until its process changes or
	// the lookup grows old.
	if resolved[11] != 1 || resolved[21] != 1 {
		t.Errorf("lookups %v, want one each", resolved)
	}
	sessions[0].pid = 13 // its window reloaded
	targets[13] = targets[11]
	w.check(sessions, at(12*s))
	if resolved[13] != 1 || resolved[21] != 1 {
		t.Errorf("lookups after a new process %v, want one for pid 13", resolved)
	}
	w.check(sessions, at(10*s+targetTTL))
	if resolved[21] != 2 {
		t.Errorf("lookups after a minute %v, want a second one", resolved)
	}
}

func TestToCheckOnlyWhileGreenHere(t *testing.T) {
	tr := &tracker{sessions: []session{
		{id: "busy", state: stOrange},
		{id: "remote", state: stGreen, remote: "devbox"},
	}}
	if got := tr.toCheck(); got != nil {
		t.Errorf("nothing green here, but toCheck = %v", got)
	}
	tr.sessions = append(tr.sessions, session{id: "done", state: stGreen})
	got := tr.toCheck()
	if len(got) != 2 || got[0].id != "busy" || got[1].id != "done" {
		t.Errorf("toCheck = %v, want this machine's two sessions", got)
	}
}

func TestSawUpTo(t *testing.T) {
	tr := &tracker{acked: map[string]time.Time{}, sessions: []session{{id: "a", state: stGreen, since: t0, finished: true}}}
	if !tr.sawUpTo([]seenMark{{"a", t0}, {"gone", t0}}) {
		t.Fatal("sawUpTo changed nothing")
	}
	if !tr.acked["a"].Equal(t0) {
		t.Errorf("acked %v, want the turn's end", tr.acked["a"])
	}
	if _, ok := tr.acked["gone"]; ok {
		t.Error("a session that is not listed was marked")
	}
	if tr.sawUpTo([]seenMark{{"a", t0}}) {
		t.Error("marking it again changed something")
	}

	// The mark hides that turn's green, but not the next turn's.
	hooks := map[string]hookFile{"a": {state: stGreen, mtime: t0, pid: 7}}
	alive := func(int) bool { return true }
	ss, _ := buildSessions(hooks, nil, nil, nil, alive, tr.acked, at(time.Minute))
	if ss[0].state != stIdle {
		t.Errorf("seen turn shows %s", ss[0].state)
	}
	hooks["a"] = hookFile{state: stGreen, mtime: at(30 * time.Second), pid: 7}
	ss, _ = buildSessions(hooks, nil, nil, nil, alive, tr.acked, at(time.Minute))
	if ss[0].state != stGreen {
		t.Errorf("next turn shows %s", ss[0].state)
	}
}
