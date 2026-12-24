#!/bin/bash
# claude-semaphore forwarder. A machine without a screen, such as a devbox you
# reach over ssh, has no tray of its own: this script sends its sessions to
# the tray on the computer you connect from. Your ssh config carries the
# tray's port to this machine,
#
#   Host devbox
#     RemoteForward 47816 127.0.0.1:47816
#
# and this script posts every session's state to that port: at once when a
# hook changes one (state.sh writes a byte to the poke pipe), and every $BEAT
# seconds regardless, so the tray can tell a quiet machine from one it can no
# longer hear. The tray drops a machine after three missed beats.
#
# state.sh starts it when the port answers and no forwarder is running. It
# runs while this machine has sessions and exits once it has reported the
# last one gone. It also deletes the files of sessions whose process died
# without SessionEnd, which the tray does on the machine it runs on.
#
# After the plugin is updated, the forwarder of the old version keeps running
# until the first hook of the new one starts the new version's, which asks the
# old one to stop and takes its place. Versions decide, not paths: Claude Code
# and Codex keep their copies of the plugin in different places, and a
# session from before an update runs the old copy's hooks, which leave a
# newer forwarder alone.
#
# Arguments, from state.sh: forward.sh [VERSION [PID]]. VERSION is the plugin
# version of this copy; PID, a forwarder of an older one to take over from.
#
# On Linux each session also says where it shows in an editor window that
# works on this machine (VS Code's Remote-SSH): its agent's panel or the
# window's integrated terminal, so clicking it brings that window forward on
# your computer. See editor_windows.
#
# In the state directory (default ~/.claude/semaphore):
#   .forward/   the lock: pid (this process), version (its VERSION) and poke
#               (a named pipe)
#   .name       optional: the name the tray shows for this machine instead
#               of its hostname
#
# Linux and macOS, bash 3.2 or later. Needs nothing but bash's /dev/tcp.

export LC_ALL=C # byte counts for Content-Length
trap '' PIPE    # a tray that hangs up mid-request must not end the loop

STATE_DIR="${SEMAPHORE_STATE_DIR:-$HOME/.claude/semaphore}"
PORT="${SEMAPHORE_PORT:-47816}"
BEAT="${SEMAPHORE_BEAT:-15}"
LOCK="$STATE_DIR/.forward"
POKE="$LOCK/poke"
VERSION=${1:-}
REPLACE=${2:-}

log() {
  [ -n "${SEMAPHORE_LOG:-}" ] || return 0
  printf '%s forward  %s\n' "$(date +%H:%M:%S)" "$*" >> "$SEMAPHORE_LOG"
}

# One forwarder per machine. A lock whose process is gone is taken over; one
# without a pid yet belongs to a forwarder that is just starting, unless it is
# over a minute old. The older forwarder named by REPLACE is stopped first,
# and removes its lock as it exits.
take_lock() {
  local holder tries=0
  until mkdir "$LOCK" 2>/dev/null; do
    tries=$((tries + 1))
    [ "$tries" -le 3 ] || return 1
    holder=
    { read -r holder < "$LOCK/pid"; } 2>/dev/null
    if [ -n "$holder" ] && kill -0 "$holder" 2>/dev/null; then
      [ "$holder" = "$REPLACE" ] || return 1
      REPLACE=
      retire "$holder"
      continue
    elif [ -z "$holder" ] && [ -z "$(find "$LOCK" -maxdepth 0 -mmin +1 2>/dev/null)" ]; then
      return 1
    fi
    rm -rf "$LOCK"
  done
  # The version first: state.sh reads it once the pid is there.
  [ -z "$VERSION" ] || printf '%s\n' "$VERSION" > "$LOCK/version"
  printf '%s\n' "$$" > "$LOCK/pid"
}

# retire PID: stop that forwarder and wait until it is gone. One that ignores
# TERM (stuck in a long sleep, say) is killed after 5 seconds, leaving its
# lock behind for take_lock to clear.
retire() {
  local n=0
  log "stopping forwarder $1, of an older version"
  kill "$1" 2>/dev/null || return 0
  while kill -0 "$1" 2>/dev/null; do
    n=$((n + 1))
    [ "$n" != 50 ] || kill -9 "$1" 2>/dev/null
    [ "$n" -lt 60 ] || break
    sleep 0.1
  done
}

# mtimes FILE...: "<mtime> <path>" per file, with GNU or BSD stat.
if stat -c %Y "$STATE_DIR" >/dev/null 2>&1; then
  mtimes() { stat -c '%Y %n' -- "$@" 2>/dev/null; }
else
  mtimes() { stat -f '%m %N' -- "$@" 2>/dev/null; }
fi

# Editor windows on this machine, so the tray can bring a session forward.
# The server of VS Code (and of its forks) that a Remote-SSH window talks to
# logs, for each window, the connection and the extension host it starts:
#
#   [<address>][<connection>][ExtensionHostConnection] <pid> Launched Extension Host Process.
#
# and the editor on the computer you connect from logs the same connection in
# that window's log. EXTHOSTS holds "<pid> <connection>" for each extension
# host still running. Linux only (/proc); elsewhere it stays empty and the
# sessions go out without a window.
editor_windows() {
  EXTHOSTS=
  [ -r /proc/self/stat ] || return 0
  local pid conn
  # Each pid with its latest connection, as a later run of the server may
  # have reused it. Nothing may follow the lookup in the here-document below:
  # a comment there would be text, at the end of the last pid's line.
  while read -r pid conn; do
    [ -n "$pid" ] && [ -d "/proc/$pid" ] || continue
    case "$(tr '\0' ' ' < "/proc/$pid/cmdline" 2>/dev/null)" in
      *--type=extensionHost*) EXTHOSTS="$EXTHOSTS$pid $conn
" ;;
    esac
  done <<EOF
$(sed -n 's/.*]\[\([0-9a-f]\{8\}\)]\[ExtensionHostConnection] <\([0-9][0-9]*\)> Launched Extension Host Process.*/\2 \1/p' \
    "$HOME"/.*-server*/data/logs/*/remoteagent.log 2>/dev/null |
    awk '{ c[$1] = $2 } END { for (p in c) print p, c[p] }')
EOF
}

# conn_of PID: the connection of the extension host PID, if it is one.
conn_of() {
  local pid conn
  while read -r pid conn; do
    if [ -n "$pid" ] && [ "$pid" = "$1" ]; then echo "$conn"; return 0; fi
  done <<EOF
$EXTHOSTS
EOF
  return 1
}

# term_env PID: TP, SOCK, TMX and PANE from that process's environment.
term_env() {
  TP= SOCK= TMX= PANE=
  local line
  while IFS= read -r line; do
    case $line in
      TERM_PROGRAM=*)          TP=${line#*=} ;;
      VSCODE_GIT_IPC_HANDLE=*) SOCK=${line#*=} ;;
      TMUX=*)                  TMX=${line#*=} ;;
      TMUX_PANE=*)             PANE=${line#*=} ;;
    esac
  done <<EOF
$(tr '\0' '\n' < "/proc/$1/environ" 2>/dev/null)
EOF
}

# socket_conn PATH: the connection of the extension host that listens on the
# unix socket PATH. VS Code's git extension, which runs in the extension
# host, gives each terminal of its window such a socket, for git's password
# prompts, in VSCODE_GIT_IPC_HANDLE. (A terminal's VSCODE_IPC_HOOK_CLI names
# a socket of the server, which serves every window.) A window reloaded
# since the terminal started listens on a new one.
socket_conn() {
  local ino pid conn
  ino=$(awk -v p="$1" '$8 == p { print $7; exit }' /proc/net/unix 2>/dev/null)
  [ -n "$ino" ] || return 1
  while read -r pid conn; do
    [ -n "$pid" ] || continue
    if ls -l "/proc/$pid/fd" 2>/dev/null | grep -qF "socket:[$ino]"; then echo "$conn"; return 0; fi
  done <<EOF
$EXTHOSTS
EOF
  return 1
}

# place PID: where the session whose process is PID shows. VIA is "panel"
# when an extension host runs it (the Codex or Claude Code panel of that
# window, which WIN names), "terminal" when it runs in an editor's
# integrated terminal (WIN names the window, if its terminal still leads to
# one), and empty otherwise.
place() {
  VIA= WIN=
  [ -n "$EXTHOSTS" ] || return 0
  local p=$1 tty= ppid stat i pane server c
  # The extension host starts the agent of its panel, or a wrapper that
  # does (Claude Code's claudeProcessWrapper setting); terminals start under
  # the editor's pty host instead.
  for i in 1 2 3; do
    stat=$(cat "/proc/$p/stat" 2>/dev/null) || return 0
    stat=${stat##*") "} # "pid (comm) state ppid pgrp session tty_nr …"
    read -r _ ppid _ _ c _ <<EOF
$stat
EOF
    [ "$i" = 1 ] && tty=$c
    if WIN=$(conn_of "$ppid"); then
      VIA=panel
      return 0
    fi
    p=$ppid
  done
  WIN=
  [ "${tty:-0}" != 0 ] || return 0
  # A program on a terminal: an editor's, if its environment says so or,
  # inside tmux, if a client attached to its session runs in one.
  term_env "$1"
  if [ -n "$TMX" ]; then
    pane=$PANE server=${TMX%%,*}
    TP= SOCK=
    for c in $(tmux -S "$server" list-clients -t "$pane" -F '#{client_pid}' 2>/dev/null); do
      term_env "$c"
      [ "$TP" = vscode ] && break
    done
  fi
  [ "$TP" = vscode ] || return 0
  VIA=terminal
  [ -z "$SOCK" ] || WIN=$(socket_conn "$SOCK")
  return 0
}

# snapshot puts this machine's sessions in BODY and their number in COUNT.
# The fields mirror the files state.sh writes; age is how long the session
# has been in its state, so the two machines' clocks never need to agree.
snapshot() {
  local f id mt st line pid cwd agent now age name= wins= conn
  local -a files
  files=()
  COUNT=0
  { read -r name < "$STATE_DIR/.name"; } 2>/dev/null
  editor_windows
  while read -r _ conn; do
    [ -n "$conn" ] || continue
    case " $wins " in *" $conn "*) ;; *) wins="$wins $conn" ;; esac
  done <<EOF
$EXTHOSTS
EOF
  BODY="semaphore 1
host $HOSTNAME
name ${name:-${HOSTNAME%%.*}}
beat $BEAT
${wins:+windows$wins
}"
  for f in "$STATE_DIR"/*; do
    id=${f##*/}
    case $id in *.*|unknown|'*') continue ;; esac # sidecars, temp files, no match
    [ -f "$f" ] && files[${#files[@]}]=$f
  done
  [ "${#files[@]}" -gt 0 ] || return 0
  now=${EPOCHSECONDS:-$(date +%s)}
  while read -r mt f; do
    case $mt in ''|*[!0-9]*) continue ;; esac
    id=${f##*/}
    st=
    { read -r st < "$f"; } 2>/dev/null
    case $st in red|orange|green|idle) ;; *) continue ;; esac
    pid= cwd= agent=
    if [ -f "$f.meta" ]; then
      while IFS= read -r line || [ -n "$line" ]; do
        case $line in
          pid=*)   pid=${line#pid=} ;;
          cwd=*)   cwd=${line#cwd=} ;;
          agent=*) agent=${line#agent=} ;;
        esac
      done < "$f.meta"
    fi
    case $pid in *[!0-9]*) pid= ;; esac
    if [ -n "$pid" ]; then
      # Sessions belong to this user, so "no such process" and "someone
      # else's process" both mean the session's own process is gone.
      if ! kill -0 "$pid" 2>/dev/null; then
        rm -f "$f" "$f.pending" "$f.meta" "$f.asked"
        log "dropped ${id:0:8}: process $pid is gone"
        continue
      fi
    elif [ $((now - mt)) -gt 43200 ]; then
      continue # nothing to check it by: forget it after 12 hours, as the tray does
    fi
    age=$((now - mt))
    [ "$age" -ge 0 ] || age=0
    VIA= WIN=
    [ -z "$pid" ] || place "$pid"
    BODY="${BODY}session $id
state $st
age $age
agent ${agent:-claude}
cwd $cwd
${VIA:+via $VIA
}${WIN:+window $WIN
}"
    COUNT=$((COUNT + 1))
    [ "$COUNT" -lt 50 ] || break
  done <<EOF
$(mtimes "${files[@]}")
EOF
}

# push posts BODY to the tray and returns 0 when it took it, 1 when nothing
# listens on the port (no ssh connection carries it right now), or 2 when
# something listens but no tray answers (it is not running, or the ssh
# connection died without this machine noticing yet).
push() {
  local status=
  { exec 3<>"/dev/tcp/127.0.0.1/$PORT"; } 2>/dev/null || return 1
  printf 'POST /v1/remote HTTP/1.1\r\nHost: 127.0.0.1:%s\r\nX-Semaphore: 1\r\nContent-Type: text/plain\r\nContent-Length: %s\r\nConnection: close\r\n\r\n%s' \
    "$PORT" "${#BODY}" "$BODY" >&3 2>/dev/null
  # Waiting for the answer keeps one push from overtaking the next.
  read -r -t 3 status <&3 2>/dev/null
  exec 3<&-
  case $status in "HTTP/1."?" 2"*) return 0 ;; esac
  return 2
}

# rest SECONDS [deaf]: wait that long, or until a hook pokes. Deaf ignores
# pokes, for backing off from a port where no tray answers.
DRAIN=
[ "${BASH_VERSINFO[0]}" -ge 4 ] && DRAIN=0.05 # bash 3.2 has whole-second timeouts only
rest() {
  local until=$((SECONDS + $1)) left
  if [ "$POKED" != 1 ]; then
    sleep "$1"
    return
  fi
  while left=$((until - SECONDS)); [ "$left" -gt 0 ]; do
    if read -r -t "$left" -n 1 _ <&8; then
      [ -n "${2:-}" ] && continue
      # A hook fires several events in a row: answer the burst with one push.
      if [ -n "$DRAIN" ]; then
        while read -r -t "$DRAIN" -n 1 _ <&8; do :; done
      fi
      return
    fi
  done
}

take_lock || exit 0
trap 'rm -rf "$LOCK"' EXIT
trap 'exit 0' TERM INT HUP
POKED=0
# Opened read-write, the pipe never blocks either side and never reads EOF.
mkfifo -m 600 "$POKE" 2>/dev/null && exec 8<>"$POKE" && POKED=1
log "started: port $PORT, beat ${BEAT}s"

FAILS=0
while :; do
  snapshot
  push
  rc=$?
  log "sent $COUNT session(s): $rc"
  WAIT=$BEAT DEAF=
  if [ "$rc" = 2 ]; then
    # Back off, up to 5 minutes: while no tray answers, ssh reports every
    # attempt as a failed connect in the terminal that holds the forward.
    FAILS=$((FAILS + 1))
    WAIT=$((BEAT * (1 << (FAILS < 5 ? FAILS : 5))))
    [ "$WAIT" -le 300 ] || WAIT=300
    DEAF=1
  else
    FAILS=0
  fi
  if [ "$COUNT" -eq 0 ]; then
    # The last session is gone. Give up the lock and look once more: a
    # session that started meanwhile found this forwarder alive and did not
    # start another, so it needs this one back.
    rm -rf "$LOCK"
    trap - EXIT
    snapshot
    [ "$COUNT" -gt 0 ] && exec bash "$0" "$VERSION"
    log "no sessions left"
    exit 0
  fi
  rest "$WAIT" $DEAF
done
