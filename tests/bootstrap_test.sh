#!/bin/bash
# Scenario tests for plugin/scripts/bootstrap.sh: installing, updating and
# restarting the tray, including several sessions starting at once, and
# moving an install over from claude-semaphore, as the app was called before
# 0.5.0, while older plugin versions keep running their own bootstrap
# (tests/fixtures/bootstrap-0.4.3.sh, the last one before the rename).
#
# The tray is a small C stand-in that, like the real one, holds a localhost
# port as its single-instance lock and runs as argv[0] = its path. It logs
# "<version> <pid>" when it takes the port. curl is a stub that serves those
# builds as release assets, slowly enough for runs to overlap; launchctl is a
# no-op. Each plugin version pins its build's SHA-256 in SHA256SUMS, as the
# real plugin does. HOME points at a scratch folder, so nothing touches the
# real tray.
#
# Usage: tests/bootstrap_test.sh [path/to/bootstrap.sh]

set -u
cd "$(dirname "$0")/.."
SCRIPT=$(cd "$(dirname "${1:-plugin/scripts/bootstrap.sh}")" && pwd)/$(basename "${1:-plugin/scripts/bootstrap.sh}")
W=$(mktemp -d)
FAILS=0

export HOME="$W/home"
export FAKE_PORT=$((20000 + RANDOM % 20000))
export FAKE_LOG="$W/tray.log"
export FAKE_RELEASES="$W/releases"
export FAKE_CURL_LOG="$W/curl.log"
export FAKE_CURL_DELAY=0
export FAKE_LATEST= # version GitHub's /releases/latest redirects to; empty = fails
# A CI runner has no screen; the "no screen" scenarios below unset this.
export SEMAPHORE_FORWARD=0
mkdir -p "$HOME/Library/LaunchAgents" "$FAKE_RELEASES" "$W/stubs" "$W/plugin/scripts" "$W/plugin/.claude-plugin"
: > "$FAKE_LOG"

TRAYDIR="$HOME/.claude/semaphore-tray"
BIN="$TRAYDIR/vibe-semaphore"
OLD_BIN="$TRAYDIR/claude-semaphore"
tray_re() { printf '^%s( |$)' "$(printf '%s' "$1" | sed 's/[][\.*^$+?(){}|]/\\&/g')"; }
TRAY_RE=$(tray_re "$BIN")
OLD_TRAY_RE=$(tray_re "$OLD_BIN")
trap 'pkill -9 -f "$TRAY_RE" 2>/dev/null; pkill -9 -f "$OLD_TRAY_RE" 2>/dev/null; rm -rf "$W"' EXIT

cat > "$W/tray.c" <<'EOF'
#include <arpa/inet.h>
#include <netinet/in.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/socket.h>
#include <unistd.h>
int main(void) {
  int s = socket(AF_INET, SOCK_STREAM, 0), on = 1;
  struct sockaddr_in a = {0};
  a.sin_family = AF_INET;
  a.sin_port = htons(atoi(getenv("FAKE_PORT")));
  a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
  setsockopt(s, SOL_SOCKET, SO_REUSEADDR, &on, sizeof on);
  if (bind(s, (struct sockaddr *)&a, sizeof a) != 0 || listen(s, 1) != 0)
    return 0; /* another copy runs */
  FILE *f = fopen(getenv("FAKE_LOG"), "a");
  fprintf(f, "%s %d\n", VERSION, (int)getpid());
  fclose(f);
  for (;;) pause();
}
EOF
# 0.3.2 stands in for a release asset that is not the build the plugin pinned.
for v in 0.3.0 0.3.1 0.3.2 0.4.3 0.5.0; do
  cc -DVERSION="\"$v\"" -o "$FAKE_RELEASES/$v" "$W/tray.c" || { echo "cc failed"; exit 1; }
done

cat > "$W/stubs/curl" <<'EOF'
#!/bin/bash
out= url=
while [ $# -gt 0 ]; do
  case $1 in
    -o) out=$2; shift 2 ;;
    -w|--retry|--max-time) shift 2 ;;
    -*) shift ;;
    *) url=$1; shift ;;
  esac
done
echo "$url" >> "$FAKE_CURL_LOG"
case $url in
  */releases/latest)
    [ -n "$FAKE_LATEST" ] || exit 22
    printf 'https://github.com/o/r/releases/tag/v%s' "$FAKE_LATEST"
    exit 0 ;;
esac
sleep "$FAKE_CURL_DELAY"
case $url in
  */download/v*) v=${url#*/download/v}; v=${v%%/*} ;;
esac
[ -f "$FAKE_RELEASES/$v" ] || exit 22
cat "$FAKE_RELEASES/$v" > "$out"
EOF
printf '#!/bin/sh\nexit 0\n' > "$W/stubs/launchctl"
chmod +x "$W/stubs/curl" "$W/stubs/launchctl"
export PATH="$W/stubs:$PATH"
cp "$SCRIPT" "$W/plugin/scripts/bootstrap.sh"

case "$(uname -s)" in Darwin) OS=darwin ;; *) OS=linux ;; esac
case "$(uname -m)" in arm64|aarch64) ARCH=arm64 ;; *) ARCH=amd64 ;; esac
ASSET="vibe-semaphore-$OS-$ARCH"
OLD_ASSET="claude-semaphore-$OS-$ARCH"
sha() { { command -v sha256sum >/dev/null && sha256sum "$1" || shasum -a 256 "$1"; } | awk '{ print $1 }'; }

# plugin_version VERSION [PIN [ASSET [DIR]]]: the plugin in DIR (default
# $W/plugin) at VERSION, pinning the checksum of release build PIN (default
# VERSION; "none" ships no SHA256SUMS; a version without a build pins a
# checksum nothing has) under the asset name ASSET (default this platform's
# vibe-semaphore build).
plugin_version() {
  local pin=${2:-$1} asset=${3:-$ASSET} dir=${4:-$W/plugin}
  local sums="$dir/SHA256SUMS"
  printf '{\n  "name": "semaphore",\n  "version": "%s"\n}\n' "$1" > "$dir/.claude-plugin/plugin.json"
  rm -f "$sums"
  if [ -f "$FAKE_RELEASES/$pin" ]; then
    printf '%s  %s\n' "$(sha "$FAKE_RELEASES/$pin")" "$asset" > "$sums"
  elif [ "$pin" != none ]; then
    printf '%064d  %s\n' 0 "$asset" > "$sums"
  fi
}
bootstrap() { bash "$W/plugin/scripts/bootstrap.sh"; }

# The last plugin version before the rename, with its own bootstrap.
mkdir -p "$W/old/scripts" "$W/old/.claude-plugin"
cp tests/fixtures/bootstrap-0.4.3.sh "$W/old/scripts/bootstrap.sh"
plugin_version 0.4.3 0.4.3 "$OLD_ASSET" "$W/old"
old_bootstrap() { bash "$W/old/scripts/bootstrap.sh"; }

# settle waits for trays the script started to take the port and log.
settle() { sleep 0.5; }

# running [RE] lists the pids of the trays running from the vibe-semaphore
# path (or matching RE).
running() { pgrep -f "${1:-$TRAY_RE}" | sort | tr '\n' ' ' | sed 's/ $//'; }

# running_version [RE] prints the version of the one running tray, "none",
# or "N trays" when more than one runs.
running_version() {
  local pids n
  pids=$(running "${1:-$TRAY_RE}")
  n=$(echo "$pids" | wc -w | tr -d ' ')
  case $n in
    0) echo none ;;
    1) awk -v p="$pids" '$2 == p { v = $1 } END { print (v == "" ? "unlogged" : v) }' "$FAKE_LOG" ;;
    *) echo "$n trays" ;;
  esac
}

check() {
  local what=$1 got=$2 want=$3
  if [ "$got" = "$want" ]; then
    printf '  ok    %-58s %s\n' "$what" "$got"
  else
    printf '  FAIL  %-58s got %s, want %s\n' "$what" "$got" "$want"
    FAILS=$((FAILS + 1))
  fi
}

installed() { cat "$TRAYDIR/.version" 2>/dev/null || echo "<none>"; }
downloads() { grep -c /releases/download/ "$FAKE_CURL_LOG" 2>/dev/null || true; }
checks() { grep -c /releases/latest "$FAKE_CURL_LOG" 2>/dev/null || true; }
# leftovers lists what should not be in the tray folder: temp files, the
# lock. (claude-semaphore and .autostart-installed remain after a move.)
leftovers() { ls -A "$TRAYDIR" | grep -v -x -e vibe-semaphore -e .version -e .autostart-vibe -e .latest -e .update-check -e claude-semaphore -e .autostart-installed | tr '\n' ' '; }
exists() { [ -e "$1" ] && echo yes || echo no; }

echo "install"
plugin_version 0.3.0
bootstrap; settle
check "first run downloads and starts the tray" "$(running_version)" 0.3.0
check "records the installed version" "$(installed)" 0.3.0
check "puts nothing at the old claude-semaphore path" "$(exists "$OLD_BIN")" no

echo "restart"
pkill -f "$TRAY_RE"; sleep 0.3; : > "$FAKE_CURL_LOG"
bootstrap; settle
check "a stopped tray is started again" "$(running_version)" 0.3.0
check "without downloading anything" "$(downloads)" 0

echo "update while several sessions start at once"
plugin_version 0.3.1
# The gaps VS Code left between restored tabs' SessionStart hooks on the
# night this broke: each run began while earlier runs were downloading.
FAKE_CURL_DELAY=2
for gap in 1.3 1.3 0.4 0; do bootstrap & sleep "$gap"; done
wait; settle
check "the new tray runs, alone" "$(running_version)" 0.3.1
check "records the new version" "$(installed)" 0.3.1
check "no temp files or lock left behind" "$(leftovers)" ""
FAKE_CURL_DELAY=0

echo "older plugin"
before=$(running); : > "$FAKE_CURL_LOG"
plugin_version 0.3.0
bootstrap; settle
check "a session on an older plugin keeps the newer tray" "$(running_version)" 0.3.1
check "the same process" "$(running)" "$before"
check "and the recorded version" "$(installed)" 0.3.1
check "without downloading anything" "$(downloads)" 0

echo "failed download"
before=$(running)
plugin_version 0.3.3 # no such release
bootstrap; settle
check "the old tray keeps running" "$(running)" "$before"
check "the recorded version stays" "$(installed)" 0.3.1

echo "checksums"
plugin_version 0.3.2 0.3.1 # the 0.3.2 asset is not the build the plugin pinned
bootstrap; settle
check "a build that does not match the pinned checksum is refused" "$(running)" "$before"
check "the recorded version stays" "$(installed)" 0.3.1
check "and the refused download is deleted" "$(leftovers)" ""
: > "$FAKE_CURL_LOG"
plugin_version 0.3.2 none
bootstrap; settle
check "without a pinned checksum nothing is downloaded" "$(downloads)" 0
check "the old tray keeps running" "$(running)" "$before"
plugin_version 0.3.2
bootstrap; settle
check "the pinned build installs" "$(running_version)" 0.3.2

echo "stale lock"
pkill -f "$TRAY_RE"; sleep 0.3
sleep 0 & dead=$!; wait $dead
mkdir -p "$TRAYDIR/.bootstrap.lock"
printf '%s' "$dead" > "$TRAYDIR/.bootstrap.lock/pid"
bootstrap; settle
check "a lock left by a dead run is taken over" "$(running_version)" 0.3.2

echo "update check"
# GNU stat first: it reads BSD's -f as "show the file system", and prints
# that, free blocks included, before it fails on the format argument.
mtime() { stat -c %Y "$1" 2>/dev/null || stat -f %m "$1"; }
rm -f "$TRAYDIR/.update-check" "$TRAYDIR/.latest"; : > "$FAKE_CURL_LOG"
FAKE_LATEST=0.3.9 bootstrap
check "records the latest release's version" "$(cat "$TRAYDIR/.latest" 2>/dev/null)" 0.3.9
touch -t 202601010000 "$TRAYDIR/.latest"; first=$(mtime "$TRAYDIR/.latest")
FAKE_LATEST=0.4.0 bootstrap
check "asks at most once a day" "$(checks)" 1
rm -f "$TRAYDIR/.update-check"
FAKE_LATEST=0.3.9 bootstrap
check "an unchanged version leaves the file's age alone" "$(mtime "$TRAYDIR/.latest")" "$first"
rm -f "$TRAYDIR/.update-check"
FAKE_LATEST= bootstrap
check "a failed check keeps what it knew" "$(cat "$TRAYDIR/.latest")" 0.3.9
rm -f "$TRAYDIR/.update-check"; : > "$FAKE_CURL_LOG"
SEMAPHORE_NO_UPDATE_CHECK=1 FAKE_LATEST=0.4.0 bootstrap
check "SEMAPHORE_NO_UPDATE_CHECK=1 turns it off" "$(checks)" 0

echo "moving over from claude-semaphore"
# An install made before 0.5.0: its tray running from the old path, its
# recorded version and its login item.
pkill -f "$TRAY_RE"; sleep 0.3
rm -rf "$TRAYDIR"; mkdir -p "$TRAYDIR"
cp "$FAKE_RELEASES/0.4.3" "$OLD_BIN"; chmod +x "$OLD_BIN"
printf 0.4.3 > "$TRAYDIR/.version"; touch "$TRAYDIR/.autostart-installed"
if [ "$OS" = darwin ]; then
  OLD_ITEM="$HOME/Library/LaunchAgents/com.claude-semaphore.plist"
  NEW_ITEM="$HOME/Library/LaunchAgents/com.vibe-semaphore.plist"
else
  OLD_ITEM="$HOME/.config/autostart/claude-semaphore.desktop"
  NEW_ITEM="$HOME/.config/autostart/vibe-semaphore.desktop"
  mkdir -p "$HOME/.config/autostart"
fi
rm -f "$NEW_ITEM"; : > "$OLD_ITEM"
(nohup "$OLD_BIN" >/dev/null 2>&1 &)
settle
check "(the old tray runs)" "$(running_version "$OLD_TRAY_RE")" 0.4.3
: > "$FAKE_CURL_LOG"
plugin_version 0.5.0
bootstrap; settle
check "the new tray runs" "$(running_version)" 0.5.0
check "the old one is stopped" "$(running_version "$OLD_TRAY_RE")" none
check "the download is the vibe-semaphore build" "$(grep -c "/$ASSET\$" "$FAKE_CURL_LOG")" 1
check "records the new version" "$(installed)" 0.5.0
check "the old login item is removed" "$(exists "$OLD_ITEM")" no
check "the new one is registered" "$(exists "$NEW_ITEM")" yes
check "the old path holds a script that starts the new tray" "$(sed -n 3p "$OLD_BIN")" 'exec "$(dirname "$0")/vibe-semaphore" "$@"'
check "no temp files or lock left behind" "$(leftovers)" ""

echo "an older plugin's bootstrap after the move"
before=$(running); : > "$FAKE_CURL_LOG"
old_bootstrap; settle
check "the new tray keeps running" "$(running)" "$before"
check "no old tray starts" "$(running_version "$OLD_TRAY_RE")" none
check "nothing is downloaded" "$(downloads)" 0
check "the recorded version stays" "$(installed)" 0.5.0
check "no old login item comes back" "$(exists "$OLD_ITEM")" no
pkill -f "$TRAY_RE"; sleep 0.3
old_bootstrap; settle
check "with no tray running, it starts the new one" "$(running_version)" 0.5.0
check "still downloading nothing" "$(downloads)" 0

echo "the next session after the move"
before=$(running)
bootstrap; settle
check "changes nothing" "$(running)" "$before"
check "downloads nothing" "$(downloads)" 0
check "the script at the old path stays" "$(sed -n 3p "$OLD_BIN")" 'exec "$(dirname "$0")/vibe-semaphore" "$@"'

echo "an old install without its login item marker"
# An older plugin's bootstrap registers its login item whenever its marker,
# .autostart-installed, is missing: the move has to put the marker there.
pkill -f "$TRAY_RE"; sleep 0.3
rm -rf "$TRAYDIR"; mkdir -p "$TRAYDIR"
cp "$FAKE_RELEASES/0.4.3" "$OLD_BIN"; chmod +x "$OLD_BIN"
printf 0.4.3 > "$TRAYDIR/.version"
rm -f "$OLD_ITEM" "$NEW_ITEM"
plugin_version 0.5.0
bootstrap; settle
old_bootstrap; settle
check "an older plugin's bootstrap registers no old login item" "$(exists "$OLD_ITEM")" no
check "the new tray runs" "$(running_version)" 0.5.0

echo "a plugin pinning a build from before the rename"
# Between merging the rename and the release that pins its builds, the
# plugin on main still pins the claude-semaphore-* builds of 0.4.3.
pkill -f "$TRAY_RE"; sleep 0.3
rm -rf "$TRAYDIR"; : > "$FAKE_CURL_LOG"
plugin_version 0.4.3 0.4.3 "$OLD_ASSET"
bootstrap; settle
check "installs that build under the new name" "$(running_version)" 0.4.3
check "downloading it by its old name" "$(grep -c "/$OLD_ASSET\$" "$FAKE_CURL_LOG")" 1
check "with nothing at the old path" "$(exists "$OLD_BIN")" no

echo "no screen"
pkill -f "$TRAY_RE"; sleep 0.3
rm -rf "$TRAYDIR"; : > "$FAKE_CURL_LOG"
plugin_version 0.3.2
SEMAPHORE_FORWARD=1 bootstrap; settle
check "SEMAPHORE_FORWARD=1: no tray here, its hooks forward" "$(running_version)" none
check "nothing downloaded or looked up" "$(wc -l < "$FAKE_CURL_LOG" | tr -d ' ')" 0
check "no folder made" "$([ -e "$TRAYDIR" ] && echo made || echo none)" none
(unset SEMAPHORE_FORWARD DISPLAY WAYLAND_DISPLAY; bootstrap); settle
if [ "$OS" = linux ]; then
  check "Linux without a display installs nothing" "$(running_version)" none
  (unset SEMAPHORE_FORWARD; DISPLAY=:0 bootstrap); settle
  check "Linux with a display installs the tray" "$(running_version)" 0.3.2
else
  check "macOS needs no DISPLAY to install the tray" "$(running_version)" 0.3.2
fi

echo
[ "$FAILS" = 0 ] && echo "all passed" || { echo "$FAILS failed"; exit 1; }
