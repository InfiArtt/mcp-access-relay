"""Builds the relay, runs it, and pairs NVDA MCP's add-on side with its server side through it.

Run with NVDA MCP's virtual environment: ..\\nvda-mcp\\.venv\\Scripts\\python smoke_test.py
Set RELAY_URL to test a relay that is already running somewhere instead, such as one just deployed.
"""

import asyncio
import os
import socket
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from kit import AccessClient, NvdaUnavailableError, next_event, share

WRONG_CODE = "K7Q4-9XMC-4TRW-PH3N-AD6F"
MAX_FAILED_JOINS_PER_MINUTE = 10


async def refused(url: str, code: str) -> str:
    try:
        await AccessClient(url).connect(code)
    except NvdaUnavailableError as error:
        return str(error)
    raise AssertionError(f"{code} was accepted")


async def main(url: str) -> None:
    helper, code, events = await share(url, {"getFocus": lambda params: {"name": "OK", "role": "button"}})
    assert await helper.call("getFocus") == {"name": "OK", "role": "button"}
    print("1. paired through the relay and got the focus: ok")
    print(f"2. a used code is refused: ok ({await refused(url, code)})")
    print(f"3. a wrong code is refused: ok ({await refused(url, WRONG_CODE)})")
    await helper.close()
    assert (await next_event(events))[0] == "connected"
    event, details = await next_event(events)
    assert event == "ended", (event, details)
    print(f"4. the sharer hears that the session ended: ok ({details['reason']})")
    for _ in range(MAX_FAILED_JOINS_PER_MINUTE):
        await refused(url, WRONG_CODE)
    error = await refused(url, WRONG_CODE)
    assert "Too many wrong codes" in error, error
    print(f"5. guessing codes is rate limited: ok ({error})")


def run_relay(folder: str) -> tuple[subprocess.Popen, str]:
    """Builds the relay in folder and starts it on a free port; returns it once it listens."""
    program = str(Path(folder) / "relay.exe")
    subprocess.run(["go", "build", "-o", program, "."], cwd=Path(__file__).parent, check=True)
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        port = probe.getsockname()[1]
    relay = subprocess.Popen([program, "-listen", f"127.0.0.1:{port}"])
    deadline = time.monotonic() + 10
    while True:
        try:
            socket.create_connection(("127.0.0.1", port), timeout=1).close()
            return relay, f"ws://127.0.0.1:{port}/v1"
        except OSError:
            if relay.poll() is not None or time.monotonic() > deadline:
                relay.kill()
                sys.exit("The relay did not start.")
            time.sleep(0.05)


if __name__ == "__main__":
    if url := os.environ.get("RELAY_URL"):
        asyncio.run(main(url))
    else:
        with tempfile.TemporaryDirectory() as folder:
            relay, url = run_relay(folder)
            try:
                asyncio.run(main(url))
            finally:
                relay.kill()
                relay.wait()
