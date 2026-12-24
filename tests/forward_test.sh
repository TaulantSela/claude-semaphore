#!/bin/bash
# Scenario tests for forwarding: on a machine without a screen, state.sh hands
# every change to one forwarder (plugin/scripts/forward.sh), which posts the
# machine's sessions to the tray's port. On a devbox an ssh RemoteForward
# carries that port to your computer; here a stand-in tray listens on a random
# local port and keeps every report it receives.
#
# Usage: tests/forward_test.sh

set -u
cd "$(dirname "$0")/.."
SCRIPT=plugin/scripts/state.sh
W=$(mktemp -d)
export SEMAPHORE_STATE_DIR="$W/state" SEMAPHORE_FORWARD=1 SEMAPHORE_BEAT=1
mkdir -p "$SEMAPHORE_STATE_DIR" "$W/posts"
LOCK="$SEMAPHORE_STATE_DIR/.forward"
FAILS=0
STUB_PID=

forwarder() { cat "$LOCK/pid" 2>/dev/null; }
cleanup() {
  local p
  p=$(forwarder)
  [ -n "$p" ] && kill "$p" 2>/dev/null
  stop_stub
  rm -rf "$W"
}
trap cleanup EXIT

ok()   { printf '  ok    %s\n' "$1"; }
fail() { printf '  FAIL  %s\n' "$1"; FAILS=$((FAILS + 1)); }
check() { if eval "$2"; then ok "$1"; else fail "$1"; fi; }
# eventually <what> <condition>: wait up to 5 s for the condition.
eventually() {
  local i
  for i in $(seq 1 50); do
    eval "$2" && { ok "$1"; return; }
    sleep 0.1
  done
  fail "$1"
}

# The stand-in tray: answers every report with 204 and keeps it as posts/NNNN.
cat > "$W/tray.py" <<'EOF'
import http.server, os, socketserver, sys
posts, portfile = sys.argv[1], sys.argv[2]
class Tray(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if self.headers.get("X-Semaphore") != "1":
            self.send_response(403); self.end_headers(); return
        tmp = os.path.join(posts, ".tmp")
        with open(tmp, "wb") as f:
            f.write(body)
        os.rename(tmp, os.path.join(posts, "%04d" % len(os.listdir(posts))))
        self.send_response(204); self.end_headers()
    def log_message(self, *args):
        pass
# Not http.server.HTTPServer: it looks up 127.0.0.1's name when it binds, and
# on GitHub's Intel Macs this stand-in then missed stub()'s wait.
srv = socketserver.TCPServer(("127.0.0.1", 0), Tray)
with open(portfile + ".tmp", "w") as f:
    f.write(str(srv.server_address[1]))
os.rename(portfile + ".tmp", portfile)
srv.serve_forever()
EOF
# A port where something listens but no tray answers: what ssh's end of a
# RemoteForward looks like while the tray is not running. Counts connections.
cat > "$W/silent.py" <<'EOF'
import os, socket, sys
portfile, countfile = sys.argv[1], sys.argv[2]
s = socket.socket()
s.bind(("127.0.0.1", 0))
s.listen(16)
with open(portfile + ".tmp", "w") as f:
    f.write(str(s.getsockname()[1]))
os.rename(portfile + ".tmp", portfile)
held = []
while True:
    c, _ = s.accept()
    held.append(c)
    with open(countfile, "w") as f:
        f.write(str(len(held)))
EOF

stop_stub() {
  [ -n "$STUB_PID" ] || return 0
  { kill "$STUB_PID" && wait "$STUB_PID"; } 2>/dev/null
  STUB_PID=
}
# stub <script> [args]: start a stand-in and point SEMAPHORE_PORT at it.
stub() {
  stop_stub
  rm -f "$W/port"
  python3 "$W/$1" "${@:2}" &
  STUB_PID=$!
  for _ in $(seq 1 200); do [ -s "$W/port" ] && break; sleep 0.1; done
  [ -s "$W/port" ] || { echo "the stand-in $1 never wrote its port file" >&2; exit 1; }
  export SEMAPHORE_PORT
  SEMAPHORE_PORT=$(cat "$W/port")
}

# cx <event> [tool] [extra JSON]: a Codex-shaped payload, run as codex.json runs it.
S=019f-fwd-1
cx() {
  local j="{\"session_id\":\"$S\",\"turn_id\":\"turn-1\",\"cwd\":\"/home/me/hetzner\",\"hook_event_name\":\"$1\""
  [ "$1" = SessionEnd ] || j="$j,\"model\":\"gpt-6.3-astra\",\"permission_mode\":\"default\""
  [ -n "${2:-}" ] && j="$j,\"tool_name\":\"$2\""
  [ -n "${3:-}" ] && j="$j,$3"
  printf '%s}' "$j" | bash "$SCRIPT" "" codex
}

latest() { local f; f=$(ls "$W/posts" | tail -1); [ -n "$f" ] && cat "$W/posts/$f"; }
posts() { ls "$W/posts" | wc -l | tr -d ' '; }
# sent <session>: its state in the latest report, or "none".
sent() {
  local st
  st=$(latest | awk -v s="$1" '$1 == "session" { cur = $2 } $1 == "state" && cur == s { print $2 }')
  echo "${st:-none}"
}
expect_sent() { eventually "$2 → $1" "[ \"\$(sent $S)\" = $1 ]"; }
alive() { [ -n "$1" ] && kill -0 "$1" 2>/dev/null; }
free_port() { python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; }

echo "no tray listening"
export SEMAPHORE_PORT
SEMAPHORE_PORT=$(free_port)
cx SessionStart "" '"source":"startup"'
sleep 0.3
check "no forwarder starts while nothing listens on the port" '[ ! -e "$LOCK" ]'
check "the session is still written locally" '[ "$(cat "$SEMAPHORE_STATE_DIR/$S")" = idle ]'

echo "a session's life"
stub tray.py "$W/posts" "$W/port"
cx UserPromptSubmit;                                            expect_sent orange "prompt submitted"
FPID=$(forwarder)
check "a forwarder took the lock" 'alive "$FPID"'
check "the report names this machine" 'latest | grep -qx "host $HOSTNAME"'
check "and the session's agent and folder" 'latest | grep -qx "agent codex" && latest | grep -qx "cwd /home/me/hetzner"'
cx PreToolUse Bash '"tool_input":{"command":"touch ~/x"}'
cx PermissionRequest Bash '"tool_input":{"command":"touch ~/x"}'; expect_sent red    "approval dialog shown"
cx PostToolUse Bash '"tool_input":{"command":"touch ~/x"}';       expect_sent orange "approved"
cx Stop;                                                        expect_sent green  "turn finished"
check "every event reused that one forwarder" '[ "$(forwarder)" = "$FPID" ] && [ "$(pgrep -f "plugin/scripts/forward.sh" | wc -l | tr -d " ")" = 1 ]'

echo "heartbeat and housekeeping"
N=$(posts)
sleep 2.5
check "reports keep coming without events (beat 1 s)" '[ "$(posts)" -ge $((N + 2)) ]'
echo devbox > "$SEMAPHORE_STATE_DIR/.name"
eventually "the machine's name comes from .name" 'latest | grep -qx "name devbox"'
bash -c 'exit 0' &
DEAD=$!
wait "$DEAD"
printf 'orange\n' > "$SEMAPHORE_STATE_DIR/019f-dead"
printf 'pid=%s\ncwd=/home/me/old\nagent=codex\n' "$DEAD" > "$SEMAPHORE_STATE_DIR/019f-dead.meta"
eventually "a session whose process died loses its files" '[ ! -e "$SEMAPHORE_STATE_DIR/019f-dead" ] && [ ! -e "$SEMAPHORE_STATE_DIR/019f-dead.meta" ]'
check "and is not reported" '[ "$(sent 019f-dead)" = none ]'

echo "the last session ends"
cx SessionEnd "" '"reason":"other"';                            expect_sent none   "session ended"
eventually "the forwarder exits" '! alive "$FPID" && [ ! -e "$LOCK" ]'

echo "no tray answers"
: > "$W/count"
stub silent.py "$W/port" "$W/count"
export SEMAPHORE_BEAT=2
cx UserPromptSubmit
# state.sh's probe, then the forwarder's first report, which waits 3 s for an
# answer and then backs off for 4 s (two beats), deaf to changes.
eventually "a forwarder tries the port" '[ "$(cat "$W/count" 2>/dev/null)" = 2 ]'
for _ in 1 2 3 4; do cx PreToolUse Read; sleep 1; done
check "it backs off instead of trying again on every change" '[ "$(cat "$W/count")" = 2 ]'
check "and keeps running" 'alive "$(forwarder)"'
kill "$(forwarder)" 2>/dev/null
eventually "it removes its lock when stopped" '[ ! -e "$LOCK" ]'
export SEMAPHORE_BEAT=1

echo "screens"
stub tray.py "$W/posts" "$W/port"
SEMAPHORE_FORWARD=0 cx UserPromptSubmit
sleep 0.3
check "SEMAPHORE_FORWARD=0 never forwards" '[ ! -e "$LOCK" ]'
(unset SEMAPHORE_FORWARD; DISPLAY=:0 cx UserPromptSubmit)
sleep 0.3
check "a machine with a display never forwards" '[ ! -e "$LOCK" ]'
(unset SEMAPHORE_FORWARD DISPLAY WAYLAND_DISPLAY; cx UserPromptSubmit)
sleep 0.5
case $OSTYPE in
  linux*) check "Linux without a display forwards" '[ -e "$LOCK" ]' ;;
  *)      check "$OSTYPE without SEMAPHORE_FORWARD=1 never forwards" '[ ! -e "$LOCK" ]' ;;
esac

echo
[ "$FAILS" = 0 ] && echo "all passed" || { echo "$FAILS failed"; exit 1; }
