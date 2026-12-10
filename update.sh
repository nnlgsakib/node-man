#!/usr/bin/env bash
# node-man update: the operator and the dashboard to the latest release (or the one given), on the
# first server. Chain nodes, explorers and faucets keep running: from v0.5.3 on, a node-man update
# does not restart node pods (their supervisor updates with the next chain upgrade). Settings,
# keys and accounts stay (they are in Secrets). The dashboard is away for a few seconds.
#
#   curl -fsSL https://github.com/nnlgsakib/node-man/releases/latest/download/update.sh | bash
#   bash update.sh v0.5.3        # a given release
set -euo pipefail
repo=https://github.com/nnlgsakib/node-man
die() { printf '\033[31mx %s\033[0m\n' "$*"; exit 1; }
k() { k3s kubectl "$@"; }

[ "$(id -u)" = 0 ] || die "run as root (sudo bash $0)"
command -v k3s >/dev/null && k get ns node-man >/dev/null 2>&1 || die "no node-man here: run this on the first server (install: install.sh)"
want=${1:-$(curl -fsSI "$repo/releases/latest" | tr -d '\r' | sed -n 's#^location: .*/tag/##Ip')}
[ -n "$want" ] || die "cannot find the latest release"
have=$(k -n node-man get deploy node-man -o jsonpath='{.spec.template.spec.containers[0].image}')
echo "node-man now: ${have##*:}, release: ${want#v}"
[ "${have##*:}" != "${want#v}" ] || { echo "already up to date"; exit 0; }

yaml=$(mktemp)
curl -fsSL -o "$yaml" "$repo/releases/download/$want/node-man.yaml" || die "no node-man.yaml in release $want"
grep -q "node-man:${want#v}" "$yaml" || die "node-man.yaml of $want does not name image ${want#v}"
before=$(k get pods -A -l node-man.io/node -o jsonpath='{range .items[*]}{.metadata.uid}{"\n"}{end}' | sort)

k apply -f "$yaml" >/dev/null
k -n node-man rollout status deploy/node-man --timeout=300s
k -n node-man rollout status deploy/node-man-ui --timeout=300s
sleep 20 # the new operator's first passes over every node
after=$(k get pods -A -l node-man.io/node -o jsonpath='{range .items[*]}{.metadata.uid}{"\n"}{end}' | sort)
gone=$(comm -23 <(echo "$before") <(echo "$after") | grep -c . || true)
echo "node-man is ${want#v}. Chain node pods restarted: $gone of $(grep -c . <<<"$before" || true)."
