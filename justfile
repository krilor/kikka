# initialize the project
init:
    mise install
    prek init

# run the harness in a network namespace
[positional-arguments]
run *args:
    #!/usr/bin/env bash
    set -euo pipefail
    runtime_dir="${XDG_RUNTIME_DIR:?XDG_RUNTIME_DIR must be set}/kikka"
    proxy_socket_path="$runtime_dir/proxy.sock"
    here="$(realpath .)"
    if [[ ! -S "$proxy_socket_path" ]]; then
        echo "Mitmproxy socket not found; start 'just mitmproxy' first" >&2
        exit 1
    fi
    bwrap --die-with-parent \
        --unshare-net \
        --unshare-all \
        --ro-bind /usr /usr \
        --ro-bind /bin /bin \
        --ro-bind /lib /lib \
        --ro-bind /lib64 /lib64 \
        --ro-bind /etc /etc \
        --ro-bind /opt /opt \
        --dev-bind /dev/null /dev/null \
        --dev-bind /dev/urandom /dev/urandom \
        --ro-bind "$HOME/.local/share/mise" "$HOME/.local/share/mise" \
        --ro-bind "$HOME/go/pkg/mod" "$HOME/go/pkg/mod" \
        --bind "$HOME/.cache" "$HOME/.cache" \
        --ro-bind "/home/linuxbrew/.linuxbrew" "/home/linuxbrew/.linuxbrew" \
        --bind "$HOME/.cache" "$HOME/.cache" \
        --ro-bind "$HOME/.mitmproxy/mitmproxy-ca.pem" "$HOME/.mitmproxy/mitmproxy-ca.pem" \
        --proc /proc \
        --tmpfs /tmp \
        --ro-bind "$proxy_socket_path" "$proxy_socket_path" \
        --bind "$HOME/.pi" "$HOME/.pi" \
        --bind "$here" "$here" \
        --setenv HTTP_PROXY http://127.0.0.1:8080 \
        --setenv HTTPS_PROXY http://127.0.0.1:8080 \
        --setenv http_proxy http://127.0.0.1:8080 \
        --setenv https_proxy http://127.0.0.1:8080 \
        --setenv NO_PROXY "localhost,127.0.0.1" \
        --setenv NODE_USE_ENV_PROXY 1 \
        --setenv NODE_EXTRA_CA_CERTS "$HOME/.mitmproxy/mitmproxy-ca.pem" \
        --setenv no_proxy "localhost,127.0.0.1" \
        --unsetenv ALL_PROXY \
        --unsetenv all_proxy \
        /bin/bash -c '
            set -euo pipefail
            proxy_socket_path=$1
            shift
            socat TCP-LISTEN:8080,bind=127.0.0.1,reuseaddr,fork "UNIX-CONNECT:$proxy_socket_path" &
            bridge=$!
            trap "kill $bridge 2>/dev/null || true; wait $bridge 2>/dev/null || true" EXIT
            trap "exit 130" INT
            trap "exit 143" TERM
            for attempt in {1..100}; do
                if (echo > /dev/tcp/127.0.0.1/8080) 2>/dev/null; then
                    go run ./cmd/kikka "$@"
                    exit
                fi
                if ! kill -0 "$bridge" 2>/dev/null; then
                    echo "Sandbox proxy bridge failed to start" >&2
                    exit 1
                fi
                sleep 0.05
            done
            echo "Timed out waiting for sandbox proxy bridge" >&2
            exit 1
        ' bash "$proxy_socket_path" "$@"

# run tests
test:
    go test ./...

# lint all-the-things
lint:
    pre-commit run --all-files


# expose mitmproxy through a private Unix socket
proxy:
    #!/usr/bin/env bash
    set -euo pipefail
    runtime_dir="${XDG_RUNTIME_DIR:?XDG_RUNTIME_DIR must be set}/kikka"
        proxy_socket_path="$runtime_dir/proxy.sock"
    if ! mkdir -m 700 "$runtime_dir"; then
        echo "Cannot create $runtime_dir; another proxy may be running" >&2
        exit 1
    fi
    bridge=""
    cleanup() {
        if [[ -n "$bridge" ]]; then
            kill "$bridge" 2>/dev/null || true
            wait "$bridge" 2>/dev/null || true
        fi
        rm -f "$proxy_socket_path"
        rmdir "$runtime_dir"
    }
    trap cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    socat "UNIX-LISTEN:$proxy_socket_path,mode=0600,fork" TCP:127.0.0.1:8080 &
    bridge=$!
    for attempt in {1..100}; do
        if [[ -S "$proxy_socket_path" ]] && kill -0 "$bridge" 2>/dev/null; then
            mitmproxy --listen-host 127.0.0.1 --listen-port 8080 \
                --scripts config/mitmproxy/gh_token.py
                #--scripts config/mitmproxy/deny.py
            exit
        fi
        if ! kill -0 "$bridge" 2>/dev/null; then
            echo "Mitmproxy socket bridge failed to start" >&2
            exit 1
        fi
        sleep 0.05
    done
    echo "Timed out waiting for mitmproxy socket" >&2
    exit 1
