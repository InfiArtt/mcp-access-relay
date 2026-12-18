"""Measures how long a request takes through a relay: RELAY_URL=wss://... python latency_test.py"""

import asyncio
import os
import statistics
import time

from kit import share


async def main(url: str) -> None:
    tree = {"role": "list", "children": [{"role": "list item", "name": f"message {n}"} for n in range(300)]}
    handlers = {"getFocus": lambda params: {"name": "OK", "role": "button"}, "getTree": lambda params: tree}
    started = time.perf_counter()
    helper, _, _ = await share(url, handlers)
    print(f"share + connect + handshake: {(time.perf_counter() - started) * 1000:.0f} ms")
    for method in handlers:
        times = []
        for _ in range(20):
            start = time.perf_counter()
            await helper.call(method)
            times.append((time.perf_counter() - start) * 1000)
        print(
            f"{method}: median {statistics.median(times):.0f} ms, "
            f"fastest {min(times):.0f} ms, slowest {max(times):.0f} ms"
        )
    await helper.close()


if __name__ == "__main__":
    asyncio.run(main(os.environ["RELAY_URL"]))
