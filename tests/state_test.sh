#!/bin/bash
# Scenario tests for plugin/scripts/state.sh. Feeds hook payloads shaped like
# Claude Code's (top-level fields first, then tool_input/tool_response) and
# Codex's, and checks the state file after each step.
#
# Usage: tests/state_test.sh

set -u
cd "$(dirname "$0")/.."
SCRIPT=plugin/scripts/state.sh
export SEMAPHORE_STATE_DIR
SEMAPHORE_STATE_DIR=$(mktemp -d)
trap 'rm -rf "$SEMAPHORE_STATE_DIR"' EXIT
# A CI runner has no screen; forwarding has its own tests (forward_test.sh).
export SEMAPHORE_FORWARD=0

S=sess-1
FAILS=0

# ev <event> [tool] [extra JSON fields placed after tool_name] [agent] [mode]
ev() {
  local event=$1 tool=${2:-} extra=${3:-} agent=${4:-} mode=${5:-default} j
  j="{\"session_id\":\"$S\",\"transcript_path\":\"/t/$S.jsonl\",\"cwd\":\"/p/bookslot\",\"permission_mode\":\"$mode\""
  [ -n "$agent" ] && j="$j,\"agent_id\":\"$agent\",\"agent_type\":\"general-purpose\""
  j="$j,\"hook_event_name\":\"$event\""
  [ -n "$tool" ] && j="$j,\"tool_name\":\"$tool\""
  [ -n "$extra" ] && j="$j,$extra"
  j="$j}"
  printf '%s' "$j" | bash "$SCRIPT"
}

expect() {
  local want=$1 what=$2 got
  got=$(cat "$SEMAPHORE_STATE_DIR/$S" 2>/dev/null || echo "<none>")
  if [ "$got" = "$want" ]; then
    printf '  ok    %-62s %s\n' "$what" "$got"
  else
    printf '  FAIL  %-62s got %s, want %s\n' "$what" "$got" "$want"
    FAILS=$((FAILS + 1))
  fi
}

TI='"tool_input":{"command":"npm test"},"tool_use_id":"toolu_1"'

echo "lifecycle"
ev SessionStart "" '"source":"startup"';            expect idle   "new tab is idle, not working"
[ -f "$SEMAPHORE_STATE_DIR/$S.meta" ] && grep -q '^cwd=/p/bookslot$' "$SEMAPHORE_STATE_DIR/$S.meta" &&
  echo "  ok    meta sidecar records cwd" || { echo "  FAIL  meta sidecar"; FAILS=$((FAILS + 1)); }
ev UserPromptSubmit;                                  expect orange "prompt submitted"
ev SessionStart "" '"source":"compact"';            expect orange "auto-compact mid-turn stays working"
ev Stop;                                              expect green  "turn finished"
ev Notification "" '"message":"Claude is waiting for your input","notification_type":"idle_prompt"'
                                                      expect green  "idle reminder does not downgrade green"
ev UserPromptSubmit; ev StopFailure "" '"error":"rate_limit"'
                                                      expect green  "API error ended the turn"

echo "permission dialogs"
ev UserPromptSubmit
ev PreToolUse Bash "$TI"
ev PermissionRequest Bash "$TI";                      expect red    "dialog shown"
ev PostToolUse Read '"tool_input":{"file_path":"/a"},"tool_response":"x"'
                                                      expect red    "parallel tool finishing keeps red"
ev PostToolUse Bash "$TI,\"tool_response\":{\"stdout\":\"ok\"}"
                                                      expect orange "approved tool completed"
ev PreToolUse Bash "$TI"; ev PermissionRequest Bash "$TI"
ev PostToolUseFailure Bash "$TI,\"error\":\"exit 1\",\"is_interrupt\":false"
                                                      expect orange "approved tool failed"
ev PreToolUse Bash "$TI"; ev PermissionRequest Bash "$TI"
ev UserPromptSubmit;                                  expect orange "denied (no hook fires): next prompt clears red"
ev PreToolUse Bash "$TI"; ev PermissionRequest Bash "$TI"
ev PostToolUseFailure Bash "$TI,\"error\":\"interrupted\",\"is_interrupt\":true"
                                                      expect idle   "Esc while the tool ran"
ev UserPromptSubmit; ev PermissionRequest Bash "$TI" "" auto
                                                      expect orange "auto mode: PermissionRequest ignored"

echo "subagents"
ev UserPromptSubmit
ev PermissionRequest Bash "$TI";                      expect red    "main agent asks"
ev PreToolUse Read '"tool_input":{"file_path":"/a"}' agent-7
                                                      expect red    "subagent working does not clear main's dialog"
ev PostToolUse Read '"tool_input":{"file_path":"/a"},"tool_response":"x"' agent-7
                                                      expect red    "subagent tool finishing does not clear it"
ev PreToolUse Edit '"tool_input":{"file_path":"/a"}'; expect orange "main agent unblocked"
ev PermissionRequest Bash "$TI" agent-7;              expect red    "subagent asks"
ev PreToolUse Read '"tool_input":{"file_path":"/a"}' agent-8
                                                      expect red    "sibling subagent does not clear it"
ev PreToolUse Read '"tool_input":{"file_path":"/b"}' agent-7
                                                      expect orange "asking subagent unblocked"
ev PreToolUse AskUserQuestion '"tool_input":{"questions":[]}'
                                                      expect red    "question dialog"
ev PreToolUse Read '"tool_input":{"file_path":"/a"}' agent-7
                                                      expect red    "subagent does not clear main's question"
ev PostToolUse AskUserQuestion '"tool_input":{"questions":[]},"tool_response":{}'
                                                      expect orange "question answered"
ev Stop
ev PreToolUse Bash "$TI" agent-bg;                    expect green  "background agent after Stop keeps green"
ev PreToolUse Bash "$TI";                             expect orange "main resumes work"

echo "robustness"
ev Stop
ev PreToolUse mcp__tasks__get '"tool_input":{"agent_id":"other","session_id":"evil"}' agent-bg
                                                      expect green  "nested agent_id/session_id ignored"
[ ! -e "$SEMAPHORE_STATE_DIR/evil" ] && echo "  ok    no file for a nested session_id" ||
  { echo "  FAIL  wrote a file for a nested session_id"; FAILS=$((FAILS + 1)); }
printf '%s' '{"hook_event_name":"PreToolUse","tool_name":"Bash"}' | bash "$SCRIPT"
[ ! -e "$SEMAPHORE_STATE_DIR/unknown" ] && echo "  ok    payload without session_id writes nothing" ||
  { echo "  FAIL  wrote unknown"; FAILS=$((FAILS + 1)); }
ls "$SEMAPHORE_STATE_DIR" | grep -E '\.[0-9]+$' >/dev/null &&
  { echo "  FAIL  temp files left behind"; FAILS=$((FAILS + 1)); } || echo "  ok    no temp files left behind"

BIG=$(python3 -c 'print("x\\\" y " * 100000)')
start=$(python3 -c 'import time; print(time.time())')
for _ in 1 2 3 4 5; do
  ev PostToolUse Bash "\"tool_input\":{\"command\":\"cat big\"},\"tool_response\":{\"stdout\":\"$BIG\"}"
done
python3 -c "import time; print('  info  600 KB PostToolUse: %.0f ms avg' % ((time.time() - $start) * 200))"
expect orange "large payload parsed"

ev SessionEnd
[ -z "$(ls "$SEMAPHORE_STATE_DIR")" ] && echo "  ok    SessionEnd removes every file" ||
  { echo "  FAIL  left: $(ls "$SEMAPHORE_STATE_DIR")"; FAILS=$((FAILS + 1)); }

# cx <event> <hint> [tool] [extra JSON fields after tool_name]: a payload in
# the shape Codex 0.180 sends (turn_id on turn events, model and
# permission_mode before tool_name, nothing but reason on SessionEnd), run the
# way hooks/codex.json runs it.
cx() {
  local event=$1 hint=$2 tool=${3:-} extra=${4:-} j
  j="{\"session_id\":\"$S\""
  case $event in SessionStart|SessionEnd) ;; *) j="$j,\"turn_id\":\"turn-1\"" ;; esac
  j="$j,\"transcript_path\":\"/h/.codex/sessions/rollout-$S.jsonl\",\"cwd\":\"/h/watchcrop\",\"hook_event_name\":\"$event\""
  [ "$event" = SessionEnd ] || j="$j,\"model\":\"gpt-6.3-astra\",\"permission_mode\":\"default\""
  [ -n "$tool" ] && j="$j,\"tool_name\":\"$tool\""
  [ -n "$extra" ] && j="$j,$extra"
  j="$j}"
  printf '%s' "$j" | bash "$SCRIPT" "$hint" codex
}

echo "codex"
S=019f-codex-1
CMD='"tool_input":{"command":"touch ~/notes.txt","description":"Allow touch to create or update ~/notes.txt outside the writable workspace?","sandbox_permissions":"require_escalated"}'
Q='"tool_input":{"questions":[{"title":"Which colour?","options":["Red","Green","Blue"]}]}'
cx SessionStart start "" '"source":"startup"';         expect idle   "first prompt opens the session"
grep -qx 'agent=codex' "$SEMAPHORE_STATE_DIR/$S.meta" && echo "  ok    meta sidecar records agent=codex" ||
  { echo "  FAIL  meta sidecar lacks agent=codex"; FAILS=$((FAILS + 1)); }
cx UserPromptSubmit working "" '"prompt":"Say hi"';   expect orange "prompt submitted"
cx Stop done "" '"stop_hook_active":false,"last_assistant_message":"Hey there!"'
                                                      expect green  "turn finished"
cx UserPromptSubmit working
cx PreToolUse pre Bash "$CMD,\"tool_use_id\":\"call_1\""
                                                      expect orange "command starting"
cx PermissionRequest permreq Bash "$CMD";             expect red    "approval dialog shown"
cx PostToolUse post Bash "$CMD,\"tool_response\":\"\",\"tool_use_id\":\"call_1\""
                                                      expect orange "approved: the command ran"
cx Stop done;                                         expect green  "turn finished"
cx UserPromptSubmit working; cx PreToolUse pre Bash "$CMD"; cx PermissionRequest permreq Bash "$CMD"
cx Interrupt interrupt;                               expect idle   "declined with Esc"
[ ! -e "$SEMAPHORE_STATE_DIR/$S.pending" ] && echo "  ok    no dialog left open" ||
  { echo "  FAIL  dialog left in the ledger"; FAILS=$((FAILS + 1)); }
cx UserPromptSubmit working; cx PreToolUse pre Bash '"tool_input":{"command":"sleep 30"}'
cx Interrupt interrupt;                               expect idle   "Esc while a command ran"
cx UserPromptSubmit working
cx PreToolUse pre request_user_input_async "$Q"
cx PostToolUse post request_user_input_async "$Q,\"tool_response\":\"\""
                                                      expect orange "plan-mode question posted"
cx Stop done "" '"stop_hook_active":false,"last_assistant_message":"I will wait for your choice."'
                                                      expect red    "turn ended waiting for the answer"
cx UserPromptSubmit working "" '"prompt":"Green"';    expect orange "answer submitted"
cx Stop done;                                         expect green  "the next turn ends green again"
cx UserPromptSubmit working
cx PreToolUse pre request_user_input "$Q";            expect red    "blocking question"
cx PostToolUse post request_user_input "$Q,\"tool_response\":\"Green\""
                                                      expect orange "blocking question answered"
cx PreToolUse pre request_user_input_async "$Q"
cx Interrupt interrupt;                               expect idle   "Esc drops the unanswered question"
cx UserPromptSubmit working; cx Stop done;            expect green  "so the next turn ends green"
cx SessionEnd end "" '"reason":"other"'
[ -z "$(ls "$SEMAPHORE_STATE_DIR")" ] && echo "  ok    SessionEnd removes every file" ||
  { echo "  FAIL  left: $(ls "$SEMAPHORE_STATE_DIR")"; FAILS=$((FAILS + 1)); }

echo "host process"
# Run the hook under a process named codex, as Codex runs it.
FAKE=$(mktemp -d)
ln -s "$(command -v bash)" "$FAKE/codex"
S=019f-codex-2
"$FAKE/codex" -c 'printf %s "$1" | bash "$2" start codex; echo $$ > "$3"' _ \
  "{\"session_id\":\"$S\",\"cwd\":\"/h/x\",\"hook_event_name\":\"SessionStart\",\"source\":\"startup\"}" \
  "$SCRIPT" "$FAKE/pid"
got=$(sed -n 's/^pid=//p' "$SEMAPHORE_STATE_DIR/$S.meta")
if [ -n "$got" ] && [ "$got" = "$(cat "$FAKE/pid")" ]; then
  echo "  ok    the codex process owns the session"
else
  echo "  FAIL  pid=$got, want $(cat "$FAKE/pid")"; FAILS=$((FAILS + 1))
fi
rm -rf "$FAKE" "$SEMAPHORE_STATE_DIR/$S" "$SEMAPHORE_STATE_DIR/$S.meta"

echo "codex chats run by the background app server"
# Codex can run a CLI's chats in its background app server, so the hook runs
# under that. The session belongs to the CLI on a terminal in the chat's
# folder, when exactly one is there.
FAKE=$(mktemp -d)
ln -s "$(command -v bash)" "$FAKE/codex"
mkdir -p "$FAKE/proj" "$FAKE/other"
PROJ=$(cd "$FAKE/proj" && pwd -P)
CLIS=
# cli DIR: starts a codex CLI on a terminal of its own in DIR; sets LAST.
cli() {
  local f i=0
  f=$(mktemp "$FAKE/cli.XXXXXX")
  python3 -c '
import os, sys
pid, fd = os.forkpty()
if pid == 0:
    os.chdir(sys.argv[1])
    os.execv(sys.argv[2], sys.argv[2:])
print(pid, flush=True)
os.waitpid(pid, 0)
' "$1" "$FAKE/codex" -c 'sleep 120; :' > "$f" &
  while [ ! -s "$f" ] && [ "$i" -lt 100 ]; do sleep 0.1; i=$((i + 1)); done
  LAST=$(cat "$f")
  CLIS="$CLIS $LAST"
}
# under ARGS...: SessionStart of a new session in $PROJ, run under an app
# server started with ARGS; sets GOT (the session's pid) and SERVER.
N=0
under() {
  N=$((N + 1))
  S=019f-daemon-$N
  P="{\"session_id\":\"$S\",\"cwd\":\"$PROJ\",\"hook_event_name\":\"SessionStart\",\"source\":\"startup\"}" \
    H=$SCRIPT F=$FAKE/server "$FAKE/codex" -c 'printf %s "$P" | bash "$H" start codex; echo $$ > "$F"; :' "$@"
  GOT=$(sed -n 's/^pid=//p' "$SEMAPHORE_STATE_DIR/$S.meta")
  SERVER=$(cat "$FAKE/server")
  rm -f "$SEMAPHORE_STATE_DIR/$S" "$SEMAPHORE_STATE_DIR/$S.meta"
}
check_pid() { # check_pid WANT WHAT
  if [ -n "$GOT" ] && [ "$GOT" = "$1" ]; then
    printf '  ok    %s\n' "$2"
  else
    printf '  FAIL  %s: pid=%s, want %s\n' "$2" "$GOT" "$1"; FAILS=$((FAILS + 1))
  fi
}
DAEMON="app-server --listen unix:// --analytics-default-enabled --managed-daemon"
cli "$FAKE/proj"; MINE=$LAST
cli "$FAKE/other"
under $DAEMON;                                        check_pid "$MINE"   "the chat's CLI owns it, not the app server"
cli "$FAKE/proj"
under $DAEMON;                                        check_pid "$SERVER" "two CLIs in its folder: the app server keeps it"
# The app server of Codex's VS Code extension serves one window's chats.
under app-server --analytics-default-enabled;         check_pid "$SERVER" "an editor's own app server keeps its chats"
for p in $CLIS; do kill "$p" 2>/dev/null; done
wait 2>/dev/null
under $DAEMON;                                        check_pid "$SERVER" "no CLI there: the app server keeps it"
rm -rf "$FAKE"

echo "hook files"
python3 - <<'PY' || FAILS=$((FAILS + 1))
import json, sys
load = lambda p: json.load(open(p))
claude = load("plugin/hooks/hooks.json")["hooks"]
codex = load("plugin/hooks/codex.json")["hooks"]
ok = True
def check(cond, what):
    global ok
    print("  %-4s  %s" % ("ok" if cond else "FAIL", what))
    ok = ok and cond
# An older Claude Code skips ALL of a plugin's hooks when hooks.json names an
# event it does not know, so Codex-only events stay in codex.json.
check("Interrupt" not in claude, "hooks.json names no Codex-only event")
cmds = [h["command"] for groups in codex.values() for g in groups for h in g["hooks"]]
check(all(c.endswith(" codex") for c in cmds if "state.sh" in c), "every codex.json state.sh hook says codex")
check(load("plugin/.codex-plugin/plugin.json").get("hooks") == "./hooks/codex.json",
      "Codex manifest points at hooks/codex.json")
# Codex files its copy of the plugin under this version: it must move with
# each release, like the Claude manifest's.
check(load("plugin/.claude-plugin/plugin.json")["version"] == load("plugin/.codex-plugin/plugin.json")["version"],
      "Claude and Codex manifests carry the same version")
sys.exit(0 if ok else 1)
PY

echo
[ "$FAILS" = 0 ] && echo "all passed" || { echo "$FAILS failed"; exit 1; }
