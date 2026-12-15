from pathlib import Path

from mitmproxy import http  # ty: ignore[missing-module-member]

ALLOWED_HOSTS = {
    line.strip()
    for line in (Path(__file__).with_name("allowed_hosts").read_text().splitlines())
    if line.strip() and not line.startswith("#")
}


def request(flow: http.HTTPFlow) -> None:
    if not (
        flow.request.scheme == "https" and flow.request.pretty_host in ALLOWED_HOSTS
    ):
        flow.response = http.Response.make(
            403, b"Access Denied", {"Content-Type": "text/plain"}
        )
