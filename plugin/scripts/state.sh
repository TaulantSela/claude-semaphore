#!/bin/bash
# claude-semaphore state hook — writes per-session traffic-light state files
# consumed by the claude-semaphore tray app.
#
# Usage: state.sh <action-hint> [claude|codex]
# Claude Code (hooks/hooks.json) and Codex (hooks/codex.json) deliver the hook
# event JSON on stdin. The event name embedded in the JSON (hook_event_name)
# takes precedence over the argv hint, so behavior updates apply even to
# sessions that captured an older hooks file. The second argument says which
# agent runs the hook; hooks.json leaves it out, meaning Claude Code.
#
# Files, in $SEMAPHORE_STATE_DIR (default ~/.claude/semaphore):
#   <session_id>          one word: red | orange | green | idle
#   <session_id>.meta     pid=<agent pid>, cwd=<project dir>, agent=<claude|codex>;
#                         lets the tray drop sessions whose process died
#                         without SessionEnd
#   <session_id>.pending  open permission dialogs, one "<agent_id> <tool>" per
#                         line ("main" for the main conversation)
#   <session_id>.asked    Codex asked a question this turn; your next prompt
#                         answers it
#   .forward/             on a machine without a screen: forward.sh, which
#                         sends these files to the tray on the computer you
#                         connect from over ssh
#
# The tray prefers Claude Code's own session registry (~/.claude/sessions)
# where the host writes one; these files are the fallback and the only record
# of "this turn finished" (green). Codex sessions have only these files.
#
# Runs on macOS, Linux, and Windows (Git Bash, which Claude Code requires
# there anyway). Deliberately avoids jq, and keeps forks to a minimum because
# the agent waits for this hook on every tool call.

# Byte-wise matching is all we need, and bash's string operations on a large
# payload are ~5x faster in the C locale than in a UTF-8 one.
export LC_ALL=C

STATE_DIR="${SEMAPHORE_STATE_DIR:-$HOME/.claude/semaphore}"
[ -d "$STATE_DIR" ] || mkdir -p "$STATE_DIR"

HINT=${1:-}
case ${2:-} in
  codex) KIND=codex ;;
  *)     KIND=claude ;;
esac

INPUT=$(cat 2>/dev/null)

# Read the fields we need from the part of the payload BEFORE tool_input.
# Claude Code emits the top-level fields (session_id, cwd,
# permission_mode, agent_id, hook_event_name, tool_name, source, ...) first,
# so cutting there keeps nested keys — an MCP tool's own "session_id" or
# "agent_id" argument, say — from being mistaken for ours, and keeps the scan
# small however large the tool output is. Keys inside JSON string values are
# escaped (\"key\") and never match.
HEAD=${INPUT%%\"tool_input\"*}
SESSION= EVENT= TOOL= MODE= NTYPE= AGENT= SRC= CWD= MSG=
while IFS= read -r kv; do
  k=${kv#\"}; k=${k%%\"*}
  v=${kv#*:}; v=${v#*\"}; v=${v%\"}
  case $k in
    session_id)        [ -n "$SESSION" ] || SESSION=$v ;;
    hook_event_name)   [ -n "$EVENT" ]   || EVENT=$v ;;
    tool_name)         [ -n "$TOOL" ]    || TOOL=$v ;;
    permission_mode)   [ -n "$MODE" ]    || MODE=$v ;;
    notification_type) [ -n "$NTYPE" ]   || NTYPE=$v ;;
    agent_id)          [ -n "$AGENT" ]   || AGENT=$v ;;
    source)            [ -n "$SRC" ]     || SRC=$v ;;
    cwd)               [ -n "$CWD" ]     || CWD=$v ;;
    message)           [ -n "$MSG" ]     || MSG=$v ;;
  esac
done <<EOF
$(printf '%s' "$HEAD" | grep -oE '"(session_id|hook_event_name|tool_name|permission_mode|notification_type|agent_id|source|cwd|message)"[[:space:]]*:[[:space:]]*"[^"]*"')
EOF

# Nothing to attribute the event to. (Older versions wrote these to a shared
# "unknown" file, which then never went away.)
[ -n "$SESSION" ] || exit 0

FILE="$STATE_DIR/$SESSION"
PEND="$FILE.pending"
META="$FILE.meta"
ASKED="$FILE.asked"
# Subagents report their own agent_id; the main conversation has none.
AG=${AGENT:-main}
CUR=
[ -f "$FILE" ] && { read -r CUR < "$FILE"; } 2>/dev/null

# Write via a temp file + rename so the tray never reads a half-written file.
put() { printf '%s\n' "$2" > "$1.$$" && mv -f "$1.$$" "$1"; }
set_state() { put "$FILE" "$1"; CUR=$1; }

# The agent process that ran this hook: the nearest ancestor that is claude,
# the native installer's versioned binary (…/versions/2.1.204), node/bun (npm
# build), or codex (the CLI, or the app server behind Codex's VS Code
# extension). Usually that is $PPID itself, or its parent when the hook runs
# under a `sh -c` wrapper; looking no further than that keeps a session
# launched from inside another one from claiming the outer process.
# (CLAUDE_PID is no help: hooks only inherit it from whatever started claude.)
# Skipped on Windows, where Git Bash cannot see native parent processes; the
# tray then relies on the registry and a 12-hour staleness rule.
host_pid() {
  case "$OSTYPE" in msys*|cygwin*|win*) return ;; esac
  local p=$PPID i=0 pp comm
  while [ "$i" -lt 3 ] && [ "${p:-0}" -gt 1 ]; do
    read -r pp comm <<PS
$(ps -o ppid= -o comm= -p "$p" 2>/dev/null)
PS
    [ -n "$pp" ] || return
    case "${comm##*/}" in
      claude|claude.exe|codex|codex.exe|node|bun|[0-9]*.[0-9]*.[0-9]*) echo "$p"; return ;;
    esac
    p=$pp; i=$((i + 1))
  done
}

# Codex can run a CLI's chats in a background app server that serves every
# CLI (codex app-server --managed-daemon) instead of in the CLI itself. The
# hooks then run under that server, which outlives every chat and has no
# terminal, so as the session's pid it would tell the tray neither when the
# chat's CLI closed nor where its terminal is. The CLI is the codex process
# that has a terminal and runs in the chat's folder: when exactly one does,
# the session is its. $1 is the codex process host_pid found.
codex_client() {
  local daemon=$1 pid tty comm list= found= n=0 line cur=
  case "$(ps -o args= -p "$daemon" 2>/dev/null)" in
    *" app-server "*--managed-daemon*|*" app-server "*--listen*) ;;
    *) echo "$daemon"; return ;;
  esac
  if [ -n "$CWD" ]; then
    while read -r pid tty comm; do
      [ "${comm##*/}" = codex ] && [ "$pid" != "$daemon" ] || continue
      case $tty in ''|'?'|'??') continue ;; esac
      list="$list $pid"
    done <<PS
$(ps -A -o pid= -o tty= -o comm= 2>/dev/null)
PS
  fi
  if [ -z "$list" ]; then
    :
  elif [ -d /proc/self ]; then
    for pid in $list; do
      if [ "$(readlink "/proc/$pid/cwd" 2>/dev/null)" = "$CWD" ]; then found=$pid; n=$((n + 1)); fi
    done
  else
    # macOS: lsof prints "p<pid>", then "n<path>" for that process's folder.
    while IFS= read -r line; do
      case $line in
        p*) cur=${line#p} ;;
        n*) if [ "${line#n}" = "$CWD" ]; then found=$cur; n=$((n + 1)); fi ;;
      esac
    done <<LSOF
$("$(command -v lsof 2>/dev/null || echo /usr/sbin/lsof)" -w -a -d cwd -Fn -p "$(printf '%s' "${list# }" | tr ' ' ',')" 2>/dev/null)
LSOF
  fi
  if [ "$n" = 1 ]; then echo "$found"; else echo "$daemon"; fi
}

# Ledger of permission dialogs that are currently open, one "<agent> <tool>"
# per line. Claude Code fires no "permission granted" event, so an approved
# dialog is only observable as the PostToolUse of the tool it was gating, and
# PermissionRequest carries no tool_use_id, so agent + tool name is the best
# correlation key available. Keying by agent lets a subagent keep working
# without wiping a dialog another agent is still showing.
pend_add()   { printf '%s %s\n' "$AG" "$1" >> "$PEND"; }
# Forget every open dialog, and a Codex question still waiting for an answer.
pend_clear() { rm -f "$PEND" "$ASKED"; }
pend_empty() { [ ! -s "$PEND" ]; }
# Drop the FIRST "<agent> <tool>" line; succeed only if one was dropped, so
# two parallel dialogs for the same tool must each be answered.
pend_take() {
  [ -s "$PEND" ] || return 1
  grep -qxF "$AG $1" "$PEND" 2>/dev/null || return 1
  awk -v t="$AG $1" 'hit==0 && $0==t { hit=1; next } { print }' "$PEND" > "$PEND.$$" &&
    mv -f "$PEND.$$" "$PEND"
}
# Drop every line of this agent: it is running tools again, so whatever it
# was asking about has been answered.
pend_drop_agent() {
  [ -s "$PEND" ] || return 0
  grep -q "^$AG " "$PEND" 2>/dev/null || return 0
  awk -v a="$AG " 'index($0, a) != 1' "$PEND" > "$PEND.$$" && mv -f "$PEND.$$" "$PEND"
}

# Record which process owns this session, once.
if [ ! -f "$META" ] && [ "$EVENT" != SessionEnd ]; then
  HOST=$(host_pid)
  [ "$KIND" = codex ] && [ -n "$HOST" ] && HOST=$(codex_client "$HOST")
  put "$META" "pid=$HOST
cwd=$CWD
agent=$KIND"
fi

# Map to an action: prefer the real event name, fall back to the argv hint.
case "$EVENT" in
  SessionStart)
    # A new, resumed or cleared session is idle until you prompt it. Only a
    # compaction happens mid-turn.
    if [ "$SRC" = compact ]; then ACTION=working; else ACTION=start; fi ;;
  UserPromptSubmit|PermissionDenied|ElicitationResult) ACTION=working ;;
  PreToolUse)        ACTION=pre ;;
  PostToolUse)       ACTION=post ;;
  PostToolUseFailure)
    # Esc while a tool ran ends the turn without a Stop event.
    case "$INPUT" in
      *'"is_interrupt":true'*) ACTION=interrupt ;;
      *) ACTION=post ;;
    esac ;;
  # No PostToolBatch: Claude Code builds that predate it (e.g. 2.1.97) skip a
  # plugin's hooks entirely when hooks.json names an event they don't know.
  # Denying a dialog or pressing Esc on it fires no hook at all, so red holds
  # until the next prompt there; registry hosts (VS Code) clear it at once.
  PermissionRequest) ACTION=permreq ;;
  Notification|Elicitation) ACTION=attention ;;
  # Codex only (hooks/codex.json): Esc ends the turn without a Stop, whether a
  # command was running or an approval dialog was open (Esc is how you decline).
  Interrupt)         ACTION=interrupt ;;
  Stop|StopFailure)  ACTION=done ;;
  SessionEnd)        ACTION=end ;;
  *)                 ACTION=$HINT ;;
esac

# After the main turn has ended (green), a background subagent's tool calls
# must not repaint the session as working: green means "come and look".
sub_after_done() { [ "$AG" != main ] && [ "$CUR" = green ]; }

case "$ACTION" in
  start)
    pend_clear
    set_state idle
    ;;
  working)
    pend_clear
    set_state orange
    ;;
  pre)
    # A question dialog (Claude's AskUserQuestion, Codex's request_user_input)
    # is "waiting on you", not "working". Any other new tool call proves this
    # agent is unblocked; red clears only when no other agent still has a
    # dialog open. (PreToolUse always precedes its own call's
    # PermissionRequest, so this cannot drop a dialog that is about to open.)
    case "$TOOL" in
      AskUserQuestion|request_user_input)
        pend_add "$TOOL"
        set_state red
        ;;
      *)
        # Codex's plan-mode question (request_user_input_async) returns at
        # once and the turn ends with Stop while the question waits for your
        # next prompt, so remember it for Stop.
        [ "$TOOL" = request_user_input_async ] && : > "$ASKED"
        pend_drop_agent
        if pend_empty && ! sub_after_done; then set_state orange; fi
        ;;
    esac
    ;;
  post)
    # The gated tool of an approved dialog completing is the only proof the
    # dialog was answered (there is no permission-granted event); clear red
    # when it closes the last open dialog. Tools launched earlier in parallel
    # can still FINISH while a dialog waits — they must not downgrade red.
    if pend_take "$TOOL"; then
      pend_empty && set_state orange
    elif [ "$CUR" != red ] && ! sub_after_done; then
      set_state orange
    fi
    ;;
  permreq)
    # A permission dialog is about to be shown — the primary red trigger.
    # It fires immediately and works in frontends that never deliver
    # Notification events (e.g. the VS Code extension's native UI).
    # Verified empirically: allowlisted and sandbox-auto-approved calls do
    # NOT fire this event, and acceptEdits mode auto-approves only edits —
    # its other tool calls show real dialogs. Only skip modes that never
    # show a dialog, plus auto mode, where the classifier's evaluation can
    # fire this without a dialog (github.com/anthropics/claude-code/29212).
    # In auto mode the tray reads red from Claude Code's registry instead.
    case "$MODE" in
      auto|bypassPermissions|dontAsk) : ;;
      *) pend_add "$TOOL"; set_state red ;;
    esac
    ;;
  attention)
    # Notifications carry a notification_type; only some types mean
    # "waiting on you". Elicitation events (no type field) fall through to
    # the default branch and turn red.
    case "$NTYPE" in
      auth_success|agent_completed)
        : ;;
      elicitation_complete|elicitation_response)
        set_state orange ;;
      idle_prompt)
        # Don't downgrade a finished (green) session for the idle reminder;
        # it does catch turns that ended with a plain-text question.
        [ "$CUR" = green ] || set_state red ;;
      *)
        # permission_prompt, elicitation_dialog, agent_needs_input, or an
        # older CLI without notification_type: legacy message-text guard.
        if [ "$CUR" = green ] && printf '%s' "$MSG" | grep -qi 'waiting for your input'; then
          :
        else
          set_state red
        fi ;;
    esac
    ;;
  interrupt)
    pend_clear
    set_state idle
    ;;
  done)
    # Stop, or StopFailure (an API error ended the turn): either way the turn
    # is over and the result — or the error — is waiting for you. A turn that
    # asked Codex's plan-mode question is waiting for your answer instead.
    if [ -e "$ASKED" ]; then NEXT=red; else NEXT=green; fi
    pend_clear
    set_state "$NEXT"
    ;;
  end)
    rm -f "$FILE" "$PEND" "$META" "$ASKED"
    CUR=
    ;;
esac

# Opt-in trace for diagnosing the light: export SEMAPHORE_LOG=/path/to/file
# (e.g. in the shell that launches claude) to log every event and its result.
if [ -n "${SEMAPHORE_LOG:-}" ]; then
  printf '%s %s %-18s %-10s %-16s -> %-6s %s\n' "$(date +%H:%M:%S)" "${SESSION:0:8}" \
    "$EVENT" "$AG" "${TOOL:--}" "${CUR:-gone}" "$(cat "$META" 2>/dev/null | tr '\n' ' ')" >> "$SEMAPHORE_LOG"
fi

# A machine without a screen (a devbox you reach over ssh) has no tray of its
# own. There forward.sh sends these files to the tray on the computer you
# connect from, through an ssh RemoteForward of the tray's port: wake the
# running forwarder, or start one when the port answers. Linux with neither
# DISPLAY nor WAYLAND_DISPLAY counts as screenless; SEMAPHORE_FORWARD=1 or 0
# overrides that.
forwarding() {
  case ${SEMAPHORE_FORWARD:-} in
    1) return 0 ;;
    0) return 1 ;;
  esac
  case $OSTYPE in linux*) ;; *) return 1 ;; esac
  [ -z "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]
}

# plugin_version sets VERSION from this plugin's manifest, or fails.
plugin_version() {
  local line
  VERSION=
  while IFS= read -r line || [ -n "$line" ]; do
    case $line in
      *'"version"'*)
        line=${line#*'"version"'} line=${line#*:} line=${line#*\"}
        VERSION=${line%%\"*}
        break ;;
    esac
  done 2>/dev/null < "$FDIR/../.claude-plugin/plugin.json"
  [ -n "$VERSION" ]
}

# older A B: version A comes before version B. The numbers between the dots
# count, so 0.4.10 comes after 0.4.9. A forwarder from before forwarders
# recorded their version has none, which comes before any.
older() {
  local a=${1%%[-+]*} b=${2%%[-+]*} x y
  [ -n "$a" ] || return 0
  while [ -n "$a$b" ]; do
    x=${a%%.*} y=${b%%.*}
    x=${x%%[!0-9]*} y=${y%%[!0-9]*}
    [ "${x:-0}" -lt "${y:-0}" ] && return 0
    [ "${x:-0}" -gt "${y:-0}" ] && return 1
    case $a in *.*) a=${a#*.} ;; *) a= ;; esac
    case $b in *.*) b=${b#*.} ;; *) b= ;; esac
  done
  return 1
}

# start_forwarder [PID]: forward.sh in its own session, so it outlives this
# hook (Codex ends a hook's process group only when the hook times out). PID
# is a forwarder of an older version that the new one takes over from.
start_forwarder() {
  if command -v setsid >/dev/null 2>&1; then
    setsid bash "$FDIR/forward.sh" ${VERSION:+"$VERSION"} "$@" </dev/null >/dev/null 2>&1 &
  else
    nohup bash "$FDIR/forward.sh" ${VERSION:+"$VERSION"} "$@" </dev/null >/dev/null 2>&1 &
  fi
}

if forwarding; then
  FWD="$STATE_DIR/.forward"
  case $0 in */*) FDIR=${0%/*} ;; *) FDIR=. ;; esac
  FPID= FVER=
  { read -r FPID < "$FWD/pid"; } 2>/dev/null
  if [ -n "$FPID" ] && kill -0 "$FPID" 2>/dev/null; then
    { read -r FVER < "$FWD/version"; } 2>/dev/null
    if plugin_version && [ "$FVER" != "$VERSION" ] && older "$FVER" "$VERSION"; then
      # A forwarder left over from before this plugin was updated: start this
      # version's, which takes its place. Never a newer one: a session from
      # before the update still runs the old copy's hooks.
      start_forwarder "$FPID"
    else
      # One byte down its pipe wakes it; opened read-write, the pipe never blocks.
      [ -p "$FWD/poke" ] && printf . 2>/dev/null 7<>"$FWD/poke" >&7
    fi
  elif { exec 7<>"/dev/tcp/127.0.0.1/${SEMAPHORE_PORT:-47816}"; } 2>/dev/null; then
    exec 7<&-
    plugin_version
    start_forwarder
  fi
fi
exit 0
