"""Helps a computer that shares a code through MCP Access: connects, looks around, says hello and presses Tab.

python helper.py K7Q4-9XMC-4TRW-PH3N-AD6F (see kit.py; RELAY_URL and HELPER_NAME are optional)
"""

import asyncio
import json
import sys
import time

from kit import NvdaBridgeError, NvdaUnavailableError, helper

CALLS = (
    ("getStatus", {}),
    ("getFocus", {}),
    ("getTree", {"maxDepth": 3, "maxNodes": 30, "maxChildren": 8}),
    ("speak", {"text": "Hello through MCP Access. I will press Tab once in a moment."}),
    # NVDA on the other computer asks its user first; they have up to two minutes to answer.
    ("pressKeys", {"keys": ["tab"]}),
)


async def main(code: str) -> None:
    client = helper()
    started = time.perf_counter()
    print("Connecting; the other computer's NVDA now asks whether to allow it...")
    try:
        await client.connect(code)
    except NvdaUnavailableError as error:
        sys.exit(f"Not connected: {error}")
    print(
        f"Connected to {client.computer_name} in {time.perf_counter() - started:.1f} s. "
        f"Session check: {client.fingerprint}"
    )
    for method, params in CALLS:
        started = time.perf_counter()
        try:
            result = await client.call(method, params, timeout=125 if method == "pressKeys" else 10)
        except (NvdaBridgeError, NvdaUnavailableError) as error:
            print(f"--- {method}: refused or failed: {getattr(error, 'code', '')} {error}")
            continue
        text = json.dumps(result, ensure_ascii=False, indent=1)
        print(f"--- {method} ({(time.perf_counter() - started) * 1000:.0f} ms)\n{text[:1500]}")
    await client.close()
    print("Disconnected.")


if __name__ == "__main__":
    asyncio.run(main(sys.argv[1]))
