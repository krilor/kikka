# KIkka

This is my own AI harness playground. It is a place where I learn and experiment
around the basics of AI/agentic engineering.

The harness..

* is written in go
* has one inference provider Github (copilot)
* is a tui based on libs from [charm.land](https://charm.land/)
* is minimal
* logs all model and tool calls for inspection

The harness is a direct interface for API calls, allowing the user to modify
system and user messages. It's highly manual and has a single tool: `bash`,
which runs a command in the directory the harness was started from. Commands run
automatically, without approval, so start the harness somewhere you are
comfortable letting the model work.

## GitHub Copilot access

Kikka uses direct API access, based on the [implementation in pi][pi-copilot],
with the token obtained by calling `gh auth token`. The token is used as-is as a
bearer token against `api.githubcopilot.com`. Requests go to `/chat/completions`
for models that serve it, otherwise to `/responses`. Models that declare no
endpoints are not listed, and models that serve neither endpoint are listed but
cannot be selected.

[pi-copilot]:
  https://github.com/earendil-works/pi/blob/main/packages/ai/src/providers/github-copilot.ts

## Usage

```sh
just run                           # needs `gh auth login`
just run -model claude-sonnet-5.5  # preselect another model in the picker
```

On start you pick a model (default `gpt-6-luna`) from the ones served by
`/chat/completions` or `/responses`. `/model` switches later.

The conversation is shown with numbered messages. Type a message and press
Enter to send it. When the model calls `bash`, the command runs right away
(2 minute timeout, output truncated to the last 30 kB), its output is sent back
and the loop continues until the model answers without a tool call. Esc cancels
a running request or command. Type `/help` for commands to edit the system
message (`/system`), edit any message (`/edit N`), `/undo` and `/retry`.

Every model request/response (raw bodies) and tool call/result is appended to a
JSON lines file in `$XDG_STATE_HOME/kikka/logs` (default
`~/.local/state/kikka/logs`), see `-log-dir`. Use `/log` to see the path.

## License

All code and scripts as well as code examples and snippets in documentation are
licensed under [Zero-Clause BSD](./LICENSE-0BSD). This means you can copy and
use it however you want 🥳 - no strings attached. Documentation and the rest of
the repository is licensed under
[Creative Commons Attribution 4.0 International](./LICENSE-CC-BY-4.0). This
means you can copy, redistribute and adapt it, but it requires attribution.
