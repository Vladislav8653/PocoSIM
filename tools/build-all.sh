#!/bin/sh
# build-all.sh — собрать всё, что нужно телефону (на Mac: Go, Docker, python3, curl).
#   rescue/gwbot/gwbot, rescue/gwsshd/gwsshd, gateway/{gatewayd,smsd}, tools/sipdump/sipdump — Go, linux/arm64
#   vendor/tailscale/                 — если нет: tools/fetch-tailscale.sh
#   chroot/debian-rootfs.tgz          — если нет: chroot/build.sh (Debian trixie + baresip)
#   chroot/baresip-patch/{baresip,libre.so.1} — если нет: chroot/baresip-patch/build.sh
# FORCE=1 — пересобрать и то, что уже есть.
set -e
cd "$(dirname "$0")/.."
export PATH=/opt/homebrew/bin:$PATH

for m in rescue/gwbot rescue/gwsshd gateway/gatewayd gateway/smsd tools/sipdump; do
    n=$(basename "$m")
    (cd "$m" && go vet ./... && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o "$n" .)
    echo "собран $m/$n"
done
(cd gateway/gatewayd && go test ./...)
(cd gateway/smsd && go test ./...)

[ -z "$FORCE" ] && [ -x vendor/tailscale/tailscaled ] || sh tools/fetch-tailscale.sh
[ -z "$FORCE" ] && [ -f chroot/debian-rootfs.tgz ] || sh chroot/build.sh
[ -z "$FORCE" ] && [ -f chroot/baresip-patch/baresip ] && [ -f chroot/baresip-patch/libre.so.1 ] || sh chroot/baresip-patch/build.sh
echo "готово"
