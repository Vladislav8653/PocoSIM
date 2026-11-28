# baresip 1.1.0 (исходный пакет Debian trixie) с патчем symmetric RTP.
# Собирается только бинарник (build.sh: make ... baresip); модули остаются пакетные — та же версия и ABI.
FROM debian:trixie
RUN sed -i 's/^Types: deb$/Types: deb deb-src/' /etc/apt/sources.list.d/debian.sources && \
    apt-get update && apt-get install -y --no-install-recommends build-essential dpkg-dev quilt ca-certificates \
      libre-dev librem-dev libssl-dev zlib1g-dev pkg-config
WORKDIR /src
RUN apt-get source baresip
COPY symmetric-rtp.patch /src/
RUN cd baresip-1.1.0 && patch -p1 < ../symmetric-rtp.patch
