#!/bin/sh
# mkrelease.sh [версия] — (на Mac) собрать релиз шлюза dist/gw-<версия>.tgz:
#   start, stop, gateway.conf, services/, etc/baresip/, bin/{gatewayd,smsd,gwchroot}
# Установка: scp на Poco → gw install <файл> → gw apply <версия> → gw confirm
set -e
cd "$(dirname "$0")/.."
VER=${1:-gw-$(date +%Y%m%d-%H%M)}
export PATH=/opt/homebrew/bin:$PATH
for m in gatewayd smsd; do
    (cd gateway/$m && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o $m .)
done
T=$(mktemp -d)
mkdir -p "$T/bin" "$T/services" "$T/etc"
cp gateway/start gateway/stop gateway/gateway.conf "$T/"
cp gateway/services/*.sh "$T/services/"
cp -r gateway/etc/baresip "$T/etc/"
cp gateway/gatewayd/gatewayd gateway/smsd/smsd gateway/bin/gwchroot "$T/bin/"
# baresip 1.1.0 с патчем symmetric RTP (chroot/baresip-patch, собирается в Docker)
[ -f chroot/baresip-patch/baresip ] && cp chroot/baresip-patch/baresip "$T/bin/baresip"
# libre 2.0.1 с патчем: маршруты sips: (sip.linphone.org) через TLS
[ -f chroot/baresip-patch/libre.so.1 ] && cp chroot/baresip-patch/libre.so.1 "$T/bin/libre.so.1"
echo "$VER" > "$T/VERSION"
chmod 755 "$T/start" "$T/stop" "$T"/services/*.sh "$T"/bin/*
mkdir -p dist
COPYFILE_DISABLE=1 tar czf "dist/$VER.tgz" --no-xattrs --no-mac-metadata --no-fflags -C "$T" .
rm -rf "$T"
echo "dist/$VER.tgz"
