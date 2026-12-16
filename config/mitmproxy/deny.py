from pathlib import Path

from mitmproxy import http  # ty: ignore[missing-module-member]

ALLOWED_HOSTS = {
    host
    for path in Path(__file__).with_name("allowed_hosts.d").iterdir()
    if not path.name.startswith(".") and path.is_file()
    for host in map(str.strip, path.read_text(encoding="utf-8").splitlines())
    if host and not host.startswith("#")
}


def request(flow: http.HTTPFlow) -> None:
    if not (
        flow.request.scheme == "https" and flow.request.pretty_host in ALLOWED_HOSTS
    ):
        flow.response = http.Response.make(
            403, b"Access Denied", {"Content-Type": "text/plain"}
        )
