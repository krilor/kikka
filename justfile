# initialize the project
init:
    mise install
    prek init

# run the harness in a network namespace
[positional-arguments]
run *args:
    #!/usr/bin/env bash
    set -euo pipefail
    export HTTP_PROXY=http://127.0.0.1:3128 HTTPS_PROXY=http://127.0.0.1:3128
    export http_proxy="$HTTP_PROXY" https_proxy="$HTTPS_PROXY"
    export NO_PROXY=localhost,127.0.0.1 no_proxy=localhost,127.0.0.1
    export NODE_USE_ENV_PROXY=1 NODE_EXTRA_CA_CERTS="$HOME/.mitmproxy/mitmproxy-ca.pem"
    unset ALL_PROXY all_proxy
    exec ./sandbox.sh --port 3128 . -- go run ./cmd/kikka "$@"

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
