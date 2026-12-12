# Tool quirks

Behaviors of the tools on this machine that cost retries when they were not known. Read the section of a tool when it misbehaves; each line came from the learning loop with evidence.

## Orca

- **Antigravity workers use Orca's own accounts** (Settings → Accounts → Antigravity), not the `agy` CLI login in `~/.gemini`. "Antigravity requires sign-in" is fixed there, by the user.
- **Second opinion from another provider:** Gemini CLI does not work (Google dropped it for individual accounts); Antigravity headless needs the full path of the binary and in read-only mode cannot run commands, so it gets a dossier with the evidence already gathered; Codex works with access to the repos.
- **Antigravity has no Playwright** for its scratch scripts ("Cannot find module 'playwright'"): render SVG to PNG with Edge headless.
- **Orca and Claude Desktop crash under memory pressure:** all their processes go down at once and cut every worker. With Docker and WSL up there were 1.7 GB free. Before a large fan-out, check free memory and suggest closing Docker.
- **A resumed session takes the profile selected at that moment**, not the one it started with: after a limit or a restart, check the account before continuing.

## Claude Desktop

- **Browser pane hidden:** `requestAnimationFrame` does not fire, so screenshots and `javascript_tool` time out and the page looks frozen. It is not a bug of the app: show the pane before measuring, capturing or sending keys. `find` needs a `read_page` first.
- **`preview_start`** reads the `.claude/launch.json` of the parent folder, not the open project's, and the harness overrides `PORT`: add the project's entry there.
- **claude.ai connectors** (Canva, Drive, Artifact) load only when the session starts: if one is missing after a network cut or a limit, open a new session. The same for "Prompt is too long": new session with a summary.
- **Link to a session** asked from a project thread: give the web link, not `claude://`, which only opens in the desktop app.
- **Drive connector** uploads only content embedded in the conversation: DOCX and PDF do not go through, and automating Windows' upload dialog with computer use does not finish either. Leave the files in a local folder and ask the user to upload them; once, 30 calls ended in an empty folder.

## Claude Code

- **Subagent worktrees** (`isolation: worktree`) start from the initial commit of `main`, not from the current branch, and fail with "not in a git repository" if the cwd is not the repo. Check the base before the subagent writes.
- **A dev server launched with `run_in_background`** marked "killed" when the task times out is still alive: check the port before relaunching.
- **Background tasks die at 2 hours**, and the agent cannot extend them. When the user will look at a dev server with hot reload or a long-lived tool (a whiteboard) for hours, say so when launching it and offer to run it in a terminal of the user's own in Orca (`orca terminal create --keep-open`); in-memory state is lost at the cut.

## Windows and local toolchains

- **Port scans** from the corporate laptop (even of the local network) trigger security alerts that reach the user. Do not scan or schedule sweeps without asking.
- **Gradle** "Unable to establish loopback connection": `_JAVA_OPTIONS=-Djdk.net.unixdomain.tmpdir=C:/tmp` (short path for the unix socket).
- **`ruff format`** also formats Python blocks inside Markdown: run the CI gates locally after editing a README.
- **Renaming a project folder:** the lock is usually the cwd of the agent's own shells; move them out before `Rename-Item`.
- **Fonts installed per user** do not survive a restart: install them for all users (needs admin).
- **Throwaway worktrees** do not go inside the session scratchpad: the long path makes `git worktree remove` fail with "Filename too long".
