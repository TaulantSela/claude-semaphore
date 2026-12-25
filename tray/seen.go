package main

// Seen: a finished session stops showing green once you have looked at it,
// not only when you click it in the menu. While a session on this machine is
// green, the tray checks every couple of seconds:
//
//   - VS Code and its forks. The Claude Code extension logs, in the log
//     folder of the window it runs in (<user data>/logs/<run>/window<N>/
//     exthost/Anthropic.claude-code/Claude VSCode.log), when one of its tabs
//     gains focus ("webview_focused"), when it loses focus
//     ("webview_blurred"), and when a turn ends in a tab that is not in front
//     of you ("set_session_unread" with unread true). The lines do not say
//     which tab, so they speak for the whole window: a Claude tab gaining
//     focus marks every finished session of its window seen, Codex threads
//     included. A Claude session that finishes while a Claude tab of its
//     window has focus is seen too when no other Claude session runs in that
//     window, unless the extension marked the turn unread. Where several do,
//     it is not: the extension does not mark every turn that ends behind the
//     tab in front unread, so the tab in front may have been another one.
//   - Codex in VS Code and its forks. The Codex extension logs
//     "thread_stream_view_activity_changed active=true conversationId=<id>"
//     in the window's Codex.log when a thread's chat opens in its panel.
//   - Terminal and iTerm2 on macOS (seen_darwin.go): the session's terminal is
//     the frontmost app and its selected tab runs the session. The tray asks
//     the terminal only when macOS already lets it control the terminal (a
//     click on such a session asks for that), so it never brings up the
//     permission prompt itself.
//
// Both extension logs are undocumented, so whatever they do not say plainly
// leaves the light green. A session on another machine is seen only when you
// click it: the logs that would tell are on that machine.

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// A Claude session that finished while a Claude tab of its window had
	// focus counts as seen once the extension has had this long to mark the
	// turn unread, counted from when the tray first saw the turn green, not
	// from when this plugin's hook wrote green: another plugin's slow Stop
	// hook can hold the turn open after that. The extension marks it within
	// milliseconds of the turn's end; unreadEarly allows for its log's
	// clock.
	unreadWait  = 4 * time.Second
	unreadEarly = 2 * time.Second

	// The first read of an extension log starts this far from its end, and
	// so does a read that would have more than maxCatchUp to catch up on.
	firstRead  = 1 << 20
	maxCatchUp = 8 << 20

	// Where a session lives is looked up again after this long.
	targetTTL = time.Minute

	// Both extensions' logs start each line with the local time.
	logTimeLayout = "2006-01-02 15:04:05.000"
)

type eventKind uint8

const (
	evFocused eventKind = iota + 1 // a Claude tab gained focus
	evBlurred                      // a Claude tab lost focus
	evUnread                       // a turn ended in a Claude tab not in front
	evOpened                       // a Codex thread's chat opened
)

// logEvent is a line of an extension's log that tells about being seen.
type logEvent struct {
	at   time.Time
	kind eventKind
	id   string // evOpened: the thread
}

var (
	webviewMessage = []byte("] Received message from webview: ")
	codexOpenedRe  = regexp.MustCompile(`\] \[extension-app-server-manager\] thread_stream_view_activity_changed active=true conversationId=([0-9A-Za-z-]+)`)
)

// parseEvent reads one line of either extension's log. ok is false for a
// line that says nothing about being seen.
func parseEvent(line []byte) (e logEvent, ok bool) {
	if i := bytes.Index(line, webviewMessage); i >= 0 {
		msg := line[i+len(webviewMessage):]
		switch {
		case bytes.HasPrefix(msg, []byte(`{"type":"webview_blurred"}`)):
			e.kind = evBlurred
		case bytes.Contains(msg, []byte(`"request":{"type":"webview_focused"`)):
			e.kind = evFocused
		case bytes.Contains(msg, []byte(`"request":{"type":"set_session_unread"`)) &&
			bytes.Contains(msg, []byte(`"unread":true`)):
			e.kind = evUnread
		default:
			return e, false
		}
	} else if bytes.Contains(line, []byte("thread_stream_view_activity_changed active=true")) {
		m := codexOpenedRe.FindSubmatch(line)
		if m == nil {
			return e, false
		}
		e.kind, e.id = evOpened, string(m[1])
	} else {
		return e, false
	}
	if len(line) < len(logTimeLayout) {
		return logEvent{}, false
	}
	at, err := time.ParseInLocation(logTimeLayout, string(line[:len(logTimeLayout)]), time.Local)
	if err != nil {
		return logEvent{}, false // also the cut-off start of a line
	}
	e.at = at
	return e, true
}

// extLog follows one extension log.
type extLog struct {
	file   os.FileInfo // the file read last, to notice when the log rotates
	offset int64       // where the next read starts: the start of a line
	base   bool        // whether a Claude tab had focus before events[0]
	events []logEvent
	read   time.Time // the check that read it last
}

// catchUp reads the lines added to the log at path since the last call. VS
// Code appends to a log until it holds 5 MB, then renames it to
// "<name>.1.log" and starts a new file.
func (l *extLog) catchUp(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return
	}
	size := info.Size()
	if l.file != nil && (!os.SameFile(l.file, info) || size < l.offset) {
		l.offset = 0 // a new file: all of it is new
	}
	if l.file == nil || size-l.offset > maxCatchUp {
		// Starting afresh near the end, most likely mid-line: the end of a
		// line has no time, so parseEvent skips it.
		l.offset, l.base, l.events = max(0, size-firstRead), false, nil
	}
	l.file = info
	if size <= l.offset {
		return
	}
	buf := make([]byte, size-l.offset)
	n, _ := f.ReadAt(buf, l.offset)
	buf = buf[:n]
	end := bytes.LastIndexByte(buf, '\n') + 1 // a line still being written waits
	for rest := buf[:end]; len(rest) > 0; {
		line := rest
		if i := bytes.IndexByte(rest, '\n'); i >= 0 {
			line, rest = rest[:i], rest[i+1:]
		} else {
			rest = nil
		}
		if e, ok := parseEvent(bytes.TrimSuffix(line, []byte{'\r'})); ok {
			l.events = append(l.events, e)
		}
	}
	l.offset += int64(end)
}

// trim forgets the events from before keep, folding them into base.
func (l *extLog) trim(keep time.Time) {
	i := 0
	for i < len(l.events) && l.events[i].at.Before(keep) {
		i++
	}
	if i > 0 {
		l.base = focusAt(l.base, l.events[:i], keep)
		l.events = append([]logEvent(nil), l.events[i:]...)
	}
}

// focusAt says whether a Claude tab of the window had focus at t: what the
// last focus or blur at or before t left behind, starting from base.
// Switching between two Claude tabs logs a blur and a focus in the same
// millisecond, nearly always the blur first; at the same instant, the focus
// wins.
func focusAt(base bool, evs []logEvent, t time.Time) bool {
	focused := base
	var focusedAt time.Time
	for _, e := range evs {
		if e.at.After(t) {
			break
		}
		switch e.kind {
		case evFocused:
			focused, focusedAt = true, e.at
		case evBlurred:
			if !e.at.Equal(focusedAt) {
				focused = false
			}
		}
	}
	return focused
}

// focusedAfter says whether a Claude tab of the window gained focus after
// since.
func focusedAfter(evs []logEvent, since time.Time) bool {
	for _, e := range evs {
		if e.kind == evFocused && e.at.After(since) {
			return true
		}
	}
	return false
}

// watchedTheEnd says whether a Claude tab of the window had focus when a turn
// ended at since, and the extension has marked no turn unread since then: a
// turn marked unread ended behind the tab in front, and it may have been
// this one.
func watchedTheEnd(base bool, evs []logEvent, since time.Time) bool {
	if !focusAt(base, evs, since) {
		return false
	}
	from := since.Add(-unreadEarly)
	for _, e := range evs {
		if e.kind == evUnread && !e.at.Before(from) {
			return false
		}
	}
	return true
}

// threadOpened says whether the Codex extension opened thread id's chat
// after since.
func threadOpened(evs []logEvent, id string, since time.Time) bool {
	for _, e := range evs {
		if e.kind == evOpened && strings.EqualFold(e.id, id) && e.at.After(since) {
			return true
		}
	}
	return false
}

// extensionLog is the path of the log called name that an extension keeps in
// a window's log folder, or "" when the extension has no folder there. The
// folder is the extension's id as its publisher spells it, e.g.
// Anthropic.claude-code.
func extensionLog(window, extension, name string) string {
	dir := filepath.Join(window, "exthost")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() && strings.EqualFold(e.Name(), extension) {
			return filepath.Join(dir, e.Name(), name)
		}
	}
	return ""
}

// termSession is a session that runs in a terminal tab.
type termSession struct {
	id  string
	app string // the terminal app
	tty string
}

// seenMark says that a session was looked at after its turn that ended at
// since.
type seenMark struct {
	id    string
	since time.Time
}

// seenWatch keeps what the checks find out between checks.
type seenWatch struct {
	resolve func(session) target
	front   func([]termSession) []string // the ids whose tab is in front
	targets map[string]knownTarget
	logs    map[string]*extLog    // by path
	green   map[string]greenSince // when a check first saw each session green
}

type knownTarget struct {
	pid int
	at  time.Time
	t   target
}

type greenSince struct{ since, at time.Time }

func newSeenWatch() *seenWatch {
	cfg, _ := os.UserConfigDir()
	return &seenWatch{
		resolve: func(s session) target { return resolve(s, system, cfg) },
		front:   frontTabs,
		targets: map[string]knownTarget{},
		logs:    map[string]*extLog{},
		green:   map[string]greenSince{},
	}
}

// watchSeen runs the checks the tray asks for, one at a time and off its
// event loop: they read logs and may ask a terminal app.
func watchSeen(ask <-chan []session, done chan<- []seenMark) {
	w := newSeenWatch()
	for ss := range ask {
		done <- w.check(ss, time.Now())
	}
}

// check returns the green sessions among ss, the sessions on this machine,
// that have been looked at.
func (w *seenWatch) check(ss []session, now time.Time) []seenMark {
	var marks []seenMark
	var terms []termSession
	since := map[string]time.Time{}
	var green []session
	for _, s := range ss {
		if s.state != stGreen {
			continue
		}
		green = append(green, s)
		tg := w.target(s, now)
		switch {
		case tg.logs != "":
			if w.seenInWindow(s, tg.logs, ss, now) {
				marks = append(marks, seenMark{s.id, s.since})
			}
		case tg.tty != "":
			terms = append(terms, termSession{s.id, tg.app, tg.tty})
			since[s.id] = s.since
		}
	}
	if len(terms) > 0 {
		for _, id := range w.front(terms) {
			marks = append(marks, seenMark{id, since[id]})
		}
	}
	w.forget(green, now)
	return marks
}

// settled says whether the extension has had time to mark the turn of
// session s that ended at s.since unread: whether unreadWait has passed since
// a check first saw that turn green, which is after it ended.
func (w *seenWatch) settled(s session, now time.Time) bool {
	g, ok := w.green[s.id]
	if !ok || !g.since.Equal(s.since) {
		g = greenSince{s.since, now}
		w.green[s.id] = g
	}
	return now.Sub(g.at) >= unreadWait
}

func (w *seenWatch) target(s session, now time.Time) target {
	if k, ok := w.targets[s.id]; ok && k.pid == s.pid && now.Sub(k.at) < targetTTL {
		return k.t
	}
	t := w.resolve(s)
	w.targets[s.id] = knownTarget{pid: s.pid, at: now, t: t}
	return t
}

// seenInWindow says whether session s, which runs in the editor window whose
// log folder is window, has been looked at since it finished. ss are all the
// sessions on this machine.
func (w *seenWatch) seenInWindow(s session, window string, ss []session, now time.Time) bool {
	claude := w.follow(extensionLog(window, claudeExtension, "Claude VSCode.log"), now)
	if claude != nil && focusedAfter(claude.events, s.since) {
		return true // a Claude tab of the window came to the front since
	}
	if s.host == "claude-vscode" {
		settled := w.settled(s, now) // keeps count from the first check
		return claude != nil && settled && watchedTheEnd(claude.base, claude.events, s.since) &&
			w.onlyClaudeIn(window, s, ss, now)
	}
	if s.agent != agentCodex {
		return false
	}
	codex := w.follow(extensionLog(window, codexExtension, "Codex.log"), now)
	return codex != nil && threadOpened(codex.events, s.id, s.since)
}

// onlyClaudeIn says whether s is the only Claude Code session among ss that
// runs in the editor window whose log folder is window.
func (w *seenWatch) onlyClaudeIn(window string, s session, ss []session, now time.Time) bool {
	for _, o := range ss {
		if o.id != s.id && o.host == "claude-vscode" && w.target(o, now).logs == window {
			return false
		}
	}
	return true
}

// follow catches up on the log at path, once per check.
func (w *seenWatch) follow(path string, now time.Time) *extLog {
	if path == "" {
		return nil
	}
	l := w.logs[path]
	if l == nil {
		l = &extLog{}
		w.logs[path] = l
	}
	if !l.read.Equal(now) {
		l.catchUp(path)
		l.trim(now.Add(-greenFresh - time.Minute)) // older turns are not green
		l.read = now
	}
	return l
}

// forget drops the targets past their time, the logs no check needed for a
// while, and the sessions that are no longer green (ss are the green ones).
func (w *seenWatch) forget(ss []session, now time.Time) {
	for id, k := range w.targets {
		if now.Sub(k.at) >= targetTTL {
			delete(w.targets, id)
		}
	}
	listed := make(map[string]bool, len(ss))
	for _, s := range ss {
		listed[s.id] = true
	}
	for id := range w.green {
		if !listed[id] {
			delete(w.green, id)
		}
	}
	for path, l := range w.logs {
		if now.Sub(l.read) > greenFresh {
			delete(w.logs, path)
		}
	}
}
