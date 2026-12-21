# initialize the project
init:
    mise install
    prek init

# run the harness in the sandbox
[positional-arguments]
run *args:
    #!/usr/bin/env bash
    set -euo pipefail
    exec ./sandbox.sh --proxy 3128 . -- go run ./cmd/kikka "$@"

# install kikka, sandkasse, and proxy to ~/.local
install:
    #!/usr/bin/env bash
    set -euo pipefail
    addon_dir="${XDG_CONFIG_HOME:-$HOME/.config}/kikka/mitmproxy"
    mkdir -p -- "$HOME/.local/bin" "$addon_dir/allowed_hosts.d"
    install -m 755 sandbox.sh "$HOME/.local/bin/sandkasse"
    install -m 755 proxy.sh "$HOME/.local/bin/proxy"
    install -m 644 config/mitmproxy/{deny,gh_token}.py "$addon_dir"
    install -m 644 config/mitmproxy/allowed_hosts.d/defaults "$addon_dir/allowed_hosts.d/defaults"
    go build -o "$HOME/.local/bin/kikka" ./cmd/kikka

# run tests
test:
    go test ./...

# lint all-the-things
lint:
    pre-commit run --all-files

# start the host proxy on loopback
[positional-arguments]
proxy *args:
    #!/usr/bin/env bash
    exec ./proxy.sh "$@"

sandkasse:
    ./sandbox.sh --proxy 3128 .
