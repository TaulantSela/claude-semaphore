# 🔴🟠🟢 Vibe Semaphore

A traffic light for your coding agents in your system tray / menu bar —
visible from **any** window, on macOS, Windows, and Linux. It works with
[Claude Code](https://claude.com/claude-code) and [Codex](#codex), and with
sessions on [machines you reach over ssh](#remote-machines-over-ssh).

*Vibe Semaphore was called claude-semaphore until version 0.5.0. See
[Moving from claude-semaphore](#moving-from-claude-semaphore).*

**▶ [See the live demo →](https://vibe-semaphore.taulantsela.com/#demo)** — watch
the tray states animate (red beats like a heart, orange breathes).

Ever give an agent a task, switch to another window, and come back hoping
it's done — only to find it's been sitting there waiting for your permission?
Vibe Semaphore tells you at a glance:

| Light | Meaning |
|-------|---------|
| 🔴 | An agent is **waiting for your input** — a permission prompt or question is open |
| 🟢 | **Task finished** — come back and collect (stays green for up to 10 minutes) |
| 🟠 | An agent is **working** |
| ⚪️ | Nothing running, or no sessions open |

The active states animate so you can catch them from the corner of your eye:
🔴 beats like a heart with a soft glow until you respond, 🟠 gently breathes
while the agent works, and 🟢 / ⚪️ stay still.

Multiple sessions? The light shows the most urgent one: a session that needs
you, then one that just finished, then one that is working, so a busy tab
can't hide a tab that is done. On macOS a count beside the dot says how many
sessions share that state, and the menu lists every session:

```
2 sessions need your input  (4 sessions)
🔴  bookslot-3f — permission prompt
🔴  komshi-a1 — input needed
🟢  watchcrop-07 — finished 2m ago
🟠  portfolio-e7 — working
```

Click a session to jump to its tab ([below](#jumping-to-a-session)); that
also marks a finished session as seen, and so does looking at its tab
yourself ([below](#seen-without-a-click)). Otherwise green lasts 10 minutes
after a turn ends, and **Mark finished as seen** clears it for every session
at once.

## Install

Inside Claude Code:

```
/plugin install semaphore --marketplace TaulantSela/vibe-semaphore
```

That adds this repository as a marketplace named `vibe-semaphore` and installs
the plugin from it. Claude Code before 2.1.275 needs two commands instead:

```
/plugin marketplace add TaulantSela/vibe-semaphore
/plugin install semaphore@vibe-semaphore
```

Start a new Claude Code session and the traffic light appears in your tray
within a few seconds. On first run the plugin downloads the tray app for your
platform (~5 MB) from this repo's GitHub Releases and registers it to start
at login. It runs only a build whose SHA-256 matches the one pinned in the
plugin's [`SHA256SUMS`](plugin/SHA256SUMS); anything else is deleted unrun.
The builds come from this repo's source, compiled by
[GitHub Actions](.github/workflows/release.yml).

**Updates:** Claude Code does not update plugins from third-party
marketplaces unless you ask it to. To get new versions automatically, run
`/plugin`, open **Marketplaces**, select `vibe-semaphore` and turn on
auto-update. To update by hand instead:

```bash
claude plugin marketplace update vibe-semaphore
claude plugin update semaphore@vibe-semaphore
```

The tray app updates itself to match at the next session start. If a newer
version has been out for a day and you are still on an older one, the tray's
menu shows **Update available**, which opens these instructions. To know,
the plugin asks GitHub for the latest release's version number at most once a
day: one request to github.com that sends nothing about you. Set
`SEMAPHORE_NO_UPDATE_CHECK=1` in your environment to turn it off.

**Requirements:** macOS 12 or later on a Mac, and `curl` (preinstalled on
macOS/Linux; ships with Git Bash on Windows, which Claude Code already
requires there).

## Codex

The same plugin drives the light for [Codex](https://developers.openai.com/codex),
in the CLI and in the VS Code extension, on macOS and Linux. One light covers
both agents. In a terminal:

```bash
codex plugin marketplace add TaulantSela/vibe-semaphore
codex plugin add semaphore@vibe-semaphore
```

Codex runs a plugin's hooks only once you have reviewed them: type `/hooks`
in the Codex CLI, or click **Review hooks** in the VS Code panel, and trust
the `semaphore` hooks. Codex keeps that choice in `~/.codex/config.toml`,
which the VS Code extension shares. It asks again after every update of the
plugin, because it checks all of the plugin's files, not just the hooks;
until you trust them again, Codex chats stay off the light. A Codex chat
appears in the menu with its first prompt, because Codex starts a session's
hooks then, not when the chat opens.

Codex refreshes the marketplace when it starts; to update right away, run
`codex plugin marketplace upgrade vibe-semaphore`. An install made before
this repository was renamed cannot update, because its marketplace has the
old name: `claude-semaphore`, or `claude-code-semaphore` before that. It
keeps working on the version it has. To update, remove it, then install it
again under the current name and trust the new hooks with `/hooks`:

```bash
codex plugin remove semaphore@claude-semaphore
codex plugin marketplace remove claude-semaphore
codex plugin marketplace add TaulantSela/vibe-semaphore
codex plugin add semaphore@vibe-semaphore
```

For an install from before the first rename, put `claude-code-semaphore` in
the first two commands instead. Run the first command even if the old
marketplace is already gone: without it, the old plugin's hooks keep running
beside the new ones.

For Codex sessions:

- The menu marks them, as in `🟠  bookslot · Codex — working`.
- 🔴 means an approval dialog is open, or the turn ended with a plan-mode
  question that waits for your answer.
- Codex reports your answer to a dialog at once: approving runs the command
  and the light turns 🟠; declining with Esc ends the turn and leaves ⚪️, as
  does pressing Esc while Codex works.
- Clicking a Codex session opens its chat in the VS Code window that runs
  it, or brings forward the terminal tab of a Codex CLI session
  ([below](#jumping-to-a-session)).
- Codex on Windows is not supported yet.

## Remote machines over ssh

Sessions on a machine you reach over ssh, such as a devbox in a VS Code
Remote-SSH window or a terminal, can show in the tray on your computer, for
Claude Code and Codex alike. That machine has no screen to show a tray on,
so the plugin there skips the tray and sends its sessions to yours through
the ssh connection.

1. Install the plugin on the remote machine as above ([Claude Code](#install),
   [Codex](#codex)); for Codex, trust its hooks there with `/hooks`.
2. On your computer, add one line to that host's entry in `~/.ssh/config`:

   ```
   Host devbox
     RemoteForward 47816 127.0.0.1:47816
   ```

   47816 is the port the tray listens on. The line makes it reachable from
   the remote machine while you are connected.
3. Reconnect: close the Remote-SSH window and open it again, or start a new
   ssh session.

The remote machine's sessions join the menu within a second of each change,
tagged with its name, for example `🔴  api · devbox — needs your input`. The
name is the machine's hostname up to the first dot; to show another, put it in
`~/.claude/semaphore/.name` on that machine (`echo devbox >
~/.claude/semaphore/.name`). When the connection drops, or either machine
sleeps, its sessions leave the menu within 45 seconds and come back on their
own once you reconnect.

Good to know:

- Clicking a remote session brings forward the VS Code Remote-SSH window
  that shows it, when the remote machine runs Linux: a chat in the window's
  Claude Code or Codex panel opens there, and for a session in the window's
  integrated terminal (tmux attached there included) the window comes to
  the front ([below](#jumping-to-a-session)). A session in any other
  terminal, such as Terminal running `ssh devbox`, can't be traced to a
  window, so clicking it only marks it seen.
- Only one ssh connection to a host can carry the port. A second one logs
  `Warning: remote port forwarding failed for listen port 47816`, which is
  harmless, but when the first one closes, the light from that host stops
  until you reconnect. To make every connection share one link, add
  `ControlMaster auto`, `ControlPath ~/.ssh/cm-%C` and `ControlPersist 10m` to
  the host's entry.
- While the tray is not running, ssh prints `connect_to 127.0.0.1 port 47816:
  failed.` in the terminal that holds the forward. The remote machine then
  tries only every few minutes.
- Updating the plugin on the remote machine needs no restart there: the new
  version's first hook replaces the background process that sends the
  sessions, which the old version started. For Codex, that is the first hook
  after you trust the updated hooks.
- A machine counts as having no screen when it runs Linux with neither
  `DISPLAY` nor `WAYLAND_DISPLAY` set. Set `SEMAPHORE_FORWARD=1` to forward
  anyway, or `0` to run a tray there.
- Anything running on the remote machine can reach the forwarded port, and
  so add rows to your menu. That is all it can do: the tray takes only
  small, checked status reports there, and never opens or runs anything they
  name.

## How it works

Two small parts:

1. **Hooks** (shipped by the plugin) fire on Claude Code and Codex lifecycle
   events — prompt submitted, tool running, permission needed, response
   finished — and write one tiny state file per session to
   `~/.claude/semaphore/`, plus a sidecar with the session's process id,
   project folder and agent. Claude Code reads `plugin/hooks/hooks.json`;
   Codex reads `plugin/hooks/codex.json`, which `plugin/.codex-plugin/plugin.json`
   points it to. On a machine without a screen, `plugin/scripts/forward.sh`
   sends those files to the tray on the computer you connect from instead,
   at once on each change and every 15 seconds regardless.
2. **The tray app** (`tray/`, a single static Go binary using
   [fyne.io/systray](https://github.com/fyne-io/systray)) watches that
   directory and shows the aggregate state within milliseconds of a change.

Where Claude Code keeps its own session registry (`~/.claude/sessions/`,
written by the VS Code extension), the tray reads it as well. It reports a
dialog the moment it opens **and the moment you answer it**, including in
auto mode, which hooks alone cannot do. The registry is undocumented, so the
tray only uses entries it fully understands and falls back to the hook files
for everything else, including terminal sessions.

Sessions whose process has exited are dropped, so a closed tab or a crash
can't wedge the light; files without a process id (from older plugin
versions) are ignored after 12 hours. No telemetry: the tray reads local
files (VS Code's logs among them, to tell when you have looked at a session),
takes status reports on 127.0.0.1 from your remote machines, and never
connects anywhere itself.

## Jumping to a session

Click a session in the menu to bring it to the front:

- **VS Code** (also Insiders, Cursor, VSCodium): the session's Claude Code
  tab, in the window that hosts it, whether or not that tab is already
  open. The first time, VS Code asks *Allow 'Claude Code' extension to open
  this URI?*; tick **Do not ask me again for this extension**.
- **Codex in VS Code**: the thread's chat in the Codex panel of the window
  that runs it. The first time, VS Code asks the same about the *Codex –
  OpenAI’s coding agent* extension.
- **Terminal and iTerm2** on macOS: the tab running the session. macOS asks
  once whether Vibe Semaphore may control the terminal.
- **Any other app** on macOS: the app running the session.
- **A remote machine's session**, in a VS Code Remote-SSH window: its chat,
  as above, or for a session in the window's integrated terminal, the window.

For VS Code, the tray sends the extension's own link,
`vscode://anthropic.claude-code/open?session=<id>`, addressed to the window
that hosts the session. It finds that window through the session's extension
host, which keeps its window's log folder open (on Windows, through VS Code's
logs instead). If it cannot tell the window, it only brings VS Code forward:
any other window would open the session a second time.

Codex works the same way with its extension's link,
`vscode://openai.chatgpt/local/<thread id>`. Each VS Code window runs its
own Codex app server, started by that window's extension host, and the
thread's hooks run under it. A Codex CLI started in VS Code's terminal gets
no link, since the panel would open its thread a second time.

The Codex CLI runs its chats in a background app server that every CLI on
the machine shares, so their hooks run there, away from the terminal. The
plugin finds the chat's own CLI by its project folder, and the click goes to
that CLI's tab. Two CLIs open in the same folder can't be told apart, so a
click on either goes nowhere.

A remote machine's sessions take a few more steps. The machine's VS Code
server logs each Remote-SSH window it serves, under an id that VS Code on
your computer logs for the same window. The remote machine reports, for each
session, the window whose panel runs it or whose integrated terminal it runs
in, and the tray looks that id up in VS Code's logs here. For a session in a
terminal, it brings the window forward with a link of VS Code's built-in Git
extension, which opens nothing and asks nothing. If the terminal's window
was reloaded since the session started, and the machine has one window
only, that window is the one.

`vibe-semaphore --status` shows where a click on each session goes, and
`vibe-semaphore --open <session id>` does what the click does.

## Seen without a click

A finished session stops showing green once you have looked at it, just as
if you had clicked it in the menu:

- **Claude Code in VS Code** (also Insiders, Cursor, VSCodium): when a Claude
  Code tab in the session's window gains focus after the turn ends, whether
  you click into the tab or switch to the window while a Claude tab has the
  cursor. The extension's log doesn't say which tab gained focus, so
  focusing any Claude tab clears every finished session in that window,
  Codex threads included. A turn that ends while its tab has focus counts as
  seen too, but only when it is the only Claude session in its window: with
  several, the log can't tell which one was in front.
- **Codex in VS Code**: as above, or when you open the thread's chat in the
  Codex panel.
- **Terminal and iTerm2** on macOS: when the terminal is in front with the
  session's tab selected. The tray asks the terminal only once macOS lets it
  control the terminal, which your first click on such a session asks for.

VS Code works this way on macOS, Windows and Linux: the tray reads it from
the two extensions' logs in VS Code's log folder. Those logs are
undocumented, so whenever they say nothing clear, the light stays green as
before. Switching to a window doesn't count while a file rather than a
Claude tab has the cursor, and the tray can't tell when you look at a
session on a remote machine or in VS Code's integrated terminal: click those
in the menu, or let the 10 minutes run out.

## Moving from claude-semaphore

Vibe Semaphore was called claude-semaphore until version 0.5.0. GitHub
forwards the old repository's address here, so existing installs still find
it.

- **Claude Code**: an install made under the old name keeps updating under
  it, with nothing to reinstall. Auto-update, if you turned it on, brings in
  0.5.0 by itself; by hand, run `claude plugin marketplace update
  claude-semaphore`, then `claude plugin update semaphore@claude-semaphore`.
  To switch to the new name anyway, first run `/plugin uninstall
  semaphore@claude-semaphore` and `/plugin marketplace remove
  claude-semaphore`, so that two copies don't both run.
- **Codex**: an install made under the old name stays on 0.4.3, which keeps
  working. To update, reinstall it under the new name, as shown
  [above](#codex).
- **The tray app**: the first session on 0.5.0 or later replaces it. The new
  tray is `~/.claude/semaphore-tray/vibe-semaphore`; it stops the old one
  and takes over its start at login. The old path keeps a two-line script
  that starts the new tray, so a session still on an older version, such as
  a Codex install not yet moved, starts the new tray instead of the old one.
- A 0.4.3 install doesn't follow the renamed repository when it checks for
  a new version, so its tray won't show **Update available** for 0.5.0.
  Update by hand once, as above.
- macOS may ask again whether Vibe Semaphore may control the terminal,
  because the app's name changed.

## Uninstall

```
/plugin uninstall semaphore@vibe-semaphore
```

In Codex: `codex plugin remove semaphore@vibe-semaphore`. For an install made
under the old name, use `semaphore@claude-semaphore` in either.

Then remove the app pieces:

```bash
# macOS
launchctl bootout gui/$(id -u)/com.vibe-semaphore 2>/dev/null
rm -f ~/Library/LaunchAgents/com.vibe-semaphore.plist
rm -rf ~/.claude/semaphore-tray ~/.claude/semaphore

# Linux
rm -f ~/.config/autostart/vibe-semaphore.desktop
rm -rf ~/.claude/semaphore-tray ~/.claude/semaphore

# Windows (Git Bash)
reg.exe delete 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run' /v VibeSemaphore /f
rm -rf ~/.claude/semaphore-tray ~/.claude/semaphore
```

If the tray never ran 0.5.0 or later, these pieces still have their old
names: `com.claude-semaphore`, `claude-semaphore.desktop` and
`ClaudeSemaphore`.

## Known quirks

These apply to sessions without the session registry — in practice, Claude
Code in a terminal. In the VS Code extension the registry covers them.

- Claude Code has no "permission granted" hook. After you click **Allow**,
  red holds until the approved tool finishes (a long build stays red until it
  completes). After **No** or **Esc** on a dialog no hook fires at all, so red
  holds until your next prompt in that session.
- Red for permission dialogs triggers on the `PermissionRequest` hook, which
  fires the instant a dialog is about to appear. In auto-like permission
  modes the event is ignored (it can fire for calls the classifier then
  allows without a dialog,
  [#29212](https://github.com/anthropics/claude-code/issues/29212)); those
  modes fall back to the `Notification` hook, which terminals deliver after
  a ~6 s idle gate.
- Red is sticky against `PostToolUse`: tools started in parallel before a
  dialog appeared may finish while it waits, and their completion must not
  flip the light back to orange. Subagents are tracked separately, so one
  agent working on does not clear another agent's dialog.
- If Claude ends its turn by asking a question in plain text (no dialog), the
  light shows green first and turns red when the idle "waiting for your
  input" notification fires (~1 min).

## When the light looks wrong

```bash
~/.claude/semaphore-tray/vibe-semaphore --status   # what the tray sees, per session
~/.claude/semaphore-tray/vibe-semaphore --version  # which tray version is installed
```

To trace every hook event, start Claude Code (or the Codex CLI) with
`SEMAPHORE_LOG` set:

```bash
SEMAPHORE_LOG=/tmp/semaphore.log claude
SEMAPHORE_LOG=/tmp/semaphore.log codex
```

Each line shows the event, the agent, the tool and the state it produced.
On a remote machine the log also shows each report sent to your computer;
`--status` on your computer lists the remote machines it hears from and
when each last reported.

If the tray acts like an older version after an update (before 0.3.1,
sessions starting together could leave the old tray running, so clicking a
session did nothing), restart it:

```bash
pkill -f "^$HOME/.claude/semaphore-tray/vibe-semaphore\$"
nohup ~/.claude/semaphore-tray/vibe-semaphore >/dev/null 2>&1 &
```

## Development

```bash
cd tray
go build -o vibe-semaphore .   # needs Go 1.22+; macOS build needs Xcode CLT
./vibe-semaphore
```

Tests:

```bash
(cd tray && go test ./...)   # session merging, priority, click targets
tests/state_test.sh          # hook script scenarios
tests/forward_test.sh        # forwarding from a machine without a screen (needs python3)
tests/bootstrap_test.sh      # installing, updating and restarting the tray (needs cc)
```

`SEMAPHORE_PORT=47817 ./vibe-semaphore` runs a test build beside the
installed tray. To feed it from a remote machine, connect with
`ssh -R 47817:127.0.0.1:47817` and run the hooks there with
`SEMAPHORE_PORT=47817`.

Test the plugin without installing:

```bash
claude --plugin-dir ./plugin
```

`hooks.json` must only name hook events that every supported Claude Code
version knows: a build that meets an unknown event (for example
`PostToolBatch` on 2.1.97) silently skips **all** of the plugin's hooks.
Codex-only events (such as `Interrupt`) go in `hooks/codex.json`, which only
Codex reads; `tests/state_test.sh` checks both.

To release, build first, then point the plugin at the build:

1. Merge the changes and push a tag on `main`. GitHub Actions builds the tray
   for darwin/linux/windows × amd64/arm64 and publishes a release with the
   binaries and their `SHA256SUMS`:

   ```bash
   git tag -s v0.3.2 -m v0.3.2 && git push origin v0.3.2
   ```

2. In one commit, bump `version` in `plugin/.claude-plugin/plugin.json` and
   `plugin/.codex-plugin/plugin.json` to the tag's version (Codex files its
   copy of the plugin under its manifest's version; `tests/state_test.sh`
   fails when the two differ) and replace `plugin/SHA256SUMS` with the
   release's. Users receive nothing until the version changes, so they never
   see a version whose binaries are missing:

   ```bash
   gh release download v0.3.2 -p SHA256SUMS -O plugin/SHA256SUMS --clobber
   ```

## License

[MIT](LICENSE). Vibe Semaphore is an independent project, not affiliated
with or endorsed by Anthropic or OpenAI.
