# initialize the project
init:
    mise install
    prek init

# run the harness in the sandbox
[positional-arguments]
run *args:
    #!/usr/bin/env bash
    set -euo pipefail
    exec ./sandbox.sh --port 3128 . -- go run ./cmd/kikka "$@"

# install kikka and sandkasse to ~/.local
install:
    cp sandbox.sh "$HOME/.local/bin/sandkasse"
    go build -o "$HOME/.local/bin/kikka" ./cmd/kikka

# run tests
test:
    go test ./...

# lint all-the-things
lint:
    pre-commit run --all-files

# start the host proxy on loopback
proxy:
    mitmproxy --listen-host 127.0.0.1 --listen-port 3128 --scripts config/mitmproxy/gh_token.py

sandkasse:
    ./sandbox.sh --port 3128 .
