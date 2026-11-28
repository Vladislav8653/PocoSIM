#!/bin/sh
# fetch-tailscale.sh [версия] — скачать официальный статический Tailscale для linux/arm64
# с pkgs.tailscale.com, проверить SHA-256 и распаковать в vendor/tailscale/.
# Без аргумента — текущая стабильная версия.
set -e
cd "$(dirname "$0")/.."
VER=$1
if [ -z "$VER" ]; then
    VER=$(curl -fsS 'https://pkgs.tailscale.com/stable/?mode=json' \
        | python3 -c 'import json,sys; print(json.load(sys.stdin)["TarballsVersion"])')
fi
F=tailscale_${VER}_arm64.tgz
mkdir -p vendor/tailscale
cd vendor
[ -f "$F" ] || curl -fsSO "https://pkgs.tailscale.com/stable/$F"
curl -fsS "https://pkgs.tailscale.com/stable/$F.sha256" -o "$F.sha256"
want=$(cat "$F.sha256"); got=$(shasum -a 256 "$F" | awk '{print $1}')
[ "$want" = "$got" ] || { echo "SHA-256 не совпадает: $got != $want"; exit 1; }
tar xzf "$F" -C tailscale --strip-components 1 "tailscale_${VER}_arm64/tailscaled" "tailscale_${VER}_arm64/tailscale"
echo "$VER" > tailscale/VERSION
echo "Tailscale $VER: vendor/tailscale/{tailscaled,tailscale} (SHA-256 ок)"
