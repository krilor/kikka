# initialize the project
init:
    mise install
    prek init

# run the harness in the sandbox
[positional-arguments]
run *args:
    #!/usr/bin/env bash
    set -euo pipefail
    exec ./sandbox.sh --proxy 3128 . -- env KIKKA_LAUNCHER=just go run ./cmd/kikka "$@"

# install kikka, sandkasse, and proxy to ~/.local
install:
    #!/usr/bin/env bash
    set -euo pipefail
    addon_dir="${XDG_CONFIG_HOME:-$HOME/.config}/kikka/mitmproxy"
    mkdir -p -- "$HOME/.local/bin" "$addon_dir/allowed_hosts.d"
    install -m 755 sandbox.sh "$HOME/.local/bin/sandkasse"
    install -m 755 proxy.sh "$HOME/.local/bin/proxy"
    install -m 644 config/mitmproxy/{deny,credentials}.py "$addon_dir"
    rm -f "$addon_dir/gh_token.py"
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

llama:
    #!/usr/bin/env bash
    set -euo pipefail
    llama serve \
        -hf unsloth/Qwen3.5-0.8B-GGUF:Q4_K_M \
        -t $(nproc) \
        -ngl 99 \
        -fa on \
        -ctk q4_0 -ctv q4_0 \
        -c 4096 \
        -b 2048 -ub 1024 \
        --reasoning off \
        --host 127.0.0.1 \
        --port 9931


# start the sandbox
sandkasse:
    ./sandbox.sh --proxy 3128 .

# update vendored external dependencies
sync:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p './internal/openapi' './internal/copilot'

    curl https://raw.githubusercontent.com/openai/openai-openapi/refs/heads/main/openapi.yaml -o "./internal/openapi/openapi.yaml"

    curl https://raw.githubusercontent.com/github/docs/refs/heads/main/data/tables/copilot/models-and-pricing.yml -o "./internal/copilot/models-and-pricing.yml"

gen:
    #!/usr/bin/env bash
    set -euo pipefail
    oapi-codegen -generate types -o ./internal/openapi/models.gen.go \
        -config ./internal/openapi/oapi-codegen.yaml \
        ./internal/openapi/openapi.yaml
