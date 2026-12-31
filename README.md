<p align="center">
  <img src="docs/images/icon.png" width="96" alt="">
</p>
<h1 align="center">Lomus</h1>
<p align="center">
  <b>All your SSH servers, and every coding agent running on them, in one window.</b><br>
  Claude Code, Codex and Pi keep working when you close your laptop.<br>
  macOS · Windows · Linux
</p>

![Lomus with Claude and Codex side by side, and the files of the project](docs/images/lomus.png)

*Pictures show example projects.*

## Why Lomus

You start an agent on a server, switch to something else, and twenty minutes later
find it has been waiting for a "yes" since minute two. Or the Wi-Fi drops, and the
session is gone.

Lomus runs sessions **on the server**, so they survive a closed app or a lost
connection. It also watches what each agent is doing, and tells you **which one
needs you**.

## Features

- **See every agent at a glance.** Each one shows as working, idle or needing you.
  Those waiting for an answer are collected at the top.
- **Sessions that keep running.** Close Lomus, lose the network, come back later:
  everything is where you left it. Nothing like tmux to set up.
- **Your SSH setup, as it is.** Hosts come from `~/.ssh/config`. Keys, agents, jump
  hosts and proxy commands work as they do with `ssh`.
- **Split view.** Up to six sessions or files side by side, each pane with its own
  tabs. Drag tabs between panes, or to an edge to split.
- **Files.** Browse, find, upload and download. Read Markdown, PDF, images and code
  in a tab.
- **Git changes.** Changed files are coloured and ignored ones greyed out. Open a
  file to see the last commit next to what it is now.
- **Images for your agent.** Paste a screenshot into the terminal, or drop a file on
  it. Lomus uploads it and types the path.
- **Workspaces.** Keep each project's tabs and splits together, and open a workspace
  in its own window. They come back when you start Lomus again.
- **This computer too.** Run sessions on your own Mac, Windows or Linux machine the same
  way. On Windows, choose PowerShell, Command Prompt or Git Bash.
- **Made for slow links.** Output is compressed, and opening a folder takes about one
  round trip.

### See what the agent changed

![The last commit and the current file side by side](docs/images/changes.png)

### Start one in the right folder

![Choosing an agent, a name and a folder for a new session](docs/images/new-session.png)

## Install

Download the file for your system from
[Releases](https://github.com/HoangLuu871/lomus/releases), or
[build it yourself](#build-from-source) if there is none for it yet.

| System | File | How |
|---|---|---|
| macOS | `.dmg` | Open it and drag Lomus to Applications |
| Windows | `-installer.exe` | Run it |
| Debian, Ubuntu | `.deb` | `sudo apt install ./lomus*.deb` |
| Fedora | `.rpm` | `sudo dnf install ./lomus*.rpm` |
| Other Linux | `.AppImage` | `chmod +x lomus*.AppImage`, then run it |

The packages are not signed with a developer certificate yet, so the system warns
you the first time:

- **macOS**: open Lomus once, then go to System Settings → Privacy & Security and
  choose **Open Anyway**.
- **Windows**: choose **More info**, then **Run anyway**.

**Updates**

Lomus tells you when there is a new version. Click **Update**, then **Restart**. Your
tabs come back, and your sessions keep running meanwhile. **Settings** has
**Check for updates**. If you installed the `.deb` or `.rpm`, Lomus opens the download
page instead, and you install the new package the same way as the first.

**What you need**

- On your computer: the `ssh` command. macOS, Windows 10 and later, and most Linux
  systems have it.
- On the server: SSH with SFTP, on 64-bit Intel or ARM Linux or macOS. No admin
  rights are needed.
- The agents you want to use, installed on the server.

## Use

1. **Connect.** Click a host in the sidebar. Hosts from `~/.ssh/config` are already
   there; **+** at the top adds another.
2. **Start a session.** Click **+** beside the host, pick Claude, Codex, Pi or a plain
   shell, and choose a folder.
3. **Work on something else.** When an agent needs an answer, it appears under
   **Needs you**. Click it to go there.
4. **Close Lomus whenever you like.** Sessions keep running until you end them, or
   until the server restarts.

| Do this | macOS | Windows, Linux |
|---|---|---|
| Split right | ⌘D | Ctrl+Shift+D |
| Split down | ⇧⌘D | Ctrl+Shift+E |
| Zoom in, out, reset | ⌘+ ⌘− ⌘0 | Ctrl+ Ctrl− Ctrl+0 |
| Open a link in a terminal | ⌘-click | Ctrl+click |
| Select text while an agent uses the mouse | ⌥-drag | Shift+drag |

Text that an agent copies on the server goes to your computer's clipboard.

**Forward a port.** To open a dev server that runs on the server, use **Forward a
port…** in the host's **⋯** menu and pick its port. It gets a row under the host; click
that to open it in your browser. Only your computer can reach it, and it comes back
when you connect again.

Closing a tab only hides a session. To end one, use its **⋯** menu.

### What Lomus puts on your server

A small helper in `~/.lomus/bin/lomus`, kept up to date when you connect. It runs the
sessions, and you can use it from any other SSH client:

    ~/.lomus/bin/lomus list
    ~/.lomus/bin/lomus attach work-1    # ctrl+] leaves it running

Images and files you add to a session go to `~/.lomus/uploads`. To remove everything,
end your sessions and delete `~/.lomus`.

Sessions on your own computer use the same helper and folder. On Windows it is
`.lomus\bin\lomus.exe` in your user folder, and needs Windows 10 1809 or later.

## Build from source

Needs Go 1.26, Node 22 and the Wails CLI:

    go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0

    wails3 task darwin:package:dmg:universal    # on macOS
    wails3 task windows:package                 # needs NSIS
    wails3 task linux:package                   # AppImage, deb and rpm

Results go to `bin/`. On GitHub, `.github/workflows/build.yml` runs the tests on every
push to `main`, and builds all three when started by hand. A `v*` tag also publishes them as a
release, with the notes in `docs/releases`. To make one, write the notes, run
`wails3 task version:set VERSION=1.2.3`, commit, and push the tag `v1.2.3`. Lomus finds
it and offers it to its users.

## Develop

    wails3 dev                                  # run with live reload
    go generate ./internal/helper               # build the helper for servers
    go test ./internal/...                      # unit tests

    docker build -t lomus-test-sshd testdata/sshd
    LOMUS_SSH_TEST=1 go test ./internal/...     # against a real SSH server

`LOMUS_SSH_CONFIG` and `LOMUS_CONFIG_DIR` point Lomus at other files, so you can try
things without touching your own SSH setup.

- `internal/sshx`: SSH config, sign-in, host keys, connections
- `internal/agents`: finds agents and reads their state from the screen
- `internal/session`: keeps terminals running on a server; one process per session,
  serving a Unix socket in `/tmp/lomus-<uid>`, or in `~/.lomus/run` on Windows
- `internal/winpty`: terminals on Windows
- `internal/hostlink`: one lasting conversation with the helper, for files and git
- `cmd/lomus-host`: the helper; `internal/helper` embeds its builds
- `internal/app`: what the window calls: hosts, sessions, terminals, files. Work on a
  host is done by sh scripts; `native.go` does the same for Windows, which has no sh
- `frontend/src`: the window

Agent states are read from on-screen text. When an agent changes its interface,
update `Classify` in `internal/agents/agents.go` and add the new screen to its test.

## License

[MIT](LICENSE)
