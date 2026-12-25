# KIkka

This is my own AI harness playground. It is a place where I learn and experiment
around the basics of AI/agentic engineering.

The harness..

* is written in go
* uses GitHub Copilot for chat and optionally local llama for tool call titles
* is a tui based on libs from [charm.land](https://charm.land/)
* is minimal
* captures structured harness logs and optional model and tool traces

The harness is a direct interface for API calls, allowing the user to modify
system and user messages. It offers two tools: `bash` runs commands in the
directory where the harness started, and `minion` delegates tasks to a
sub-agent. Commands run automatically, without approval, so start the harness
somewhere you are comfortable letting the model work.

Every tool call, including commands run by minions, must declare its `intent`:
`discovery` to inspect or gather information, `edit` to make changes,
`verification` to check results, or `review` to examine changes for issues.
Intent appears in the transcript and does not change permissions or require
approval. Pending calls saved without an intent must be reissued before they can
run.

## GitHub Copilot access

Kikka uses direct API access, based on the [implementation in pi][pi-copilot],
through mitmproxy. The proxy obtains the GitHub token with `gh auth token` and
adds it as a bearer token when forwarding requests to `api.githubcopilot.com`.
The Go client does not read or manage tokens. Requests go to
`/responses` when the model serves it. For models that only serve
`/chat/completions`, the client translates the Responses-format conversation at
the API boundary. Models that declare no endpoints are not listed. Models that
serve neither endpoint are listed but cannot be selected.

[pi-copilot]:
  https://github.com/earendil-works/pi/blob/main/packages/ai/src/providers/github-copilot.ts

## Usage

```sh
just proxy  # keep running in a separate terminal
just run
```

The proxy allows HTTPS only to listed hosts and adds the Copilot token when
forwarding to GitHub Copilot. `just install` installs the `proxy` command in
`~/.local/bin`. To allow additional hosts for the installed proxy, add a separate
file (for example, `local`) to `$XDG_CONFIG_HOME/kikka/mitmproxy/allowed_hosts.d`
(default `~/.config/kikka/mitmproxy/allowed_hosts.d`). For `just proxy`, use
[`config/mitmproxy/allowed_hosts.d`](./config/mitmproxy/allowed_hosts.d) in the
checkout instead. Use one exact hostname per line; blank lines and lines
starting with `#` are ignored. Restart the proxy to pick up changes.
Reinstalling updates only the `defaults` file in the installed allowlist.

Run `proxy --no-scripts` (or `just proxy --no-scripts`) to start without any
scripts, including host filtering and Copilot authentication. This uses a
temporary mitmproxy configuration directory and a fresh CA, so clients that
trust your usual mitmproxy CA will not automatically trust this instance.

On startup, choose a main model and a minion model from the ones served by
`/chat/completions` or `/responses`. `/model` opens the interactive picker for
the main model; passing an ID switches directly.

The conversation is shown with numbered rows. Each new row shows a local
completion time and an elapsed duration. For prompts, that is the time spent in
the composer before submission; for assistant replies and tool call rows, it is
the model request time. Tool results show how long the command ran. Assistant
text starts expanded; tool calls and results start collapsed. When an assistant
reply includes both text and tool calls, each appears on its own row. Model
usage appears once per response on its row header, even when collapsed:
`1.45k(78%)/145` means 1,450 input tokens, 78% reported cached, and 145 output
tokens. When Copilot provides billing details, the metric also shows the cost in
cents (for example, `0.25¢`). The top bar totals reported tokens and costs
across the session, including minions and retried or deleted replies. Totals
survive resume and reset with `/clear`. Local summaries for collapsed tool call
titles are off by default. To enable them, start `just llama` in a separate
terminal and launch Kikka with an explicit port forward and model:

```sh
./sandbox.sh --proxy 3128 --port 9931 . -- go run ./cmd/kikka \
  --summary-model=unsloth/Qwen3.5-0.8B-GGUF:Q4_K_M
```

Only the tool name and a bounded excerpt of its arguments go to llama at
`127.0.0.1:9931`, not the conversation or tool output. Summaries are
display-only: they never delay tool execution or go to Copilot. If a summary
request fails or times out after 60 seconds, the original title stays.

From an empty composer,
press ↑ to select the newest row, then use ↑/↓ to browse or Page Up /
Page Down to move a page at a time. Space toggles the selected assistant or
tool message, `dd` deletes
the selected message, and `i` loads its text into the editor (tool call rows
are not editable). `o` / `O` opens a blank editor to
insert a user message below / above the selection without sending a request.
`cc` clears the selected message in the editor. Press Enter to save or Esc to
cancel. Tool calls and their results stay together when inserting or deleting.
Press Esc or ↓ past the newest message to return to the composer. Expanded
replies are rendered as Markdown with Glamour; set
`GLAMOUR_STYLE=light` for a light terminal.
Type a message and press Enter to send it. The status line counts elapsed
seconds while waiting for the model. When the model calls `bash`, the command
runs right away (2 minute timeout, output truncated to the last 30 kB).
Stdout, stderr, and the exit status are returned separately in `<stdout>`,
`<stderr>`, and `<exit_code>` sections. The loop continues until the model
answers without a tool call. At startup, Kikka checks the OS release and looks
up a small set of commands on `PATH`, probing their versions when possible.
This non-exhaustive snapshot is included in the bash tool description sent to
the model and shown by `/tools`. Only launch Kikka with a trusted `PATH`.

Bash calls with `intent: edit` also return a `<diagnostics>` section. If
`gopls` is on `PATH` and Kikka finds a `go.mod` in or below the working
directory at startup, it starts a local gopls session on a private Unix socket.
Kikka uses Git status to open existing unstaged and untracked Go files at
startup, then compares their contents before and after each edit. It waits up to
five seconds after the command for fresh feedback on changed Go documents,
without replacing the command's output or exit status. Main-agent and minion
edits share the session and run one at a time while diagnostics are enabled.
Other bash intents do not request diagnostics. Use `/lsp` to see the
connection status and the documents Kikka is tracking, including their
versions, hash prefixes, and last diagnostic reports. The command displays
the last known state without rescanning Git.
Use `/diagnostics` to preview findings for the current versions of tracked
files. Press `y` to send the preview to the model, or `n`, `Esc`, or Enter
to keep it local.

Esc cancels a running request or command. Type `/help` for commands
to edit the system message (`/system`), edit message text (`/edit N`), `/undo`
and `/retry`. The built-in prompts are Markdown files with front matter in
[`prompts/`](./prompts), embedded at build time. The body of `system.md` is the
initial developer message unless you pass `--system` or resume a saved session.

At startup, Kikka reads `.AGENTS.md` from the current working directory, if
present. It sends non-blank contents as a separate `developer` message before
the conversation history on every model request. The file is wrapped in a
`<section-agent-md>` tag. The message overview shows the developer instructions
(system prompt, sandbox notice, project instructions, final-review reminder,
and enabled skills) before the conversation. The sandbox notice and final-review
reminder are labeled `[developer · sandbox]` and `[developer · final-review]`,
without source paths. The `.AGENTS.md` contents appear
under a `[developer · .AGENTS.md]` heading; these instruction messages are not
editable conversation rows or saved in the session. Project instructions do not
change `/system`. Restart Kikka to pick up edits.
Only launch Kikka in directories whose `.AGENTS.md` you trust: the model can
act on those instructions using the automatically executed `bash` tool.

If `prek` is on `PATH` at startup and the working directory contains a
`.pre-commit-config.yaml` or `.pre-commit-config.yml` file, Kikka adds a developer
message asking the agent to run `prek run --hide-status passed --hide-status skipped`
as a final review step after changing files.

On exit, Kikka saves the conversation, its timings and tool summaries, the
selected models, system message, and any unsent message in the composer. Older
rows without recorded timings are shown without them. It prints a command such
as `kikka --resume ID`
(or `just run --resume ID` if started with `just run`). Run it from the same
working directory to continue. Sessions live in `$XDG_STATE_HOME/kikka/sessions`
(default `~/.local/state/kikka/sessions`). Pending tool calls do not run on
resume; use `/retry` if you want to run them.

Press `Ctrl+L` to open the live log pane from anywhere in the harness. Use the
arrow keys or Page Up / Page Down to scroll, and `Esc` or `Ctrl+L` to return.
The default level is INFO (blue), with WARN in yellow and ERROR in red. INFO
records surface user-relevant events, such as adding the final-review developer
prompt when `prek` and a config are detected.

Use `-log-level debug` to include detailed traces, including raw Copilot
request and response bodies, tool arguments, and tool output. These may contain
sensitive conversation or command data. The log pane shows recent records and
truncates long entries; the full structured JSON lines go to
`$XDG_STATE_HOME/kikka/logs` (default `~/.local/state/kikka/logs`). Use `/log`
to see the current file path, or `-log-dir` to change the directory. Records have
a UTC timestamp, level, message, and event-specific fields such as `duration_ms`.

## Agent Skills

Kikka discovers local [Agent Skills](https://agentskills.io/specification) at
startup. Put each skill in its own directory with a `SKILL.md` containing YAML
frontmatter with `name` and `description`, followed by Markdown instructions.
Kikka scans immediate subdirectories of these locations, in priority order:

1. `./.kikka/skills/`
2. `./.agents/skills/`
3. `~/.kikka/skills/`
4. `~/.agents/skills/`

For example, `./.agents/skills/code-review/SKILL.md` could contain:

```markdown
---
name: code-review
description: Review a patch for regressions and missing tests.
---
Inspect the diff and report findings with file and line references.
```

The first valid skill with a given name wins. Invalid files are skipped, and
name collisions and nonstandard metadata appear as warnings in the log pane
(`Ctrl+L`). Restart Kikka to refresh the catalog.

When skills are available, Kikka shows a checklist before model selection.
Every skill starts checked, even when resuming. Use ↑/↓ to move, Space to
uncheck or recheck a skill, and Enter to confirm. Use `/skills` to review your
selection later. Skills with `disable-model-invocation: true` are excluded
from the checklist and catalog.

The main agent and minions see only the names, descriptions, and absolute
paths of checked skills. They read `SKILL.md` through `bash` when a skill is
relevant and load supporting files only as needed. Unchecking a skill does
not block filesystem access or remove instructions from existing history.

Install and use only skills you trust: they can instruct the model to run
commands. Use `--no-project-skills` to omit the working directory's skills
from discovery. This does not block `bash` from reading project files, disable
`.AGENTS.md`, or remove skill instructions already in a resumed conversation.
The sandbox mounts the two home skill directories read-only if present.

## Minions

Minions are sub-agents that run on the model you select for delegated work.
They start with a task prompt, not the parent transcript. They share the
parent's system instructions, sandbox notice, `.AGENTS.md`, skill catalog,
working directory, and `bash` tool, but cannot delegate in turn. Concurrent
minions can change the same files, so avoid assigning overlapping edits.

The `minion` tool takes a `prompt` and a `mode`:

* `blocking`: the main agent waits for the minion's final reply, which is
  returned as the tool result.
* `eager`: the tool immediately acknowledges that the minion started. When the
  minion finishes, its report is included in the next request to the main
  model. If the main agent is idle, this waits for the next user interaction
  that sends a request.
* `lazy`: the tool also starts the minion in the background. Before ending the
  turn, the main agent waits for all background minions, including eager ones.
  If reports came in after the last main request, the harness asks the main
  model for a fresh reply incorporating them before showing a final answer.

The sidebar lists the main session and its minions, newest first under the
main session. It shows each minion's status and declared intent, and the main
session's status and current tool intent, if any. Press `Ctrl+G` (even while the
parent is busy), or enter `/minions`, to focus the tree. On narrow terminals,
the tree opens full-screen. Select a session with ↑/↓ and press Enter to open
it. Minion transcripts are live and read-only, with the task prompt, replies,
and bash calls and results. From a minion, press Esc to focus the tree again
or `Ctrl+G` to go straight back to the main session. Browsing does not pause or
cancel either conversation. Minion transcripts are not saved for `--resume`.

At most four background minions run at once. Each minion has a ten-minute
limit and can make up to twenty model requests. Esc cancels active work;
clearing or exiting cancels background minions and discards undelivered reports.

## Model picking

On startup and after `/clear`, select the main model first, then the minion
model. Pick a faster, cheaper model for minions. Use `--model` and
`--minion-model` to change the preselected defaults (both `gpt-6-luna`).
When resuming, the saved models are preselected if available.

## Sandbox

By default, Kikka sends `prompts/sandbox.md` as a separate `developer` message
before the conversation history on requests from both the main agent and
minions. The notice is not part of the bash tool description. If you launch
Kikka outside the sandbox, pass `--no-sandbox` to omit the message. The flag
does not change isolation.

`sandbox.sh` runs Bubblewrap (`bwrap`) in a separate network namespace. The
directories you pass are mounted read-write, and the first is the starting
directory. With no command, it opens Bash with a `(sandbox)` prompt. Pass `--`
followed by a command and its arguments to run that command instead.

The sandbox creates and mounts the `kikka` state directory read-write so logs
persist on the host. It uses `XDG_STATE_HOME`, then `XDG_STATE_DIR`, then
`~/.local/state`, and sets both variables to the chosen path inside the sandbox.

```sh
./sandbox.sh --proxy 3128 --port 5432 . dir2
./sandbox.sh --port 5432 . -- psql -h 127.0.0.1 -p 5432
```

Each `--port` or `--proxy` requires a TCP service already listening on the host's
`127.0.0.1`. If any requested port is inactive, the sandbox does not start.
Port forwarding requires `socat` and `XDG_RUNTIME_DIR` set to an existing
absolute directory. The script creates a private subdirectory there with a
Unix socket for each port (for example, `3128.sock`) and removes it on exit.
Only that subdirectory is mounted for forwarding, keeping each service
reachable at the same loopback address and port inside the sandbox. Without
`--port` or `--proxy`, neither `socat` nor `XDG_RUNTIME_DIR` is required.
`socat` output is suppressed; the launcher still reports bridge startup failures.

`--proxy PORT` forwards that port and configures HTTP and HTTPS clients in the
sandbox to use `http://127.0.0.1:PORT`. You don't need a separate `--port` for
the proxy. Without `--proxy`, the launcher leaves proxy settings untouched.
`just run` and `just sandkasse` forward only `--proxy 3128` for mitmproxy.
The llama port is forwarded only when explicitly requested.

### Mitmproxy

Install with brew, start and add certs to system store

```bash
brew install --cask mitmproxy

# start once to generate ca certs
mitmdump --listen-port 3128 & sleep 1 && kill $!

# add to system store
sudo ln -s "$HOME/.mitmproxy/mitmproxy-ca-cert.pem" /usr/local/share/ca-certificates/mitmproxy.crt
sudo update-ca-certificates
```

## License

All code and scripts as well as code examples and snippets in documentation are
licensed under [Zero-Clause BSD](./LICENSE-0BSD). This means you can copy and
use it however you want 🥳 - no strings attached. Documentation and the rest of
the repository is licensed under
[Creative Commons Attribution 4.0 International](./LICENSE-CC-BY-4.0). This
means you can copy, redistribute and adapt it, but it requires attribution.
