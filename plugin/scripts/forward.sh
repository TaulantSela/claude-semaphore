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
# In the state directory (default ~/.claude/semaphore):
#   .forward/   the lock: pid (this process) and poke (a named pipe)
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

log() {
  [ -n "${SEMAPHORE_LOG:-}" ] || return 0
  printf '%s forward  %s\n' "$(date +%H:%M:%S)" "$*" >> "$SEMAPHORE_LOG"
}

# One forwarder per machine. A lock whose process is gone is taken over; one
# without a pid yet belongs to a forwarder that is just starting, unless it is
# over a minute old.
take_lock() {
  local holder=
  if ! mkdir "$LOCK" 2>/dev/null; then
    { read -r holder < "$LOCK/pid"; } 2>/dev/null
    if [ -n "$holder" ]; then
      kill -0 "$holder" 2>/dev/null && return 1
    elif [ -z "$(find "$LOCK" -maxdepth 0 -mmin +1 2>/dev/null)" ]; then
      return 1
    fi
    rm -rf "$LOCK"
    mkdir "$LOCK" 2>/dev/null || return 1
  fi
  printf '%s\n' "$$" > "$LOCK/pid"
}

# mtimes FILE...: "<mtime> <path>" per file, with GNU or BSD stat.
if stat -c %Y "$STATE_DIR" >/dev/null 2>&1; then
  mtimes() { stat -c '%Y %n' -- "$@" 2>/dev/null; }
else
  mtimes() { stat -f '%m %N' -- "$@" 2>/dev/null; }
fi

# snapshot puts this machine's sessions in BODY and their number in COUNT.
# The fields mirror the files state.sh writes; age is how long the session
# has been in its state, so the two machines' clocks never need to agree.
snapshot() {
  local f id mt st line pid cwd agent now age name=
  local -a files
  files=()
  COUNT=0
  { read -r name < "$STATE_DIR/.name"; } 2>/dev/null
  BODY="semaphore 1
host $HOSTNAME
name ${name:-${HOSTNAME%%.*}}
beat $BEAT
"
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
    BODY="${BODY}session $id
state $st
age $age
agent ${agent:-claude}
cwd $cwd
"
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
    [ "$COUNT" -gt 0 ] && exec bash "$0"
    log "no sessions left"
    exit 0
  fi
  rest "$WAIT" $DEAF
done
