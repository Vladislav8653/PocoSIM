#!/bin/sh
# Сборка rootfs: chroot/debian-rootfs.tgz (на Mac с Docker, Apple Silicon = linux/arm64 нативно).
set -e
cd "$(dirname "$0")"
docker build --platform linux/arm64 -t pocosim-chroot .
cid=$(docker create --platform linux/arm64 pocosim-chroot)
docker export "$cid" | gzip -9 > debian-rootfs.tgz
docker rm "$cid" >/dev/null
ls -lh debian-rootfs.tgz
