import subprocess

from mitmproxy import http  # ty: ignore[missing-module-member]

GH_COPILOT_API_HOST = "api.githubcopilot.com"


class GitHubCopilotAuth:
    def load(self, loader) -> None:
        try:
            result = subprocess.run(
                ["gh", "auth", "token"],
                check=False,
                capture_output=True,
                text=True,
            )
        except FileNotFoundError as error:
            raise RuntimeError(
                "GitHub CLI (`gh`) is required to fetch the Copilot token"
            ) from error

        if result.returncode != 0:
            raise RuntimeError("`gh auth token` failed; run `gh auth login`")

        self.token = result.stdout.strip()
        if not self.token:
            raise RuntimeError(
                "`gh auth token` returned an empty token; run `gh auth login`"
            )

    def request(self, flow: http.HTTPFlow) -> None:
        if flow.request.scheme == "https" and flow.request.host == GH_COPILOT_API_HOST:
            flow.request.headers["Authorization"] = f"Bearer {self.token}"


addons = [GitHubCopilotAuth()]
