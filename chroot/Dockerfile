# Debian trixie arm64 rootfs для chroot на Poco: только baresip и минимум утилит.
FROM debian:trixie
RUN apt-get update && \
    apt-get install -y --no-install-recommends baresip-core alsa-utils procps iproute2 ca-certificates && \
    apt-get clean && rm -rf /var/lib/apt/lists/* /usr/share/doc/* /usr/share/man/* /usr/share/locale/*
