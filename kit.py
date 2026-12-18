"""What the scripts here share: NVDA MCP's code from a checkout next to this one, and pairing through a relay.

NVDA MCP (https://github.com/InfiArtt/nvda-mcp) is expected in ../nvda-mcp; run the scripts with its
virtual environment, such as ..\\nvda-mcp\\.venv\\Scripts\\python smoke_test.py.
"""

import asyncio
import os
import queue
import sys
from pathlib import Path

NVDA_MCP = Path(__file__).resolve().parent.parent / "nvda-mcp"
sys.path[:0] = [str(NVDA_MCP / "src"), str(NVDA_MCP / "addon" / "globalPlugins" / "nvdaMcp")]

import accessShare  # noqa: E402 - the add-on's side, which runs without NVDA here
from bridge import Bridge  # noqa: E402
from nvda_mcp.access_client import AccessClient, default_relay  # noqa: E402
from nvda_mcp.bridge_client import SUPPORTED_PROTOCOL_VERSION, NvdaBridgeError, NvdaUnavailableError  # noqa: E402

__all__ = ["AccessClient", "NvdaBridgeError", "NvdaUnavailableError", "helper", "share"]


def helper(url: str | None = None) -> AccessClient:
    """A helper's client for the relay at url, or RELAY_URL, or NVDA MCP's own. HELPER_NAME is what the
    other computer's NVDA says is asking to connect."""
    client = AccessClient(url or os.environ.get("RELAY_URL") or default_relay())
    client.client_name = os.environ.get("HELPER_NAME") or None
    return client


async def share(url: str, handlers: dict) -> tuple[AccessClient, str, "queue.Queue[tuple[str, dict]]"]:
    """Shares a pretend NVDA, answering with handlers, and connects a helper to it through the relay at url.

    :return: The connected helper, the code it used, and the sharing side's events after "waiting"
        ("connected", "ended").
    """
    events: queue.Queue[tuple[str, dict]] = queue.Queue()
    bridge = Bridge(handlers, "unused.json", print)
    session = accessShare.ShareSession(
        url,
        bridge.dispatch,
        lambda name, fingerprint: True,
        lambda event, details: events.put((event, details)),
        "test computer",
        "test",
        SUPPORTED_PROTOCOL_VERSION,
    )
    session.start()
    event, details = await next_event(events)
    assert event == "waiting", (event, details)
    client = helper(url)
    await client.connect(details["code"])
    return client, details["code"], events


async def next_event(events: "queue.Queue[tuple[str, dict]]") -> tuple[str, dict]:
    return await asyncio.to_thread(events.get, True, 15)
