"""Sends one call to the MCP Access session that session.py keeps open.

python call.py METHOD [JSON] [TIMEOUT]
"""

import json
import socket
import sys
from pathlib import Path

state = json.loads((Path(__file__).resolve().parent / "session.json").read_text())
method = sys.argv[1]
params = json.loads(sys.argv[2]) if len(sys.argv) > 2 else {}
timeout = float(sys.argv[3]) if len(sys.argv) > 3 else 15
request = {"token": state["token"], "method": method, "params": params, "timeout": timeout}
with socket.create_connection(("127.0.0.1", state["port"]), timeout=timeout + 30) as connection:
    connection.sendall((json.dumps(request) + "\n").encode())
    reply = json.loads(connection.makefile("rb").readline())
sys.stdout.reconfigure(encoding="utf-8")
print(json.dumps(reply, ensure_ascii=False))
