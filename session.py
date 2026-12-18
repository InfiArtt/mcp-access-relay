"""Keeps an MCP Access session open and answers calls from this computer, one JSON line per call.

Start: python session.py CODE (see kit.py; RELAY_URL and HELPER_NAME are optional)
Call:  python call.py getFocus '{}'
It listens on 127.0.0.1 only, with a random token written next to the port in session.json.
"""

import asyncio
import json
import secrets
import sys
from pathlib import Path

from kit import NvdaBridgeError, NvdaUnavailableError, helper

STATE = Path(__file__).resolve().parent / "session.json"


async def main(code: str) -> None:
    client = helper()
    print("Connecting; waiting for the other person to allow it...", flush=True)
    await client.connect(code)
    token = secrets.token_hex(16)

    async def answer(request: dict) -> object:
        if not secrets.compare_digest(str(request.get("token")), token):
            raise PermissionError("bad token")
        method, params = request["method"], request.get("params") or {}
        if method == "_close":
            await client.close()
            return "closed"
        if method == "_messages":
            return await client.wait_for_messages(params.get("afterId", 0), params.get("waitSeconds", 0))
        return await client.call(method, params, request.get("timeout", 15))

    async def handle(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        try:
            reply = {"ok": True, "result": await answer(json.loads(await reader.readline()))}
        except (NvdaBridgeError, NvdaUnavailableError) as error:
            reply = {"ok": False, "error": f"{getattr(error, 'code', '')} {error}".strip()}
        except Exception as error:  # noqa: BLE001 - every failure goes back to the caller
            reply = {"ok": False, "error": repr(error)}
        writer.write((json.dumps(reply, ensure_ascii=False) + "\n").encode())
        await writer.drain()
        writer.close()

    server = await asyncio.start_server(handle, "127.0.0.1", 0)
    port = server.sockets[0].getsockname()[1]
    STATE.write_text(json.dumps({"port": port, "token": token, "computer": client.computer_name}))
    print(f"Connected to {client.computer_name}, check {client.fingerprint}, serving on {port}", flush=True)
    try:
        while client.ended is None:
            await asyncio.sleep(1)
        print(f"Session ended: {client.ended}", flush=True)
    finally:
        server.close()
        STATE.unlink(missing_ok=True)


if __name__ == "__main__":
    asyncio.run(main(sys.argv[1]))
