#!/usr/bin/env bash
# node-man uninstall: removes what install.sh (or "Add server") put on this server: k3s with every
# network, node, key and block in it, node-man, the dashboard, and their settings. Run on each
# server to clear; on the first one it deletes the whole cluster.
#
#   curl -fsSL https://github.com/nnlgsakib/node-man/releases/latest/download/uninstall.sh | bash
#
# Keys are not recoverable after: download them first (dashboard: network, Chain tab, Export).
set -euo pipefail
in=/dev/tty; (: </dev/tty) 2>/dev/null || in=/dev/stdin # no terminal: answers piped in
die() { printf '\033[31mx %s\033[0m\n' "$*"; exit 1; }

[ "$(id -u)" = 0 ] || die "run as root (sudo bash $0)"
role=none
[ -x /usr/local/bin/k3s-uninstall.sh ] && role="control plane (the cluster itself)"
[ -x /usr/local/bin/k3s-agent-uninstall.sh ] && role="server added to a cluster (agent)"
echo "This server: $role"
if [ "$role" != none ] && command -v k3s >/dev/null; then
  nets=$(k3s kubectl get chains.node-man.io -A --no-headers 2>/dev/null | awk '{print $1}' | tr '\n' ' ' || true)
  [ -z "$nets" ] || echo "Networks in the cluster: $nets"
fi
printf '\033[31mThis deletes k3s and everything in it on this server: nodes, chain data, keys, the dashboard.\033[0m\n'
read -r -p "Type delete to go on: " a <"$in" || true
[ "$a" = delete ] || die "nothing done"

[ -x /usr/local/bin/k3s-uninstall.sh ] && /usr/local/bin/k3s-uninstall.sh >/dev/null 2>&1 || true
[ -x /usr/local/bin/k3s-agent-uninstall.sh ] && /usr/local/bin/k3s-agent-uninstall.sh >/dev/null 2>&1 || true
if [ -f /etc/systemd/system/node-man-public-ip.service ]; then
  systemctl disable --now node-man-public-ip.service >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/node-man-public-ip.service
  systemctl daemon-reload
fi
rm -rf /etc/rancher /root/node-man-install
rm -rf /var/lib/rancher 2>/dev/null || rm -rf /var/lib/rancher/* # a mount point of its own: its content
echo "Removed. Firewall rules (ufw) are left as they were. Install again: bash install.sh"
