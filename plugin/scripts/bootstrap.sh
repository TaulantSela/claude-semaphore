#!/bin/bash
# Vibe Semaphore bootstrap — runs async on SessionStart. Ensures the tray app
# is downloaded, registered to start at login, and running right now.
# Must never block or break a session: every failure path exits 0.
#
# Until 0.5.0 the app was called claude-semaphore; step 2 moves an install
# made under that name over to the new one.

set -u

REPO="TaulantSela/vibe-semaphore"
BIN_DIR="$HOME/.claude/semaphore-tray"
STATE_DIR="$HOME/.claude/semaphore"

case "$(uname -s)" in
  Darwin)               OS=darwin ;;
  Linux)                OS=linux ;;
  MINGW*|MSYS*|CYGWIN*) OS=windows ;;
  *)                    exit 0 ;;
esac

case "$(uname -m)" in
  arm64|aarch64) ARCH=arm64 ;;
  x86_64|amd64)  ARCH=amd64 ;;
  *)             exit 0 ;;
esac

# A machine without a screen (a devbox you reach over ssh) cannot show a tray.
# Its hooks send the light to the tray on the computer you connect from
# instead (forward.sh), so there is nothing to install here. state.sh makes
# the same call: Linux with neither DISPLAY nor WAYLAND_DISPLAY, unless
# SEMAPHORE_FORWARD says otherwise.
case "${SEMAPHORE_FORWARD:-}" in
  1) exit 0 ;;
  0) ;;
  *) [ "$OS" = linux ] && [ -z "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ] && exit 0 ;;
esac

mkdir -p "$BIN_DIR" "$STATE_DIR" 2>/dev/null

EXT=
[ "$OS" = windows ] && EXT=.exe
BIN="$BIN_DIR/vibe-semaphore$EXT"
VERFILE="$BIN_DIR/.version"
LABEL=com.vibe-semaphore
PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"

# The app as it was called until 0.5.0, for step 2.
OLD_BIN="$BIN_DIR/claude-semaphore$EXT"
OLD_LABEL=com.claude-semaphore
OLD_PLIST="$HOME/Library/LaunchAgents/$OLD_LABEL.plist"
OLD_DESKTOP="$HOME/.config/autostart/claude-semaphore.desktop"
SHIM_MARK="claude-semaphore is now Vibe Semaphore; this starts it."

# The plugin version, read from the manifest beside this script. The binary is
# tagged with it so a plugin update also pulls a matching tray binary.
PLUGIN_DIR="$(dirname "$0")/.."
WANT_VER=$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' \
  "$PLUGIN_DIR/.claude-plugin/plugin.json" 2>/dev/null | head -1)
HAVE_VER=$(cat "$VERFILE" 2>/dev/null)

# Several sessions start at once when an editor restores its tabs, and each
# runs this script. Let one do the work: the others exit and leave starting
# the tray to it. A holder that died (hook timeout, crash) leaves the lock
# behind, so a lock whose pid is gone, or that is older than 3 minutes (the
# hook times out after 120 s), is taken over.
LOCK="$BIN_DIR/.bootstrap.lock"
if ! mkdir "$LOCK" 2>/dev/null; then
  HOLDER=$(cat "$LOCK/pid" 2>/dev/null)
  if [ -z "$(find "$LOCK" -maxdepth 0 -mmin +3 2>/dev/null)" ] &&
     { [ -z "$HOLDER" ] || kill -0 "$HOLDER" 2>/dev/null; }; then
    exit 0 # held (no pid yet means its holder only just created it)
  fi
  rm -rf "$LOCK"
  mkdir "$LOCK" 2>/dev/null || exit 0
fi
printf '%s' "$$" > "$LOCK/pid" 2>/dev/null
TMP="$BIN.$$.tmp"
trap 'rm -rf "$LOCK" "$TMP" "$OLD_BIN.$$"' EXIT

# tray_re PATH matches the tray running from PATH: argv[0] is PATH, followed
# by nothing or its flags. A looser match (pkill -f "$BIN") also hits
# anything that merely mentions the path, such as another run's curl writing
# to "$BIN.tmp".
tray_re() {
  printf '^%s( |$)' "$(printf '%s' "$1" | sed 's/[][\.*^$+?(){}|]/\\&/g')"
}
TRAY_RE=$(tray_re "$BIN")
OLD_TRAY_RE=$(tray_re "$OLD_BIN")

# stop_procs RE FILE ends the tray whose argv[0] matches RE (on Windows: the
# process of executable FILE) and waits until it is gone, so the next one can
# take the single-instance port.
stop_procs() {
  if [ "$OS" = windows ]; then
    tasklist //FI "IMAGENAME eq $2" //NH 2>/dev/null | grep -qi "$2" || return 0
    taskkill //F //IM "$2" >/dev/null 2>&1
    sleep 1
    return 0
  fi
  pkill -f "$1" 2>/dev/null || return 0
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    pgrep -f "$1" >/dev/null 2>&1 || return 0
    sleep 0.3
  done
  pkill -9 -f "$1" 2>/dev/null
  sleep 0.3
}
stop_tray() { stop_procs "$TRAY_RE" "$(basename "$BIN")"; }

# newer A B: version A is newer than version B (dotted numbers).
newer() {
  [ "$1" != "$2" ] &&
    [ "$(printf '%s\n%s\n' "$1" "$2" | sort -t. -k1,1n -k2,2n -k3,3n | tail -1)" = "$1" ]
}

# sha256 FILE prints the file's SHA-256 in lowercase hex (macOS ships shasum,
# Linux and Git Bash sha256sum), or nothing when neither tool exists.
sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1"
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1"
  fi 2>/dev/null | awk '{ print tolower($1) }'
}

# 1. Download the tray binary on first run, or when the plugin is newer than
#    the binary, so updating the plugin also updates the tray. Never go back:
#    a session still running an older plugin (its SessionStart fires again on
#    resume, /clear and compaction) must not swap an older tray in.
UPDATE=0
if [ ! -x "$BIN" ]; then
  UPDATE=1
elif [ -n "$WANT_VER" ] && [ "$WANT_VER" != "$HAVE_VER" ] &&
     { [ -z "$HAVE_VER" ] || newer "$WANT_VER" "$HAVE_VER"; }; then
  UPDATE=1
fi

if [ "$UPDATE" = 1 ]; then
  UPDATING=0
  [ -x "$BIN" ] && UPDATING=1

  # The plugin pins the SHA-256 of every build it may run (SHA256SUMS beside
  # hooks/), so a release asset that was replaced or damaged never runs.
  # Without a pinned checksum for this platform nothing is downloaded. The
  # old tray keeps running meanwhile, so a failed download leaves it be.
  # Releases before 0.5.0 named the builds claude-semaphore-*: a plugin that
  # pins one of those gets it, installed under the new name.
  EXPECT= ASSET=
  for A in "vibe-semaphore-$OS-$ARCH$EXT" "claude-semaphore-$OS-$ARCH$EXT"; do
    EXPECT=$(awk -v f="$A" '$2 == f || $2 == "*" f { print tolower($1); exit }' \
      "$PLUGIN_DIR/SHA256SUMS" 2>/dev/null)
    [ -n "$EXPECT" ] && { ASSET=$A; break; }
  done
  GOT=0
  if [ -n "$WANT_VER" ] && [ -n "$EXPECT" ] &&
     curl -fsSL --retry 2 -o "$TMP" \
       "https://github.com/$REPO/releases/download/v$WANT_VER/$ASSET" 2>/dev/null &&
     [ "$(sha256 "$TMP")" = "$EXPECT" ]; then
    GOT=1
  fi

  if [ "$GOT" = 1 ]; then
    chmod +x "$TMP" 2>/dev/null
    # Windows locks a running .exe, so there the tray stops before the swap.
    # Elsewhere it stops after: whatever starts a tray from then on (launchd,
    # or the bootstrap of an older plugin version, which takes no lock)
    # starts the new binary.
    [ "$OS" = windows ] && [ "$UPDATING" = 1 ] && stop_tray
    if mv -f "$TMP" "$BIN" 2>/dev/null; then
      printf '%s' "$WANT_VER" > "$VERFILE" 2>/dev/null
      if [ "$UPDATING" = 1 ] && [ "$OS" != windows ]; then
        # macOS: a launchd job pins a code requirement to the binary it was
        # first bootstrapped with and kills a replaced binary with
        # OS_REASON_CODESIGNING. Unload it, stop a tray started any other
        # way, then load it again so the requirement re-derives from the new
        # binary and RunAtLoad starts it.
        RELOAD=0
        [ "$OS" = darwin ] && [ -f "$PLIST" ] && RELOAD=1
        [ "$RELOAD" = 1 ] && launchctl bootout "gui/$(id -u)/$LABEL" 2>/dev/null
        stop_tray
        [ "$RELOAD" = 1 ] && launchctl bootstrap "gui/$(id -u)" "$PLIST" 2>/dev/null
      fi
    fi
  elif [ "$UPDATING" = 0 ]; then
    exit 0 # first-run download failed: nothing to launch
  fi
fi

# 2. Retire claude-semaphore, as the app was called before 0.5.0, now that
#    its successor is in place: remove its login item, stop it so the new
#    tray can take the port, and put a two-line script at its path that
#    starts the new tray. Hooks of an older plugin version start the tray by
#    that path: those of sessions started before the update, and those of a
#    Codex install, which cannot follow the rename. Their bootstrap downloads
#    nothing while the recorded version is newer than theirs, and registers
#    no login item while .autostart-installed, its marker, exists. Windows
#    keeps the old .exe, since a script cannot stand in for it there: an old
#    plugin's bootstrap starts the old tray, which exits at once because the
#    new one holds the port.
if [ -x "$BIN" ]; then
  case "$OS" in
    darwin)
      if [ -f "$OLD_PLIST" ]; then
        launchctl bootout "gui/$(id -u)/$OLD_LABEL" 2>/dev/null
        rm -f "$OLD_PLIST"
      fi
      ;;
    linux)
      rm -f "$OLD_DESKTOP"
      ;;
  esac
  if [ -e "$OLD_BIN" ]; then
    [ "$OS" = windows ] &&
      reg.exe delete 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run' \
        /v ClaudeSemaphore /f >/dev/null 2>&1
    touch "$BIN_DIR/.autostart-installed" 2>/dev/null
    stop_procs "$OLD_TRAY_RE" "$(basename "$OLD_BIN")"
    if [ "$OS" != windows ] && ! grep -qF "$SHIM_MARK" "$OLD_BIN" 2>/dev/null; then
      printf '#!/bin/sh\n# %s\nexec "$(dirname "$0")/vibe-semaphore" "$@"\n' "$SHIM_MARK" \
        > "$OLD_BIN.$$" 2>/dev/null &&
        chmod +x "$OLD_BIN.$$" && mv -f "$OLD_BIN.$$" "$OLD_BIN" 2>/dev/null
    fi
  fi
fi

# 3. Register login autostart, once. (.autostart-installed marks the login
#    item of claude-semaphore, which step 2 removes.)
MARKER="$BIN_DIR/.autostart-vibe"
if [ ! -f "$MARKER" ]; then
  case "$OS" in
    darwin)
      cat > "$PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>$LABEL</string>
    <key>ProgramArguments</key>
    <array>
        <string>$BIN</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <dict>
        <key>SuccessfulExit</key>
        <false/>
    </dict>
    <key>ProcessType</key>
    <string>Interactive</string>
</dict>
</plist>
EOF
      launchctl bootstrap "gui/$(id -u)" "$PLIST" 2>/dev/null
      ;;
    linux)
      mkdir -p "$HOME/.config/autostart" 2>/dev/null
      cat > "$HOME/.config/autostart/vibe-semaphore.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=Vibe Semaphore
Comment=Traffic light for your coding agents
Exec=$BIN
X-GNOME-Autostart-enabled=true
EOF
      ;;
    windows)
      WIN_BIN=$(cygpath -w "$BIN" 2>/dev/null) &&
        reg.exe add 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run' \
          /v VibeSemaphore /t REG_SZ /d "\"$WIN_BIN\"" /f >/dev/null 2>&1
      ;;
  esac
  touch "$MARKER" 2>/dev/null
fi

# 4. Start it now. The app holds a localhost port as a single-instance lock
#    and exits immediately if another copy is already running, so spawning
#    unconditionally is safe.
case "$OS" in
  windows)
    WIN_BIN=$(cygpath -w "$BIN" 2>/dev/null) &&
      cmd.exe //c start '""' "$WIN_BIN" >/dev/null 2>&1 &
    ;;
  *)
    nohup "$BIN" >/dev/null 2>&1 &
    ;;
esac

# 5. For the tray's "Update available" row: at most once a day, note the
#    latest release's version in .latest. GitHub answers /releases/latest
#    with a redirect to the release's tag (after a rename, first with one to
#    the repository's new name), so this follows redirects with HEAD
#    requests that send nothing but the repo's URL, and reads where they
#    end. The file is rewritten only when the version changes, so its age
#    tells the tray how long the version has been out.
#    SEMAPHORE_NO_UPDATE_CHECK=1 turns it off.
LATEST="$BIN_DIR/.latest"
STAMP="$BIN_DIR/.update-check"
if [ -z "${SEMAPHORE_NO_UPDATE_CHECK:-}" ] &&
   [ -z "$(find "$STAMP" -mmin -1440 2>/dev/null)" ]; then
  touch "$STAMP" 2>/dev/null
  URL=$(curl -fsSIL --max-time 10 -o /dev/null -w '%{url_effective}' \
    "https://github.com/$REPO/releases/latest" 2>/dev/null)
  V=${URL##*/releases/tag/v}
  if [ "$V" != "$URL" ] && printf '%s' "$V" | grep -Eq '^[0-9]+(\.[0-9]+)*$' &&
     [ "$V" != "$(cat "$LATEST" 2>/dev/null)" ]; then
    printf '%s' "$V" > "$LATEST.$$" 2>/dev/null && mv -f "$LATEST.$$" "$LATEST"
  fi
fi
exit 0
