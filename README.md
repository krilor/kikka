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
through mitmproxy. The proxy obtains the GitHub token with `gh auth token` and
adds it as a bearer token when forwarding requests to `api.githubcopilot.com`.
The Go client does not read or manage tokens. Requests go to
`/chat/completions` for models that serve it, otherwise to `/responses`. Models
that declare no endpoints are not listed, and models that serve neither endpoint
are listed but cannot be selected.

[pi-copilot]:
  https://github.com/earendil-works/pi/blob/main/packages/ai/src/providers/github-copilot.ts

## Usage

```sh
just mitmproxy
just run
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

## Sandbox

Bubblewrap and mitmproxy is used to create a isolated sandbox. Only required
files are are added, and mostly using ro-binds. There is not network egress.
HTTP and HTTPS traffic must be directed via HTTP proxy. mitmproxy is used to
allowlist hosts. The proxy allows only HTTPS requests to hosts listed in
`config/mitmproxy/allowed_hosts`. The proxy is exposed to the sandbox as a
socket. A socat bridge creates a listener on the expected port (8080).

### Mitmproxy

Install with brew, start and add certs to system store

```bash
brew install --cask mitmproxy

# start once to generate ca certs
mitmdump & sleep 1 && kill $!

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
