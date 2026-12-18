#!/bin/sh
# Installs the MCP Access relay on a Linux server with systemd and nginx, behind Cloudflare:
# https://$DOMAIN/mcp-access/v1 -> 127.0.0.1:19470. Run as root from the folder holding this script and the
# mcp-access-relay-linux-amd64 binary; running it again updates both.
#
#   DOMAIN=example.org CONF=/etc/nginx/sites-enabled/example.org sh setup-root.sh
#
# - The relay runs as a throwaway systemd user (DynamicUser), listens on 127.0.0.1 only, and cannot write to
#   the system or read /home.
# - nginx gets a location block in $INC. With CONF, one include line is added under $DOMAIN's server_name; the
#   old file is backed up and restored if nginx -t fails. Without CONF, include $INC yourself.
# - nginx takes the user's address from CF-Connecting-IP only when the request comes from Cloudflare (list
#   fetched from cloudflare.com now) and passes it as X-Real-IP, the only header the relay trusts. Install
#   the binary and this nginx block together: a new relay behind the old block sees everyone as Cloudflare.
# - Run it again when Cloudflare's address list changes, or when a control panel rewrites the site config.
# - The relay can never read a session: everything is end-to-end encrypted between NVDA and the helper.
set -eu

[ "$(id -u)" = "0" ] || { echo "Run this as root."; exit 1; }
: "${DOMAIN:?Set DOMAIN to the site that serves the relay, such as DOMAIN=example.org}"

SRC="${SRC:-$(cd "$(dirname "$0")" && pwd)}"
CONF="${CONF:-}"
NGINX="${NGINX:-$(command -v nginx || echo /www/server/nginx/sbin/nginx)}"
INC="${INC:-/etc/nginx/mcp-access-relay.conf}"
PORT=19470
MARK="# NVDA MCP Access relay"
BIN="$SRC/mcp-access-relay-linux-amd64"

[ -f "$BIN" ] || { echo "Missing $BIN: build it with GOOS=linux GOARCH=amd64 go build -o $(basename "$BIN") ."; exit 1; }
[ -z "$CONF" ] || [ -f "$CONF" ] || { echo "Missing $CONF"; exit 1; }
[ -x "$NGINX" ] || { echo "nginx not found; set NGINX to its path."; exit 1; }
if ss -ltn "sport = :$PORT" | grep -q LISTEN && ! systemctl is-active --quiet mcp-access-relay; then
    echo "!! Port $PORT is used by another program. Nothing was changed."; exit 1
fi

# Fetched before anything changes, so a failed download leaves the server as it was.
CLOUDFLARE="$(curl -fsS https://www.cloudflare.com/ips-v4 https://www.cloudflare.com/ips-v6)" \
    || { echo "!! Could not fetch Cloudflare's addresses. Nothing was changed."; exit 1; }
REAL_IP_FROM="$(echo "$CLOUDFLARE" | sed -n 's|^\([0-9a-fA-F.:]*/[0-9]*\)$|    set_real_ip_from \1;|p')"
[ -n "$REAL_IP_FROM" ] || { echo "!! Cloudflare's address list was empty. Nothing was changed."; exit 1; }


echo "== Writing the nginx block to $INC"
mkdir -p "$(dirname "$INC")"
[ ! -f "$INC" ] || cp "$INC" "$INC.bak"
{
    echo "# Written by the MCP Access relay's setup-root.sh. Cloudflare's addresses, from cloudflare.com/ips:"
    echo "location ^~ /mcp-access/ {"
    echo "$REAL_IP_FROM"
    cat <<EOF
    real_ip_header CF-Connecting-IP;
    proxy_pass http://127.0.0.1:$PORT/;
    proxy_http_version 1.1;
    proxy_set_header Upgrade \$http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host \$host;
    proxy_set_header X-Real-IP \$remote_addr;
    proxy_buffering off;
    proxy_request_buffering off;
    proxy_read_timeout 3h;
    proxy_send_timeout 3h;
    client_max_body_size 0;
    access_log off;
}
EOF
} > "$INC"

restore() {
    if [ -f "$INC.bak" ]; then mv "$INC.bak" "$INC"; else rm -f "$INC"; fi
    [ -z "$CONF" ] || cp "$BAK" "$CONF"
}
if [ -n "$CONF" ]; then
    BAK="$CONF.bak-mcpaccess-$(date +%Y%m%d-%H%M%S)"
    cp "$CONF" "$BAK"
    if grep -q "$MARK" "$CONF"; then
        # The line may name another file, from an earlier setup.
        sed -i "s|^.*$MARK\$|    include $INC; $MARK|" "$CONF"
        echo "== $CONF includes $INC"
    else
        sed -i "/^[[:space:]]*server_name[[:space:]].*$(echo "$DOMAIN" | sed 's/\./\\./g')/a\\    include $INC; $MARK" "$CONF"
        grep -q "$MARK" "$CONF" || { echo "!! No server_name $DOMAIN in $CONF; nothing was changed."; restore; exit 1; }
        echo "== Added the include to $CONF (backup: $BAK)"
    fi
fi

if "$NGINX" -t; then
    "$NGINX" -s reload
    rm -f "$INC.bak"
    echo "== nginx reloaded"
else
    echo "!! nginx -t failed; the old configuration is back."
    restore
    "$NGINX" -t && "$NGINX" -s reload
    exit 1
fi

# The relay only after nginx took its new block: a new relay behind the old block, or behind no block when
# nginx -t failed, would see everyone as Cloudflare and give them all one set of limits.
echo "== Installing the relay in /opt/mcp-access-relay"
install -d -m 755 /opt/mcp-access-relay
install -m 755 "$BIN" /opt/mcp-access-relay/mcp-access-relay
cat > /etc/systemd/system/mcp-access-relay.service <<EOF
[Unit]
Description=NVDA MCP Access relay (pairs and forwards end-to-end encrypted sessions)
After=network.target

[Service]
ExecStart=/opt/mcp-access-relay/mcp-access-relay -listen 127.0.0.1:$PORT -trust-proxy
Restart=always
RestartSec=2
DynamicUser=yes
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6
RestrictNamespaces=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
CapabilityBoundingSet=
SystemCallArchitectures=native
MemoryMax=256M
TasksMax=512
LimitNOFILE=8192

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable mcp-access-relay >/dev/null
systemctl restart mcp-access-relay
sleep 1
systemctl is-active --quiet mcp-access-relay \
    || { echo "!! The relay did not start:"; journalctl -u mcp-access-relay -n 20 --no-pager; exit 1; }
echo "== Relay running on 127.0.0.1:$PORT"

sleep 1
# Without WebSocket headers the relay answers 426 Upgrade Required: nginx reaches it.
CODE="$(curl -sk -o /dev/null -w '%{http_code}' -H "Host: $DOMAIN" https://127.0.0.1/mcp-access/v1 || true)"
if [ "$CODE" = "426" ] || [ "$CODE" = "400" ]; then
    echo "== https://$DOMAIN/mcp-access/v1 reaches the relay (HTTP $CODE, as expected without WebSocket)"
else
    echo "?? Local nginx answered HTTP $CODE. Check from outside: curl -i https://$DOMAIN/mcp-access/v1"
fi
