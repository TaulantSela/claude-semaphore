package main

// Sessions on other machines. A machine without a screen, such as a devbox you
// reach over ssh, runs no tray. The plugin's forwarder there
// (plugin/scripts/forward.sh) posts its sessions to this tray's port, which an
// ssh RemoteForward carries to it, whenever one changes and every few seconds
// regardless. They are listed beside this machine's sessions, tagged with the
// machine's name, and dropped once the machine misses three reports in a row:
// the ssh connection closed, or one side went to sleep.
//
// A report is text, one "key value" per line:
//
//	semaphore 1
//	host <hostname>      which machine; its next report replaces this one
//	name <label>         what the menu calls it (default: hostname up to the first dot)
//	beat <seconds>       how often it reports at the least
//	windows <conn>...    the editor windows connected to it (see below)
//	session <id>         starts a session, followed by its fields:
//	state <red|orange|green|idle>
//	age <seconds>        how long it has been in that state, by the machine's own clock
//	agent <claude|codex>
//	cwd <project folder, JSON-escaped as in the .meta file>
//	via <panel|terminal> where it shows in an editor window: the agent's panel,
//	                     or the window's integrated terminal
//	window <conn>        that window, when known
//
// An editor window that works on the far machine (VS Code's Remote-SSH, for
// one) is named by its connection: the first 8 hex digits of the id that the
// editor's server there and the editor here both log. jump.go finds the
// window here that logged it.
//
// Unknown keys are ignored, so either side can grow fields. A GET returns the
// reports the tray holds, in the same format plus "last <seconds since it
// arrived>", for --status.
//
// Anything running on the far machine can reach the forwarded port, so a
// report can do little more than add rows: it is size-capped and validated,
// and the tray never opens or runs anything a report names. Clicking a row
// opens at most a link the tray builds itself, for a window an editor here
// logged: the session's id goes in only when it has the shape of one.
// Browsers cannot post a report, since they cannot set the X-Semaphore header
// without a CORS preflight that this server never approves, and a rebound DNS
// name fails the Host check.

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	remotePath        = "/v1/remote"
	maxRemoteBody     = 64 << 10
	maxRemoteHosts    = 8
	maxRemoteSessions = 50
	maxRemoteWindows  = 16
	defaultBeat       = 15 * time.Second
	missedBeats       = 3
)

// Where a session shows in an editor window.
const (
	viaPanel    = "panel"    // the agent's own panel (Claude Code, Codex)
	viaTerminal = "terminal" // the window's integrated terminal
)

type remoteSession struct {
	id, state, agent string
	cwd              string // as reported: JSON-escaped
	age              time.Duration
	via              string // viaPanel or viaTerminal, when it shows in an editor window
	window           string // that window's connection, when known
}

type remoteReport struct {
	host, name string
	beat       time.Duration
	last       time.Duration // in a GET answer: how long ago the tray received it
	windows    []string      // connections of the editor windows connected to it
	sessions   []remoteSession
}

var (
	remoteHostRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,252}$`)
	remoteIDRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	remoteAgentRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	remoteConnRe  = regexp.MustCompile(`^[0-9a-f]{8}$`)
)

// parseRemote reads one report (a POST body) or several (a GET answer).
// Sessions in a state it does not know are left out; anything malformed
// rejects the whole body.
func parseRemote(body string) ([]remoteReport, error) {
	var out []remoteReport
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimRight(raw, "\r")
		if line == "" {
			continue
		}
		key, val, _ := strings.Cut(line, " ")
		if key == "semaphore" {
			if val != "1" {
				return nil, fmt.Errorf("unsupported report version %q", val)
			}
			out = append(out, remoteReport{beat: defaultBeat})
			continue
		}
		if len(out) == 0 {
			return nil, errors.New("not a semaphore report")
		}
		r := &out[len(out)-1]
		var s *remoteSession
		if n := len(r.sessions); n > 0 {
			s = &r.sessions[n-1]
		}
		switch key {
		case "host":
			r.host = val
		case "name":
			r.name = printable(val, 64)
		case "beat":
			if n, err := strconv.Atoi(val); err == nil {
				r.beat = min(max(time.Duration(n)*time.Second, time.Second), 5*time.Minute)
			}
		case "last":
			if n, err := strconv.Atoi(val); err == nil && n >= 0 {
				r.last = time.Duration(n) * time.Second
			}
		case "windows":
			r.windows = nil
			for _, c := range strings.Fields(val) {
				if remoteConnRe.MatchString(c) && len(r.windows) < maxRemoteWindows {
					r.windows = append(r.windows, c)
				}
			}
		case "session":
			if !remoteIDRe.MatchString(val) {
				return nil, fmt.Errorf("bad session id %q", val)
			}
			if len(r.sessions) >= maxRemoteSessions {
				return nil, errors.New("too many sessions")
			}
			r.sessions = append(r.sessions, remoteSession{id: val})
		case "state":
			if s != nil {
				s.state = val
			}
		case "age":
			if n, err := strconv.Atoi(val); s != nil && err == nil && n >= 0 && n < 10*365*24*3600 {
				s.age = time.Duration(n) * time.Second
			}
		case "agent":
			if s != nil && remoteAgentRe.MatchString(val) {
				s.agent = val
			}
		case "cwd":
			if s != nil && len(val) <= 4096 {
				s.cwd = val
			}
		case "via":
			if s != nil && (val == viaPanel || val == viaTerminal) {
				s.via = val
			}
		case "window":
			if s != nil && remoteConnRe.MatchString(val) {
				s.window = val
			}
		}
	}
	for i := range out {
		r := &out[i]
		if !remoteHostRe.MatchString(r.host) {
			return nil, fmt.Errorf("bad host %q", r.host)
		}
		kept := r.sessions[:0]
		for _, s := range r.sessions {
			switch s.state {
			case stRed, stOrange, stGreen, stIdle:
				kept = append(kept, s)
			}
		}
		r.sessions = kept
	}
	return out, nil
}

// printable drops control and formatting characters (which could garble or
// reorder a menu row) and cuts s to at most n characters.
func printable(s string, n int) string {
	var b strings.Builder
	for _, r := range s {
		if n == 0 {
			break
		}
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(r)
		n--
	}
	return b.String()
}

// remoteHost is a machine's latest report and when it arrived.
type remoteHost struct {
	report   remoteReport
	received time.Time
}

func (h remoteHost) label() string {
	if h.report.name != "" {
		return h.report.name
	}
	l, _, _ := strings.Cut(h.report.host, ".")
	return l
}

// remoteStore holds the latest report of every machine that reports here.
type remoteStore struct {
	mu      sync.Mutex
	hosts   map[string]remoteHost
	changed chan struct{} // a report arrived
}

func newRemoteStore() *remoteStore {
	return &remoteStore{hosts: map[string]remoteHost{}, changed: make(chan struct{}, 1)}
}

func (st *remoteStore) put(r remoteReport, now time.Time) {
	st.mu.Lock()
	if _, known := st.hosts[r.host]; !known && len(st.hosts) >= maxRemoteHosts {
		oldest := ""
		for k, h := range st.hosts {
			if oldest == "" || h.received.Before(st.hosts[oldest].received) {
				oldest = k
			}
		}
		delete(st.hosts, oldest)
	}
	st.hosts[r.host] = remoteHost{report: r, received: now}
	st.mu.Unlock()
	select {
	case st.changed <- struct{}{}:
	default: // a refresh is already due
	}
}

// live returns the machines that still report, sorted by host, and forgets
// the ones that missed three reports.
func (st *remoteStore) live(now time.Time) []remoteHost {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []remoteHost
	for k, h := range st.hosts {
		if now.Sub(h.received) > missedBeats*h.report.beat {
			delete(st.hosts, k)
			continue
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].report.host < out[j].report.host })
	return out
}

// dump writes the live reports in the wire format, each with its "last".
func (st *remoteStore) dump(now time.Time) string {
	var b strings.Builder
	for _, h := range st.live(now) {
		r := h.report
		fmt.Fprintf(&b, "semaphore 1\nhost %s\nname %s\nbeat %d\nlast %d\n",
			r.host, r.name, int(r.beat/time.Second), int(now.Sub(h.received)/time.Second))
		if len(r.windows) > 0 {
			fmt.Fprintf(&b, "windows %s\n", strings.Join(r.windows, " "))
		}
		for _, s := range r.sessions {
			fmt.Fprintf(&b, "session %s\nstate %s\nage %d\nagent %s\ncwd %s\n",
				s.id, s.state, int(s.age/time.Second), s.agent, s.cwd)
			if s.via != "" {
				fmt.Fprintf(&b, "via %s\n", s.via)
			}
			if s.window != "" {
				fmt.Fprintf(&b, "window %s\n", s.window)
			}
		}
	}
	return b.String()
}

// remoteSessions turns the machines' reports into menu sessions, each named
// after its project folder and tagged with its machine.
func remoteSessions(hosts []remoteHost, now time.Time) []session {
	var ss []session
	for _, h := range hosts {
		label := h.label()
		for _, r := range h.report.sessions {
			agent := ""
			if r.agent == agentCodex {
				agent = agentCodex
			}
			s := session{
				id:      r.id,
				name:    rowName(printable(displayName("", unescapeJSON(r.cwd), "", r.id), 64), agent, label),
				state:   r.state,
				since:   h.received.Add(-r.age),
				remote:  label,
				agent:   agent,
				via:     r.via,
				window:  r.window,
				windows: h.report.windows,
			}
			switch r.state {
			case stOrange:
				s.breathe = now.Sub(s.since) < activeWindow
			case stGreen:
				s.finished = true
			}
			ss = append(ss, s)
		}
	}
	return ss
}

func (st *remoteStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != remotePath {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("X-Semaphore") != "1" || !loopbackHost(r.Host) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodPost:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRemoteBody))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(w, "report too large", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "unreadable report", http.StatusBadRequest)
			}
			return
		}
		reports, err := parseRemote(string(body))
		if err != nil || len(reports) != 1 {
			http.Error(w, "bad report", http.StatusBadRequest)
			return
		}
		st.put(reports[0], time.Now())
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, st.dump(time.Now()))
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// loopbackHost reports whether a Host header names this machine's loopback
// interface; any other name means a browser was steered here by DNS.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// serveRemote answers reports on l, the tray's single-instance port.
func serveRemote(l net.Listener, st *remoteStore) error {
	srv := &http.Server{
		Handler:           st,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       5 * time.Second,
		MaxHeaderBytes:    8 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	return srv.Serve(l)
}

// fetchRemote asks the tray listening on addr which machines report to it.
func fetchRemote(addr string) ([]remoteHost, error) {
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+remotePath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Semaphore", "1")
	c := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tray answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteHosts*maxRemoteBody))
	if err != nil {
		return nil, err
	}
	reports, err := parseRemote(string(body))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	hosts := make([]remoteHost, 0, len(reports))
	for _, r := range reports {
		hosts = append(hosts, remoteHost{report: r, received: now.Add(-r.last)})
	}
	return hosts, nil
}
