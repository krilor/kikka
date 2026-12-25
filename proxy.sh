#!/usr/bin/env bash
set -euo pipefail

proxy_args=(--listen-host 127.0.0.1 --listen-port 3128)
load_credentials=true
load_deny=true
for arg in "$@"; do
    case $arg in
        --no-credentials) load_credentials=false ;;
        --no-deny) load_deny=false ;;
        *)
            printf 'Usage: %s [--no-credentials] [--no-deny]\n' "$0" >&2
            exit 2
            ;;
    esac
done

script_dir=$(cd -- "$(dirname -- "$0")" && pwd)
addon_dir="$script_dir/config/mitmproxy"
if [[ ! -d $addon_dir ]]; then
    addon_dir="${XDG_CONFIG_HOME:-$HOME/.config}/kikka/mitmproxy"
fi

if "$load_deny"; then
    proxy_args+=(--scripts "$addon_dir/deny.py")
fi
if "$load_credentials"; then
    proxy_args+=(--scripts "$addon_dir/credentials.py")
fi

exec mitmproxy "${proxy_args[@]}"
