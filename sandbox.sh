#!/usr/bin/env bash
set -euo pipefail

die() {
    printf 'sandbox: %s\n' "$*" >&2
    exit 1
}

usage() {
    printf 'Usage: %s [--proxy PORT] [--port PORT]... DIR [DIR ...] [-- COMMAND [ARG ...]]\n' "$0"
}

ports=()
proxy_port=
directories=()
while (($#)); do
    case $1 in
        --port|--proxy)
            [[ ${2-} =~ ^[0-9]{1,5}$ ]] || die "$1 requires a TCP port from 1 to 65535"
            port=$((10#$2))
            ((port >= 1 && port <= 65535)) || die "$1 requires a TCP port from 1 to 65535"
            if [[ $1 == --proxy ]]; then
                [[ -z $proxy_port ]] || die '--proxy can only be specified once'
                proxy_port=$port
            else
                for existing in "${ports[@]}"; do
                    [[ $port != "$existing" ]] || die "duplicate port: $port"
                done
                ports+=("$port")
            fi
            shift 2
            ;;
        --)
            shift
            (($#)) || die '-- requires a command'
            break
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        -*)
            die "unknown option: $1"
            ;;
        *)
            [[ -d $1 ]] || die "not a directory: $1"
            directory=$(realpath -- "$1")
            directories+=("$directory")
            shift
            ;;
    esac
done
((${#directories[@]})) || die 'at least one directory is required'

proxy_options=()
if [[ -n $proxy_port ]]; then
    # Reuse an explicit forward if it already covers the proxy.
    proxy_forward=$proxy_port
    for port in "${ports[@]}"; do
        if [[ $port == "$proxy_port" ]]; then
            proxy_forward=
            break
        fi
    done
    if [[ -n $proxy_forward ]]; then
        ports+=("$proxy_forward")
    fi

    proxy_url="http://127.0.0.1:$proxy_port"
    ca_bundle=/etc/ssl/certs/ca-certificates.crt
    proxy_options=(
        --ro-bind-try "$HOME/.mitmproxy/mitmproxy-ca.pem" "$ca_bundle"
        --setenv HTTP_PROXY "$proxy_url"
        --setenv HTTPS_PROXY "$proxy_url"
        --setenv http_proxy "$proxy_url"
        --setenv https_proxy "$proxy_url"
        --setenv NO_PROXY "localhost,127.0.0.1"
        --setenv no_proxy "localhost,127.0.0.1"
        --unsetenv ALL_PROXY
        --unsetenv all_proxy
        --setenv NODE_USE_ENV_PROXY 1
        --setenv NODE_EXTRA_CA_CERTS "$ca_bundle"
        --setenv CURL_CA_BUNDLE "$ca_bundle"
    )
fi

for port in "${ports[@]}"; do
    if ! timeout 2 /bin/bash -c 'exec 3<>"/dev/tcp/127.0.0.1/$1"' bash "$port" 2>/dev/null; then
        die "no TCP listener on host 127.0.0.1:$port"
    fi
done

state_home=${XDG_STATE_HOME:-${XDG_STATE_DIR:-$HOME/.local/state}}
[[ $state_home == /* ]] || die 'XDG state directory must be an absolute path'
state_dir="$state_home/kikka"
mkdir -p -m 700 -- "$state_dir"

mounts=()
for directory in "${directories[@]}"; do
    mounts+=(--bind "$directory" "$directory")
done

host_socket_dir=
bridges=()
if ((${#ports[@]})); then
    command -v socat >/dev/null || die 'socat is required to forward ports'
    [[ ${XDG_RUNTIME_DIR-} == /* && -d $XDG_RUNTIME_DIR ]] ||
        die 'port forwarding requires XDG_RUNTIME_DIR to point to an existing absolute directory'
    host_socket_dir=$(mktemp -d -- "$XDG_RUNTIME_DIR/kikka.XXXXXXXX")

    cleanup() {
        local pid port
        for pid in "${bridges[@]}"; do
            kill "$pid" 2>/dev/null || true
        done
        for pid in "${bridges[@]}"; do
            wait "$pid" 2>/dev/null || true
        done
        for port in "${ports[@]}"; do
            rm -f -- "$host_socket_dir/$port.sock"
        done
        rmdir -- "$host_socket_dir"
    }
    trap cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM

    for port in "${ports[@]}"; do
        socket="$host_socket_dir/$port.sock"
        (
            cd -- "$host_socket_dir"
            exec socat "UNIX-LISTEN:$port.sock,mode=0600,fork" "TCP4:127.0.0.1:$port" >/dev/null 2>&1
        ) &
        bridge=$!
        bridges+=("$bridge")
        for ((attempt = 0; ; attempt++)); do
            kill -0 "$bridge" 2>/dev/null || die "host bridge for port $port failed to start"
            [[ -S $socket ]] && break
            ((attempt < 100)) || die "timed out waiting for host bridge on port $port"
            sleep 0.05
        done
    done
    mounts+=(--ro-bind "$host_socket_dir" "$host_socket_dir")
fi

bwrap --die-with-parent \
    --unshare-all \
    --ro-bind /usr /usr \
    --ro-bind /bin /bin \
    --ro-bind /lib /lib \
    --ro-bind-try /lib64 /lib64 \
    --ro-bind /etc /etc \
    --ro-bind-try /opt /opt \
    --dev-bind /dev/null /dev/null \
    --dev-bind /dev/urandom /dev/urandom \
    --dev-bind /dev/zero /dev/zero \
    --ro-bind-try "$HOME/.kikka/skills" "$HOME/.kikka/skills" \
    --ro-bind-try "$HOME/.agents/skills" "$HOME/.agents/skills" \
    --ro-bind-try "$HOME/.local" "$HOME/.local" \
    --ro-bind-try "$HOME/go/pkg/mod" "$HOME/go/pkg/mod" \
    --bind-try "$HOME/.cache" "$HOME/.cache" \
    --ro-bind-try /home/linuxbrew/.linuxbrew /home/linuxbrew/.linuxbrew \
    --proc /proc \
    --tmpfs /tmp \
    --setenv XDG_STATE_HOME "$state_home" \
    "${proxy_options[@]}" \
    --bind-try "$HOME/.pi" "$HOME/.pi" \
    "${mounts[@]}" \
    --bind "$state_dir" "$state_dir" \
    --chdir "${directories[0]}" \
    /bin/bash -c '
        set -euo pipefail
        socket_dir=$1
        shift
        while [[ $1 != -- ]]; do
            port=$1
            shift
            socat "TCP4-LISTEN:$port,bind=127.0.0.1,reuseaddr,fork" "UNIX-CONNECT:$socket_dir/$port.sock" >/dev/null 2>&1 &
            bridge=$!
            for ((attempt = 0; ; attempt++)); do
                if ! kill -0 "$bridge" 2>/dev/null; then
                    echo "sandbox: bridge for port $port failed to start" >&2
                    exit 1
                fi
                if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
                    break
                fi
                if ((attempt >= 100)); then
                    echo "sandbox: timed out waiting for bridge on port $port" >&2
                    exit 1
                fi
                sleep 0.05
            done
        done
        shift
        if (($#)); then
            exec "$@"
        fi
        PS1="(sandbox) \w \$ " exec /bin/bash --norc -i
    ' bash "$host_socket_dir" "${ports[@]}" -- "$@"
