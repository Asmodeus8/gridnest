#!/usr/bin/env bash
set -euo pipefail
BIN=${1:?usage: install.sh path/to/gridnest-linux-arm64}
[ "$(id -u)" -eq 0 ] || { echo "run with sudo"; exit 1; }
id gridnest >/dev/null 2>&1 || useradd --system --home /var/lib/gridnest --shell /usr/sbin/nologin gridnest
install -m 0755 "$BIN" /usr/local/bin/gridnest
install -d -o gridnest -g gridnest -m 0750 /var/lib/gridnest
install -d -m 0755 /etc/gridnest
if [ ! -f /etc/gridnest/gridnest.yaml ]; then
  install -m 0640 -g gridnest "$(dirname "$0")/../../hub/gridnest.example.yaml" /etc/gridnest/gridnest.yaml
  echo "edit /etc/gridnest/gridnest.yaml (loads, capacities, MQTT passwords) before going live"
fi
install -m 0644 "$(dirname "$0")/gridnest.service" /etc/systemd/system/gridnest.service
command -v avahi-daemon >/dev/null || apt-get install -y avahi-daemon >/dev/null
hostnamectl set-hostname gridnest
systemctl daemon-reload
systemctl enable --now gridnest
systemctl --no-pager status gridnest | head -5
echo "dashboard: http://gridnest.local:8080  mqtt: gridnest.local:1883"
