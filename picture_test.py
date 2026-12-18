"""Connects through MCP Access and takes a picture of the focused control on the other computer.

python picture_test.py CODE OUTPUT.png (see kit.py; RELAY_URL and HELPER_NAME are optional)
"""

import asyncio
import base64
import sys
import time
from pathlib import Path

from kit import NvdaBridgeError, NvdaUnavailableError, helper


async def main(code: str, output: str) -> None:
    client = helper()
    try:
        await client.connect(code)
    except NvdaUnavailableError as error:
        sys.exit(f"Not connected: {error}")
    print(f"Connected to {client.computer_name}. Session check: {client.fingerprint}")
    focus = await client.call("getFocus")
    print(f"Focus: {focus.get('role')} {focus.get('name')!r}")
    await client.call("speak", {"text": "Your helper would like a picture of the focused control."})
    started = time.perf_counter()
    try:
        result = await client.call("captureControl", {"target": "focus", "padding": 40}, timeout=125)
    except (NvdaBridgeError, NvdaUnavailableError) as error:
        print(f"Picture refused or failed: {getattr(error, 'code', '')} {error}")
    else:
        png = base64.b64decode(result["png"])
        Path(output).write_bytes(png)
        width, height = result["size"]
        print(
            f"Picture: {width}x{height} pixels, {len(png)} bytes, by {result['method']}, "
            f"in {time.perf_counter() - started:.1f} s (including the answer). "
            f"Window in front: {result['windowInFront']}"
        )
    await client.close()
    print("Disconnected.")


if __name__ == "__main__":
    asyncio.run(main(sys.argv[1], sys.argv[2]))
