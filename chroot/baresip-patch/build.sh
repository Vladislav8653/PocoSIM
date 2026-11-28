#!/bin/sh
# build.sh — собрать в Docker (linux/arm64) пропатченные baresip 1.1.0 и libre 2.0.1 из
# исходных пакетов Debian trixie. Результат: chroot/baresip-patch/{baresip,libre.so.1}.
#   symmetric-rtp.patch     — baresip отвечает RTP туда, откуда он реально приходит
#   libre-sips-route.patch  — libre отправляет запросы по маршрутам sips: (sip.linphone.org) через TLS
set -e
cd "$(dirname "$0")"

docker build --platform linux/arm64 -t pocosim-baresip-build -f Dockerfile .
docker run --rm --platform linux/arm64 -v "$PWD":/out pocosim-baresip-build sh -c '
    cd /src/baresip-1.1.0 &&
    make -j8 V=0 PREFIX=/usr RELEASE=1 MODULES= LIBRE_MK=/usr/share/re/re.mk baresip >/tmp/b.log 2>&1 || { tail -20 /tmp/b.log; exit 1; }
    strip baresip && cp baresip /out/baresip'

docker build --platform linux/arm64 -t pocosim-libre-build -f Dockerfile.libre .
docker run --rm --platform linux/arm64 -v "$PWD":/out pocosim-libre-build \
    sh -c 'cp -L /src/libre-2.0.1/debian/libre1/usr/lib/aarch64-linux-gnu/libre.so.1 /out/libre.so.1'

ls -l baresip libre.so.1
