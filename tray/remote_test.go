package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A report as plugin/scripts/forward.sh writes it.
const devboxReport = `semaphore 1
host hoyo-devbox-taulant
name hoyo-devbox-taulant
beat 15
session 01a2a4e9-df76-7eb3-817c-2b1c2adf9252
state red
age 4
agent codex
cwd /home/taulant/hetzner
session 01a2a4ed-9190-7780-913d-5612ff9c41e9
state green
age 120
agent codex
cwd /home/taulant/vercel
`

func TestParseRemoteReadsForwarderReport(t *testing.T) {
	rs, err := parseRemote(devboxReport)
	if err != nil || len(rs) != 1 {
		t.Fatalf("parseRemote = %v, %v", rs, err)
	}
	r := rs[0]
	if r.host != "hoyo-devbox-taulant" || r.beat != 15*time.Second || len(r.sessions) != 2 {
		t.Fatalf("report = %+v", r)
	}
	s := r.sessions[0]
	if s.id != "01a2a4e9-df76-7eb3-817c-2b1c2adf9252" || s.state != stRed || s.age != 4*time.Second ||
		s.agent != "codex" || s.cwd != "/home/taulant/hetzner" {
		t.Fatalf("session = %+v", s)
	}
}

func TestParseRemoteRejectsMalformedReports(t *testing.T) {
	for name, body := range map[string]string{
		"no header":       "host devbox\n",
		"newer version":   "semaphore 2\nhost devbox\n",
		"no host":         "semaphore 1\nbeat 15\n",
		"host with slash": "semaphore 1\nhost ../etc\n",
		"id with slash":   "semaphore 1\nhost devbox\nsession ../../x\nstate red\n",
		"id with dot":     "semaphore 1\nhost devbox\nsession a.pending\nstate red\n",
		"too many": "semaphore 1\nhost devbox\n" +
			strings.Repeat("session s\nstate idle\n", maxRemoteSessions+1),
	} {
		if _, err := parseRemote(body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseRemoteSkipsUnknownStatesAndKeys(t *testing.T) {
	rs, err := parseRemote("semaphore 1\r\nhost devbox\r\nfuture yes\r\nsession a\r\nstate blue\r\n" +
		"session b\r\nstate orange\r\ncolour pink\r\nage -5\r\nagent Codex!\r\n")
	if err != nil {
		t.Fatal(err)
	}
	ss := rs[0].sessions
	if len(ss) != 1 || ss[0].id != "b" || ss[0].age != 0 || ss[0].agent != "" {
		t.Fatalf("sessions = %+v, want only b, with no age or agent", ss)
	}
}

func TestBeatIsClamped(t *testing.T) {
	for in, want := range map[string]time.Duration{"0": time.Second, "15": 15 * time.Second, "99999": 5 * time.Minute} {
		rs, err := parseRemote("semaphore 1\nhost devbox\nbeat " + in + "\n")
		if err != nil || rs[0].beat != want {
			t.Errorf("beat %s = %v (%v), want %v", in, rs[0].beat, err, want)
		}
	}
}

func TestPrintableDropsControlAndBidiCharacters(t *testing.T) {
	if got := printable("ab\x1b[31mc\u202Ed\u200Be", 64); got != "ab[31mcde" {
		t.Errorf("printable = %q", got)
	}
	if got := printable("日本語のフォルダ", 3); got != "日本語" {
		t.Errorf("printable cut = %q", got)
	}
}

func put(st *remoteStore, body string, at time.Time) {
	rs, err := parseRemote(body)
	if err != nil {
		panic(err)
	}
	st.put(rs[0], at)
}

func TestMachinesAreDroppedAfterThreeMissedReports(t *testing.T) {
	st := newRemoteStore()
	put(st, devboxReport, now)
	if n := len(st.live(now.Add(45 * time.Second))); n != 1 {
		t.Fatalf("after 3 beats: %d machines, want 1", n)
	}
	if n := len(st.live(now.Add(46 * time.Second))); n != 0 {
		t.Fatalf("after 3 missed beats: %d machines, want 0", n)
	}
	put(st, devboxReport, now.Add(time.Minute))
	if n := len(st.live(now.Add(time.Minute))); n != 1 {
		t.Fatalf("reporting again: %d machines, want 1", n)
	}
}

func TestANewReportReplacesTheMachinesLast(t *testing.T) {
	st := newRemoteStore()
	put(st, devboxReport, now)
	put(st, "semaphore 1\nhost hoyo-devbox-taulant\n", now.Add(time.Second)) // last session ended
	hs := st.live(now.Add(time.Second))
	if len(hs) != 1 || len(hs[0].report.sessions) != 0 {
		t.Fatalf("hosts = %+v, want the machine with no sessions", hs)
	}
}

func TestTheOldestMachineMakesRoom(t *testing.T) {
	st := newRemoteStore()
	for i := 0; i <= maxRemoteHosts; i++ {
		put(st, fmt.Sprintf("semaphore 1\nhost m%d\n", i), now.Add(time.Duration(i)*time.Second))
	}
	hs := st.live(now.Add(10 * time.Second))
	if len(hs) != maxRemoteHosts || hs[0].report.host != "m1" {
		t.Fatalf("kept %d machines starting at %s, want %d starting at m1", len(hs), hs[0].report.host, maxRemoteHosts)
	}
}

func TestRemoteSessionsAreTaggedAndAgedByTheirOwnClock(t *testing.T) {
	st := newRemoteStore()
	put(st, devboxReport, now)
	ss := remoteSessions(st.live(now), now)
	if len(ss) != 2 {
		t.Fatalf("sessions = %+v", ss)
	}
	red, green := ss[0], ss[1]
	if red.name != "hetzner · Codex · hoyo-devbox-taulant" || red.remote != "hoyo-devbox-taulant" || red.agent != agentCodex || red.pid != 0 {
		t.Errorf("red = %+v", red)
	}
	if !green.finished || !green.since.Equal(now.Add(-120*time.Second)) {
		t.Errorf("green = %+v, want finished 2m before the report", green)
	}
	if got := sessionLine(green, now); got != "🟢  vercel · Codex · hoyo-devbox-taulant — finished 2m ago" {
		t.Errorf("row = %q", got)
	}
}

func TestRemoteLabelDefaultsToShortHostname(t *testing.T) {
	st := newRemoteStore()
	put(st, "semaphore 1\nhost box.example.com\nsession a\nstate idle\ncwd /srv/app\n", now)
	if ss := remoteSessions(st.live(now), now); ss[0].name != "app · box" {
		t.Errorf("name = %q, want app · box", ss[0].name)
	}
}

func TestRemoteSessionsJoinTheLightButNeverDuplicateLocalOnes(t *testing.T) {
	st := newRemoteStore()
	put(st, devboxReport, now)
	remote := remoteSessions(st.live(now), now)
	hooks := map[string]hookFile{
		"local": {state: stOrange, mtime: now, pid: 1},
		// The same session seen through its own files (a machine forwarding to itself).
		"01a2a4ed-9190-7780-913d-5612ff9c41e9": {state: stGreen, mtime: now.Add(-time.Minute), pid: 2, cwd: "/home/taulant/vercel"},
	}
	ss, _ := buildSessions(hooks, nil, nil, remote, allAlive, map[string]time.Time{}, now)
	if len(ss) != 3 {
		t.Fatalf("sessions = %+v, want 3", ss)
	}
	if got, n := aggregate(ss); got != stRed || n != 1 {
		t.Errorf("aggregate = %s/%d, want the remote red", got, n)
	}
	for _, s := range ss {
		if s.id == "01a2a4ed-9190-7780-913d-5612ff9c41e9" && s.remote != "" {
			t.Errorf("the local copy should win: %+v", s)
		}
	}
	// Marking a remote session seen works as for a local one.
	acked := map[string]time.Time{"01a2a4ed-9190-7780-913d-5612ff9c41e9": now}
	ss, _ = buildSessions(nil, nil, nil, remote, allAlive, acked, now)
	if s := stateOf(t, ss, "01a2a4ed-9190-7780-913d-5612ff9c41e9"); s != stIdle {
		t.Errorf("remote green after marking it seen = %s, want idle", s)
	}
}

func request(method, host, body string, header bool) *http.Request {
	r := httptest.NewRequest(method, "http://"+host+remotePath, strings.NewReader(body))
	if header {
		r.Header.Set("X-Semaphore", "1")
	}
	return r
}

func TestHandlerAcceptsOnlyWellFormedLocalReports(t *testing.T) {
	st := newRemoteStore()
	for _, c := range []struct {
		name string
		req  *http.Request
		want int
	}{
		{"report", request("POST", "127.0.0.1:47816", devboxReport, true), http.StatusNoContent},
		{"remapped port", request("POST", "127.0.0.1:47900", devboxReport, true), http.StatusNoContent},
		{"localhost", request("POST", "localhost:47816", devboxReport, true), http.StatusNoContent},
		{"browser (no header)", request("POST", "127.0.0.1:47816", devboxReport, false), http.StatusForbidden},
		{"rebound DNS name", request("POST", "evil.example:47816", devboxReport, true), http.StatusForbidden},
		{"garbage", request("POST", "127.0.0.1:47816", "hello", true), http.StatusBadRequest},
		{"two reports", request("POST", "127.0.0.1:47816", devboxReport+devboxReport, true), http.StatusBadRequest},
		{"too large", request("POST", "127.0.0.1:47816", devboxReport+strings.Repeat("x", maxRemoteBody), true), http.StatusRequestEntityTooLarge},
		{"other method", request("PUT", "127.0.0.1:47816", devboxReport, true), http.StatusMethodNotAllowed},
		{"other path", httptest.NewRequest("POST", "http://127.0.0.1:47816/", nil), http.StatusNotFound},
	} {
		w := httptest.NewRecorder()
		st.ServeHTTP(w, c.req)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
	}
	select {
	case <-st.changed:
	default:
		t.Error("an accepted report did not ask for a refresh")
	}
}

// The forwarder posts through a real socket; --status reads the reports back
// over GET, with how long ago each arrived.
func TestReportsRoundTripOverTheTraysPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	st := newRemoteStore()
	go func() { _ = serveRemote(l, st) }()

	req, _ := http.NewRequest("POST", "http://"+l.Addr().String()+remotePath, strings.NewReader(devboxReport))
	req.Header.Set("X-Semaphore", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("POST = %s", resp.Status)
	}

	hosts, err := fetchRemote(l.Addr().String())
	if err != nil || len(hosts) != 1 {
		t.Fatalf("fetchRemote = %+v, %v", hosts, err)
	}
	h := hosts[0]
	if h.label() != "hoyo-devbox-taulant" || len(h.report.sessions) != 2 || time.Since(h.received) > 5*time.Second {
		t.Fatalf("host = %+v", h)
	}
	ss := remoteSessions(hosts, time.Now())
	if ss[1].name != "vercel · Codex · hoyo-devbox-taulant" || time.Since(ss[1].since) < 119*time.Second {
		t.Fatalf("sessions = %+v", ss)
	}
}

func TestFetchRemoteFromAnOldTrayGivesUp(t *testing.T) {
	// Trays before 0.4 hold the port but never answer on it.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	start := time.Now()
	if _, err := fetchRemote(l.Addr().String()); err == nil {
		t.Fatal("an unanswered request succeeded")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("waited %v", d)
	}
}

// Where sessions show in the machine's editor windows: each window by the
// connection both editors log. Values of the wrong shape are dropped, not
// fatal, so an older or newer forwarder still gets its rows.
const devboxWindowsReport = `semaphore 1
host hoyo-devbox-taulant
name devbox
beat 15
windows 2231aaf3 fd88b6e6 2231AAF3 2231aaf 2231aaf3a
session 01a2a8e5-debd-7263-8042-21a067d55f9c
state green
age 60
agent codex
cwd /home/taulant
via panel
window 2231aaf3
session 01a289fb-55f1-7603-b612-a795b9718c08
state orange
age 5
agent codex
cwd /home/taulant/projects/azure-migration
via terminal
session 01a2a8e4-2939-7713-a638-8e739fc82353
state idle
age 9
agent codex
cwd /home/taulant
via window
window ../x
`

func TestRemoteWindowsAreReadAndPassedOn(t *testing.T) {
	rs, err := parseRemote(devboxWindowsReport)
	if err != nil {
		t.Fatal(err)
	}
	r := rs[0]
	if got := strings.Join(r.windows, " "); got != "2231aaf3 fd88b6e6" {
		t.Errorf("windows = %q, want the two well-formed ones", got)
	}
	want := []struct{ via, window string }{{viaPanel, "2231aaf3"}, {viaTerminal, ""}, {"", ""}}
	for i, w := range want {
		if s := r.sessions[i]; s.via != w.via || s.window != w.window {
			t.Errorf("session %d: via %q window %q, want %q %q", i, s.via, s.window, w.via, w.window)
		}
	}

	// --status reads them back from the tray's GET answer.
	st := newRemoteStore()
	st.put(r, now)
	back, err := parseRemote(st.dump(now))
	if err != nil || len(back) != 1 {
		t.Fatalf("dump does not parse: %v %v", back, err)
	}
	if strings.Join(back[0].windows, " ") != "2231aaf3 fd88b6e6" || back[0].sessions[0].via != viaPanel ||
		back[0].sessions[0].window != "2231aaf3" || back[0].sessions[1].via != viaTerminal {
		t.Errorf("round trip = %+v", back[0])
	}

	ss := remoteSessions(st.live(now), now)
	if ss[0].via != viaPanel || ss[0].window != "2231aaf3" || strings.Join(ss[1].windows, " ") != "2231aaf3 fd88b6e6" {
		t.Errorf("menu sessions = %+v", ss)
	}
}

func TestRemoteWindowsAreCapped(t *testing.T) {
	body := "semaphore 1\nhost devbox\nwindows" + strings.Repeat(" 2231aaf3", maxRemoteWindows+5) + "\n"
	rs, err := parseRemote(body)
	if err != nil || len(rs[0].windows) != maxRemoteWindows {
		t.Fatalf("windows = %d, %v; want %d", len(rs[0].windows), err, maxRemoteWindows)
	}
}
