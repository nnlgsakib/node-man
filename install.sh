#!/usr/bin/env bash
# node-man install: k3s (the cluster) and node-man (operator and dashboard) on a fresh Linux
# server, then the dashboard on your domain (HTTPS, Let's Encrypt), on the server's IP (HTTPS,
# self-signed) or nowhere public (SSH tunnel). Asks before each change.
#
#   on the server, as root:  bash install.sh
#   from your PC:            bash install.sh --ssh root@203.0.113.1   (copies itself, runs there)
#
# node-man.yaml (the release bundle) next to this script is used; without it, the latest
# release's is downloaded. Env: K3S_VERSION (default below), NODE_MAN_YAML (a bundle's path).
set -euo pipefail
K3S_VERSION=${K3S_VERSION:-v1.37.3+k3s1}
here=$(cd "$(dirname "$0")" && pwd)

if [ "${1:-}" = --ssh ]; then
  [ -n "${2:-}" ] || { echo "usage: $0 --ssh root@<server>"; exit 1; }
  files=("$here/install.sh"); [ -f "$here/node-man.yaml" ] && files+=("$here/node-man.yaml")
  ssh "$2" mkdir -p /root/node-man-install
  scp "${files[@]}" "$2:/root/node-man-install/"
  exec ssh -t "$2" bash /root/node-man-install/install.sh
fi

say() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
warn() { printf '\033[33m! %s\033[0m\n' "$*"; }
die() { printf '\033[31mx %s\033[0m\n' "$*"; exit 1; }
in=/dev/tty; (: </dev/tty) 2>/dev/null || in=/dev/stdin # no terminal: answers piped in
ask() { local a; read -r -p "$1 [$2]: " a <"$in" || true; echo "${a:-$2}"; }
secret() { local a; read -r -s -p "$1: " a <"$in" || true; echo >&2; echo "$a"; }
confirm() { case "$(ask "$1 (y/n)" "$2")" in y|Y|yes) return 0;; *) return 1;; esac; }
k() { k3s kubectl "$@"; }

say "Checking this server"
[ "$(id -u)" = 0 ] || die "run as root (sudo bash $0)"
[ "$(uname -s)" = Linux ] || die "Linux only. From Windows: install.ps1; from a PC: bash $0 --ssh root@<server>"
command -v systemctl >/dev/null || die "needs systemd"
case "$(uname -m)" in x86_64|aarch64) ;; *) die "needs amd64 or arm64, not $(uname -m)";; esac
need=()
for c in curl ss; do command -v $c >/dev/null || need+=("$c"); done
if [ ${#need[@]} -gt 0 ]; then
  echo "missing: ${need[*]}"

  if command -v apt-get >/dev/null; then apt-get update -qq && apt-get install -y -qq curl ca-certificates iproute2
  elif command -v dnf >/dev/null; then dnf install -y -q curl ca-certificates iproute
  else die "install curl and ss (iproute2), then run again"; fi
fi
mem=$(awk '/MemTotal/ {print int($2/1024/1024+0.5)}' /proc/meminfo)
disk=$(df -BG --output=avail /var | tail -1 | tr -dc 0-9)
echo "memory ${mem} GB, free disk on /var ${disk} GB"
[ "$mem" -ge 2 ] || warn "under 2 GB of memory: the cluster alone needs about 1 GB"
[ "$disk" -ge 20 ] || warn "under 20 GB free on /var: chain data needs much more on the servers running nodes"
wg=no; modprobe wireguard 2>/dev/null && wg=yes
echo "wireguard in the kernel: $wg"
fresh=yes
if command -v k3s >/dev/null; then
  # k3s from before: kept when it works, else (a failed install, say) removed when you agree
  ok=no; echo "k3s is installed here: checking it works (up to a minute)"
  for _ in $(seq 20); do grep -q " Ready" <<<"$(k3s kubectl get nodes 2>/dev/null)" && { ok=yes; break; }; sleep 3; done
  if [ $ok = yes ]; then
    fresh=no; echo "k3s already runs here: $(k3s --version | head -1); kept"
  else
    warn "k3s is installed here but does not work (an earlier install that failed?)"
    confirm "Remove it and install fresh? Everything in that cluster is deleted" n || die "kept as it is. To remove it yourself: bash uninstall.sh"
    /usr/local/bin/k3s-uninstall.sh >/dev/null 2>&1 || true
    rm -rf /etc/rancher/k3s
    systemctl disable --now node-man-public-ip.service 2>/dev/null || true
    echo "removed"
  fi
fi
if [ $fresh = yes ]; then
  busy=$(ss -ltnH '( sport = :80 or sport = :443 or sport = :6443 )' | awk '{print $4}' | tr '\n' ' ')
  [ -z "$busy" ] || die "ports in use: $busy (another web server or cluster?). Stop it first."
fi

if [ $fresh = yes ]; then
  say "The cluster (k3s $K3S_VERSION)"
  pub=$(curl -fsS --max-time 5 https://api.ipify.org || true)
  ip=$(ask "This server's public IP" "${pub:-$(hostname -I | awk '{print $1}')}")
  name=$(ask "Its name in the dashboard (lowercase letters, digits, dashes)" "$(hostname -s)")
  # a node name: lowercase, digits and dashes (k3s does not start with another; "NIRA Panel" hung the install)
  name=$(tr "A-Z _." "a-z---" <<<"$name" | tr -cd "a-z0-9-" | sed "s/^-*//; s/-*$//" | cut -c1-63)
  [ -n "$name" ] || die "no usable name"
  echo "name: $name"
  san=$(ask "Extra name for the control plane, e.g. cp.example.org (empty: none)" "")
  mkdir -p /etc/rancher/k3s
  umask 077
  {
    echo "node-name: $name"
    echo "node-external-ip: $ip"
    echo "tls-san: [$ip${san:+, $san}]"
    if [ $wg = yes ]; then echo "flannel-backend: wireguard-native"; else warn "no wireguard: traffic between servers unencrypted (vxlan)" >&2; fi
    echo "flannel-external-ip: true"
    echo "cluster-init: true"
    echo "secrets-encryption: true"
    echo 'etcd-snapshot-schedule-cron: "0 */6 * * *"'
    echo "etcd-snapshot-retention: 28"
  } > /etc/rancher/k3s/config.yaml
  if confirm "Copy the cluster backups (etcd snapshots, every 6 hours) to S3 or Cloudflare R2?" n; then
    ep=$(ask "S3 endpoint (R2: <account id>.r2.cloudflarestorage.com)" "")
    {
      echo "etcd-s3: true"
      echo "etcd-s3-endpoint: $ep"
      echo "etcd-s3-region: $(ask "Region (R2: auto)" auto)"
      echo "etcd-s3-bucket: $(ask "Bucket" nira-backups)"
      echo "etcd-s3-folder: etcd"
      echo "etcd-s3-access-key: $(ask "Access key ID" "")"
      echo "etcd-s3-secret-key: $(secret "Secret access key (not shown)")"
    } >> /etc/rancher/k3s/config.yaml
  fi
  umask 022
  if ! grep -qw "$ip" <<<"$(hostname -I)"; then
    # behind NAT (AWS, GCP, a home router): the API is advertised on the public IP, which pods on this
    # server must reach too: the IP on the loopback, before k3s starts, on every boot
    warn "$ip is not on this server's interfaces (NAT): adding it to the loopback"
    cat > /etc/systemd/system/node-man-public-ip.service <<EOF
[Unit]
Description=public IP $ip on lo (behind NAT), for k3s
Before=k3s.service
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'ip addr add $ip/32 dev lo || true'
[Install]
WantedBy=multi-user.target
EOF
    systemctl enable --now node-man-public-ip.service
  fi
  if command -v ufw >/dev/null && grep -q "Status: active" <<<"$(ufw status)"; then
    confirm "ufw is on: allow SSH, HTTP/HTTPS and the cluster's own traffic?" y && {
      ufw allow 22/tcp; ufw allow 80,443/tcp; ufw allow from 10.42.0.0/16; ufw allow from 10.43.0.0/16; }
    echo "Each server you add later must reach this one on 6443/tcp and 51820/udp (wireguard)."
  fi
  curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION="$K3S_VERSION" sh -s - server
  until grep -q " Ready" <<<"$(k get nodes 2>/dev/null)"; do sleep 3; done
  k get nodes
  echo
  echo "Save the server token in your password manager now: a backup cannot be restored without it."
  echo "  cat /var/lib/rancher/k3s/server/token"
fi
node=$(k get nodes -o jsonpath='{.items[0].metadata.name}')

say "node-man"
yaml=${NODE_MAN_YAML:-$here/node-man.yaml}
if [ ! -f "$yaml" ]; then
  yaml=$(mktemp); curl -fsSL -o "$yaml" https://github.com/nnlgsakib/node-man/releases/latest/download/node-man.yaml \
    || die "no node-man.yaml next to this script and no download: get it from the release page"
fi
k apply -f "$yaml" >/dev/null
k -n node-man rollout status deploy/node-man-ui --timeout=300s
k -n node-man rollout status deploy/node-man --timeout=300s

say "Reaching the dashboard"
echo "  1) my domain, HTTPS with Let's Encrypt (a DNS A record to this server first)"
echo "  2) this server's IP, HTTPS with a self-signed certificate (the browser warns once)"
echo "  3) nothing public: an SSH tunnel from your PC (Cloudflare Tunnel can be set later in Settings)"
how=$(ask "Which" 1)
ing() { # $1: host (empty: any), $2: certresolver annotation line (empty: none)
  local tls="" host=""; [ -z "$1" ] || { tls="tls: [{hosts: [$1]}]"; host="host: $1"; }
  k apply -f - >/dev/null <<EOF
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: node-man-ui
  namespace: node-man
  annotations:
    traefik.ingress.kubernetes.io/router.entrypoints: websecure
    $2
spec:
  $tls
  rules:
    - $host
      http:
        paths: [{path: /, pathType: Prefix, backend: {service: {name: node-man-ui, port: {number: 80}}}}]
EOF
}
edge() { # Traefik on this server only; $1: the Let's Encrypt email (empty: no ACME)
  local acme=""; [ -z "$1" ] || acme="certificatesResolvers: {letsencrypt: {acme: {email: $1, storage: /data/acme.json, httpChallenge: {entryPoint: web}}}}"
  k label node "$node" svccontroller.k3s.cattle.io/enablelb=true --overwrite >/dev/null
  k apply -f - >/dev/null <<EOF
apiVersion: helm.cattle.io/v1
kind: HelmChartConfig
metadata: {name: traefik, namespace: kube-system}
spec:
  valuesContent: |-
    $acme
    persistence: {enabled: true}
    deployment: {replicas: 1}
    updateStrategy: {type: Recreate}
    nodeSelector: {kubernetes.io/hostname: $node}
    service: {spec: {externalTrafficPolicy: Local}}
    ports: {web: {http: {redirections: {entryPoint: {to: websecure, scheme: https, permanent: true}}}}}
EOF
}
ip=$(k get node "$node" -o jsonpath='{.metadata.annotations.k3s\.io/external-ip}')
ip=${ip:-$(hostname -I | awk '{print $1}')}
case $how in
  1)
    host=$(ask "Dashboard name, e.g. dashboard.example.org" "")
    [ -n "$host" ] || die "a name is needed"
    email=$(ask "Email for Let's Encrypt (expiry notices)" "")
    got=$(getent ahostsv4 "$host" | awk '{print $1; exit}' || true)
    [ "$got" = "$ip" ] || warn "$host resolves to '${got:-nothing}', not $ip: the certificate comes once the A record is right"
    edge "$email"; ing "$host" "traefik.ingress.kubernetes.io/router.tls.certresolver: letsencrypt"
    url="https://$host";;
  2) edge ""; ing "" "traefik.ingress.kubernetes.io/router.tls: \"true\""; url="https://$ip";;
  *)
    cip=$(k -n node-man get svc node-man-ui -o jsonpath='{.spec.clusterIP}')
    url="http://localhost:8080   after, on your PC:  ssh -N -L 8080:$cip:80 root@$ip";;
esac

say "Done"
tok=""
for _ in $(seq 30); do tok=$(k -n node-man logs deploy/node-man-ui 2>/dev/null | grep -o "setup token.*" | tail -1) && [ -n "$tok" ] && break; sleep 2; done
echo "Dashboard: $url"
if [ -n "$tok" ]; then echo "First login, the $tok"; echo "Then a password and your authenticator app (guide: docs/guide.md, section 4)."
else echo "No setup token in the log: the account exists already. Log in with your password and code."; fi
