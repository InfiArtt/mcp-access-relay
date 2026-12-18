# MCP Access relay

The server that pairs the two sides of an [NVDA MCP](https://github.com/InfiArtt/nvda-mcp) MCP Access session:
the computer being helped (the NVDA add-on) and the helper (the `nvda-mcp` server their AI assistant runs).
NVDA MCP uses the one at `wss://infiartt.com/mcp-access/v1`; anyone can run their own, and both sides
accept another address (`NVDA_MCP_ACCESS_RELAY` on the helper's side, a setting in the add-on).

## What it can and cannot see

Everything the two sides say after pairing is end-to-end encrypted with keys the relay never has
(X25519, set up by NVDA MCP itself). The relay cannot read screens, speech, keys or messages, and besides
starting up it logs only two counts an hour: rooms open and sessions so far. It sees each side's address,
when they connect, and how much they send.

It matches the two sides by a room id, a hash of the one-time access code, so it never learns the code
either.

## Limits

| Limit | Value |
| --- | --- |
| Wrong codes a helper may try | 10 a minute, then refused for the rest of the minute |
| Connections at once | 8 per IPv4 address or IPv6 /64 |
| Time a code waits for a helper | 10 minutes |
| Time to say hello after connecting | 10 seconds |
| Session length | 3 hours |
| Message size | 9 MB |

A code can be used once. Codes carry about 93 bits, so they cannot be guessed offline either.
Compression is off: compressing secret data next to data an attacker chooses can leak it.

## Protocol, version 1

One WebSocket per side, at `/v1`:

1. The side sends a text message: `{"v": 1, "role": "sharer" | "helper", "room": "<32 hex characters>"}`.
2. The relay answers with text messages: `{"type": "waiting", "expiresIn": seconds}` to the sharer,
   `{"type": "paired"}` to both, or `{"type": "error", "code": ..., "message": ...}` before closing
   with code 4001. Error codes: `badHello`, `roomTaken`, `noSuchRoom`, `rateLimited`, `expired`, `badMessage`.
3. After pairing, binary messages are forwarded unchanged to the other side. A text message ends the session.
4. When one side leaves, the other is closed with code 4000.

## Running it

To try it on your own computer, with [Go](https://go.dev/dl/):

```
go test ./...
go run . -listen 127.0.0.1:19470
```

| Option | What it does |
| --- | --- |
| `-listen` | Address to listen on. The default, `127.0.0.1:19470`, is for a proxy on the same server. |
| `-trust-proxy` | Count limits by the address in `X-Real-IP`, set by the proxy in front. |
| `-ip-header NAME` | The same with another header, such as `CF-Connecting-IP` for Cloudflare Tunnel. |
| `-tls-cert`, `-tls-key` | Serve TLS 1.3 without a proxy; a renewed certificate is used without a restart. |

Use a header option only when nothing but your proxy can reach the relay: anyone else could send the header
and pick a new address for every guess.

## Running your own relay

The relay is one program with no dependencies. It runs on Linux,
Windows, macOS, FreeBSD, OpenBSD and NetBSD, on Intel, AMD, ARM and RISC-V. NVDA MCP's two
sides only accept `wss://` addresses and only TLS 1.3, so in front of the relay there must be TLS, from one of:

| Front | Systems | You need | Good when |
| --- | --- | --- | --- |
| [Cloudflare Tunnel](#cloudflare-tunnel) | Any | A domain on Cloudflare | No open ports, no certificates, works from home or behind NAT |
| [Caddy](#caddy) | Any | A domain pointing at the server, ports 80 and 443 | You want certificates handled for you |
| [nginx](#nginx) | Linux, BSD | A certificate (certbot) | nginx already serves your site |
| [Apache](#apache) | Linux, BSD, Windows | A certificate | Apache already serves your site |
| [The relay alone](#the-relay-alone) | Any | A certificate (certbot, win-acme) | Nothing else runs on the server |

Then keep it running with your system's service manager: [systemd](#systemd) (Ubuntu, Debian, RHEL, CentOS,
Rocky, AlmaLinux, Fedora, openSUSE, Arch), [OpenRC](#openrc) (Alpine, Gentoo),
[FreeBSD](#freebsd), [macOS](#macos), [Windows](#windows), [Docker and Podman](#docker-and-podman), or
[anything else](#any-other-system).

The address the two sides use is `wss://your.domain/v1`, or with a path prefix such as `/mcp-access/` in front,
`wss://your.domain/mcp-access/v1`. [Point NVDA MCP at it](#point-nvda-mcp-at-it) when it works.

### Get the program

Download the file for your system from the latest release, and check it against `SHA256SUMS` there:

| System | Processor | File |
| --- | --- | --- |
| Linux, any distribution | Intel or AMD, 64-bit (`uname -m` says `x86_64`) | `mcp-access-relay-linux-amd64` |
| | ARM, 64-bit (`aarch64`) | `mcp-access-relay-linux-arm64` |
| | ARM, 32-bit (`armv6l`, `armv7l`) | `mcp-access-relay-linux-arm` |
| | Intel or AMD, 32-bit (`i686`) | `mcp-access-relay-linux-386` |
| | RISC-V, 64-bit (`riscv64`) | `mcp-access-relay-linux-riscv64` |
| Windows 10, 11, Server | Intel or AMD / ARM | `mcp-access-relay-windows-amd64.exe` / `-arm64.exe` |
| macOS | Intel / Apple silicon | `mcp-access-relay-darwin-amd64` / `-darwin-arm64` |
| FreeBSD | Intel or AMD / ARM | `mcp-access-relay-freebsd-amd64` / `-freebsd-arm64` |
| OpenBSD, NetBSD | Intel or AMD | `mcp-access-relay-openbsd-amd64`, `mcp-access-relay-netbsd-amd64` |

The Linux files need nothing from the system, not even its C library, so they run on any distribution of the
right processor: custom builds, NixOS, Alpine, Void, Gentoo, a NAS such as Synology or TrueNAS, a router
running a full Linux. On Linux, macOS and the BSDs, make the file runnable first: `chmod +x mcp-access-relay-*`.

For anything else, build it with [Go](https://go.dev/dl/), on any system, for any of the systems in
`go tool dist list`:

```
go build -trimpath -ldflags="-s -w" -o mcp-access-relay .
GOOS=linux GOARCH=mips64le CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o mcp-access-relay .
```

The relay uses little: under 10 MB of memory while it waits, a few more for each picture passing through,
and almost no processor, so the smallest server or board does.

### The one setting that matters: whose address is it?

The relay limits wrong codes and connections per address. Behind a proxy every connection comes from the
proxy, so the proxy must say whose it really is, and the relay must believe only the proxy:

- `-trust-proxy` (the same as `-ip-header X-Real-IP`): the address is in `X-Real-IP`. Use it behind nginx,
  Caddy or Apache configured as below; each of them replaces any `X-Real-IP` a client sends.
- `-ip-header CF-Connecting-IP`: the address is in `CF-Connecting-IP`. Use it with Cloudflare Tunnel.
- Neither: the address that connected. Use it with the relay alone.

Use a header option only when nothing but your proxy can reach the relay: keep `-listen` on `127.0.0.1`
(the default) and the port closed in the firewall. Otherwise anyone can send the header and pick a new
address for every guess.

When the proxy itself sits behind Cloudflare's proxy (an orange cloud in Cloudflare's DNS), the proxy must
take the user's address from `CF-Connecting-IP`, and only for requests from
[Cloudflare's addresses](https://www.cloudflare.com/ips/). Each section below shows how.

### Cloudflare Tunnel

`cloudflared` connects out to Cloudflare, so the server needs no open port and no certificate; it works on
Windows, macOS and Linux, even on a computer at home.

1. Run the relay: `mcp-access-relay -listen 127.0.0.1:19470 -ip-header CF-Connecting-IP`
2. Install [cloudflared](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/),
   then:

   ```
   cloudflared tunnel login
   cloudflared tunnel create mcp-access
   cloudflared tunnel route dns mcp-access relay.example.org
   ```

3. Write `config.yml` in cloudflared's folder (`~/.cloudflared/`, or `%USERPROFILE%\.cloudflared\` on Windows):

   ```yaml
   tunnel: mcp-access
   credentials-file: /path/to/the/file/that/tunnel/create/printed.json
   ingress:
     - hostname: relay.example.org
       service: http://127.0.0.1:19470
     - service: http_status:404
   ```

4. Try it with `cloudflared tunnel run mcp-access`, then make it a service: `cloudflared service install`
   (as root, or in PowerShell as administrator).

The address is `wss://relay.example.org/v1`. Cloudflare closes connections that stay silent for 100 seconds;
the relay pings every 20, so sessions stay open.

### Caddy

[Caddy](https://caddyserver.com/docs/install) gets and renews certificates by itself. The domain must point at
the server, and ports 80 and 443 must be open. Run the relay with `-trust-proxy`, and put this in the
`Caddyfile`:

```
relay.example.org {
	reverse_proxy 127.0.0.1:19470 {
		header_up X-Real-IP {client_ip}
	}
}
```

Behind Cloudflare's proxy, add this at the top of the `Caddyfile`, with every range from
[cloudflare.com/ips](https://www.cloudflare.com/ips/) after `static`:

```
{
	servers {
		trusted_proxies static 173.245.48.0/20 103.21.244.0/22 2400:cb00::/32
		client_ip_headers CF-Connecting-IP
	}
}
```

The address is `wss://relay.example.org/v1`. Caddy runs as a service on Linux, macOS and Windows; see its
documentation.

### nginx

Run the relay with `-trust-proxy`, and add this inside your site's `server { }` block, which already has its
certificate:

```nginx
location ^~ /mcp-access/ {
    proxy_pass http://127.0.0.1:19470/;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_buffering off;
    proxy_read_timeout 3h;
    proxy_send_timeout 3h;
}
```

Behind Cloudflare's proxy, add these at the top of the same block (nginx needs its `realip` module: `nginx -V`
lists `http_realip_module`), one `set_real_ip_from` for every range from
[cloudflare.com/ips](https://www.cloudflare.com/ips/):

```nginx
    set_real_ip_from 173.245.48.0/20;
    set_real_ip_from 2400:cb00::/32;
    real_ip_header CF-Connecting-IP;
```

The address is `wss://your.domain/mcp-access/v1`. Check with `nginx -t`, then reload nginx.

On Linux with systemd, [deploy/setup-root.sh](deploy/setup-root.sh) does all of this behind Cloudflare,
installs the relay as a hardened service, and fetches Cloudflare's ranges itself:

```
sudo env DOMAIN=example.org CONF=/etc/nginx/sites-available/example.org INC=/etc/nginx/snippets/mcp-access-relay.conf sh setup-root.sh
```

### Apache

Apache 2.4.47 or later, with `mod_proxy`, `mod_proxy_http` and `mod_headers` (on Debian and Ubuntu:
`a2enmod proxy proxy_http headers`). Run the relay with `-trust-proxy`, and add this to the site's
`<VirtualHost *:443>`, which already has its certificate:

```apache
RequestHeader set X-Real-IP "expr=%{REMOTE_ADDR}"
ProxyPass "/mcp-access/" "http://127.0.0.1:19470/" upgrade=websocket timeout=10800
```

Behind Cloudflare's proxy, also enable `mod_remoteip` (`a2enmod remoteip`) and add, with every range from
[cloudflare.com/ips](https://www.cloudflare.com/ips/):

```apache
RemoteIPHeader CF-Connecting-IP
RemoteIPTrustedProxy 173.245.48.0/20 103.21.244.0/22 2400:cb00::/32
```

The address is `wss://your.domain/mcp-access/v1`. Check with `apachectl configtest`, then reload Apache.

### The relay alone

The relay can serve TLS itself, on any system, with a certificate in two PEM files: the full chain and the
private key, such as certbot's `fullchain.pem` and `privkey.pem` on Linux, or win-acme's PEM output on
Windows. It reads them again when they change, so a renewal needs no restart.

```
mcp-access-relay -listen :443 -tls-cert /etc/letsencrypt/live/relay.example.org/fullchain.pem -tls-key /etc/letsencrypt/live/relay.example.org/privkey.pem
```

Open port 443 in the firewall. Use no header option here: the address that connects is the user's own.
On Linux, a program that is not root needs permission for port 443; the systemd unit below gives it.

The address is `wss://relay.example.org/v1`.

### systemd

For Ubuntu, Debian, RHEL, CentOS, Rocky Linux, AlmaLinux, Fedora, openSUSE and Arch. Copy the program to
`/usr/local/bin/mcp-access-relay`, and [deploy/mcp-access-relay.service](deploy/mcp-access-relay.service)
to `/etc/systemd/system/`. Change its `ExecStart` line for your front, then:

```
sudo systemctl daemon-reload
sudo systemctl enable --now mcp-access-relay
journalctl -u mcp-access-relay
```

The unit runs the relay as a throwaway user that cannot write anywhere or read home folders. For
[the relay alone](#the-relay-alone), use the lines the unit marks for it: they let the relay use port 443 and
hand it a copy of the certificate, which certbot's own files do not allow. That copy is made when the relay
starts, so restart it after each renewal:
`sudo certbot renew --deploy-hook "systemctl restart mcp-access-relay"` once sets that up.

Firewall, only for the relay alone or Caddy: `sudo ufw allow 443/tcp` (Ubuntu, Debian), or
`sudo firewall-cmd --permanent --add-service=https && sudo firewall-cmd --reload` (RHEL, CentOS, Rocky,
AlmaLinux, Fedora).

### OpenRC

For Alpine and Gentoo. Save as `/etc/init.d/mcp-access-relay`, `chmod +x` it, change `command_args` for your
front, then `rc-update add mcp-access-relay && rc-service mcp-access-relay start`:

```sh
#!/sbin/openrc-run
description="NVDA MCP Access relay"
command="/usr/local/bin/mcp-access-relay"
command_args="-listen 127.0.0.1:19470 -trust-proxy"
command_user="nobody:nobody"
command_background=true
pidfile="/run/${RC_SVCNAME}.pid"
output_log="/var/log/${RC_SVCNAME}.log"
error_log="/var/log/${RC_SVCNAME}.log"
depend() { need net; }
start_pre() { checkpath -f -o nobody:nobody "$output_log"; }
```

### FreeBSD

Save as `/usr/local/etc/rc.d/mcp_access_relay`, `chmod +x` it, then
`sysrc mcp_access_relay_enable=YES && service mcp_access_relay start`:

```sh
#!/bin/sh
# PROVIDE: mcp_access_relay
# REQUIRE: NETWORKING
. /etc/rc.subr
name=mcp_access_relay
rcvar=mcp_access_relay_enable
load_rc_config $name
: ${mcp_access_relay_args:="-listen 127.0.0.1:19470 -trust-proxy"}
pidfile="/var/run/${name}.pid"
logfile="/var/log/${name}.log"
start_precmd="${name}_prestart"
mcp_access_relay_prestart() { [ -e "$logfile" ] || install -o nobody -m 640 /dev/null "$logfile"; }
command="/usr/sbin/daemon"
command_args="-u nobody -p ${pidfile} -o ${logfile} /usr/local/bin/mcp-access-relay ${mcp_access_relay_args}"
run_rc_command "$1"
```

Change the arguments with `sysrc mcp_access_relay_args="..."`.

### macOS

Copy the program to `/usr/local/bin/mcp-access-relay` (macOS may ask you to allow it in System Settings,
Privacy and Security, the first time). Save this as `/Library/LaunchDaemons/org.infiartt.mcp-access-relay.plist`,
changing the arguments for your front:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>org.infiartt.mcp-access-relay</string>
	<key>ProgramArguments</key>
	<array>
		<string>/usr/local/bin/mcp-access-relay</string>
		<string>-listen</string><string>127.0.0.1:19470</string>
		<string>-ip-header</string><string>CF-Connecting-IP</string>
	</array>
	<key>UserName</key><string>nobody</string>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>StandardErrorPath</key><string>/var/log/mcp-access-relay.log</string>
</dict>
</plist>
```

Then, so `nobody` can write its log, and to start it:

```
sudo install -o nobody -m 640 /dev/null /var/log/mcp-access-relay.log
sudo launchctl bootstrap system /Library/LaunchDaemons/org.infiartt.mcp-access-relay.plist
```

### Windows

Copy `mcp-access-relay.exe` to `C:\Program Files\MCP Access relay\`. In PowerShell as administrator, this
starts it at every boot, before anyone logs in, and starts it again if it stops (change the arguments for your
front):

```powershell
$program = "C:\Program Files\MCP Access relay\mcp-access-relay.exe"
$action = New-ScheduledTaskAction -Execute $program -Argument "-listen 127.0.0.1:19470 -ip-header CF-Connecting-IP"
$settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit 0 -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1)
$principal = New-ScheduledTaskPrincipal -UserId "NT AUTHORITY\LOCAL SERVICE" -LogonType ServiceAccount
Register-ScheduledTask -TaskName "MCP Access relay" -Action $action -Settings $settings -Principal $principal -Trigger (New-ScheduledTaskTrigger -AtStartup)
Start-ScheduledTask -TaskName "MCP Access relay"
```

Cloudflare Tunnel or Caddy in front needs no open port for the relay. For [the relay alone](#the-relay-alone)
on port 443, open it: `New-NetFirewallRule -DisplayName "MCP Access relay" -Direction Inbound -Protocol TCP -LocalPort 443 -Program $program -Action Allow`.
`LOCAL SERVICE` must be able to read the certificate files.

To remove it: `Unregister-ScheduledTask -TaskName "MCP Access relay"`.

### Docker and Podman

The [Dockerfile](Dockerfile) builds a small image that runs as an unprivileged user:

```
docker build -t mcp-access-relay .
docker run -d --name mcp-access-relay --restart unless-stopped -p 127.0.0.1:19470:19470 mcp-access-relay -trust-proxy
```

Podman takes the same commands. Published only on `127.0.0.1`, as above, the relay is reachable only by a
proxy on the same server. Arguments after the image name are added to the relay's own.

### Any other system

The relay needs no installing: it is one file that runs until it is stopped, writes its log to the standard
error output, and keeps nothing on disk. Any way of keeping a program running will do. Whatever you use:

- run it as an unprivileged user, never as root or Administrator;
- start it again when it stops, and at boot;
- keep `-listen` on `127.0.0.1` when a proxy or tunnel is in front.

For example with runit (Void Linux), `/etc/sv/mcp-access-relay/run`:

```sh
#!/bin/sh
exec chpst -u nobody /usr/local/bin/mcp-access-relay -listen 127.0.0.1:19470 -trust-proxy 2>&1
```

With s6, the same `run` script with `s6-setuidgid nobody` in place of `chpst -u nobody`. With the old System V
init, or with none, a line in the system's startup script such as `/etc/rc.local`:

```sh
su -s /bin/sh nobody -c '/usr/local/bin/mcp-access-relay -listen 127.0.0.1:19470 -trust-proxy >>/tmp/mcp-access-relay.log 2>&1 &'
```

On OpenBSD, `rcctl`; on NetBSD, an `rc.d` script like [FreeBSD's](#freebsd).

### Check it

Without WebSocket headers the relay answers `426 Upgrade Required`, so this shows that the front reaches it:

```
curl -i https://relay.example.org/v1
```

Then, with an NVDA MCP checkout next to this one, pair its two sides through your relay and check the limits:

```
RELAY_URL=wss://relay.example.org/v1 ../nvda-mcp/.venv/bin/python smoke_test.py
```

(On Windows: `$env:RELAY_URL = "wss://relay.example.org/v1"; ..\nvda-mcp\.venv\Scripts\python smoke_test.py`.)
The last check guesses wrong codes on purpose, so your address waits a minute afterwards.

### Point NVDA MCP at it

- The helper: set the environment variable `NVDA_MCP_ACCESS_RELAY` to the address before the AI assistant
  starts `nvda-mcp`.
- The computer being helped: the relay address in NVDA MCP's settings in NVDA.

Both sides must use the same relay.

## Trying it with NVDA MCP

The Python scripts here use NVDA MCP's own code from a checkout next to this one (`../nvda-mcp`); run them
with its virtual environment, such as `..\nvda-mcp\.venv\Scripts\python smoke_test.py`.

- `smoke_test.py` builds and starts the relay, pairs NVDA MCP's two sides through it and checks the limits.
  With `RELAY_URL` it tests a relay that is already running, such as one just deployed.
- `latency_test.py` measures how long requests take through the relay at `RELAY_URL`.
- `helper.py CODE`, `picture_test.py CODE OUTPUT.png`, and `session.py CODE` with `call.py` help a real
  computer that shares a code. `HELPER_NAME` is the name its NVDA announces.

## License

GNU General Public License, version 2 or later, like NVDA MCP: see [COPYING.txt](COPYING.txt).
