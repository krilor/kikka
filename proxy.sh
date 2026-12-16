#!/usr/bin/env bash
set -euo pipefail

proxy_args=(--listen-host 127.0.0.1 --listen-port 3128)
if (($# == 1)) && [[ $1 == --no-scripts ]]; then
    mitmproxy "${proxy_args[@]}"
    exit
elif (($# != 0)); then
    printf 'Usage: %s [--no-scripts]\n' "$0" >&2
    exit 2
fi

script_dir=$(cd -- "$(dirname -- "$0")" && pwd)
addon_dir="$script_dir/config/mitmproxy"
if [[ ! -d $addon_dir ]]; then
    addon_dir="${XDG_CONFIG_HOME:-$HOME/.config}/kikka/mitmproxy"
fi

exec mitmproxy "${proxy_args[@]}" \
    --scripts "$addon_dir/deny.py" --scripts "$addon_dir/gh_token.py"
