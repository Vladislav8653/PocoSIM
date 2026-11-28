#!/system/bin/sh
# Сервис tailscaled (официальный статический бинарник linux/arm64).
# Режим: TUN (tailscale0) по умолчанию; запасной — userspace-networking
# (gw ts-mode userspace). Настройки — /data/gw/rescue/tailscale.env.
#
# Особенности Android: /dev/net/tun нет (есть /dev/tun) — делаем ссылку;
# resolv.conf нет — tailscaled сам находит control plane через DERP (bootstrap DNS).

D=/data/gw/rescue/tailscale
# Каталог логов задаём явно: иначе при загрузке (без HOME) tailscaled паникует
# "no safe place found to store log state".
export TS_LOGS_DIR="$D/logs"
mkdir -p "$D" "$TS_LOGS_DIR"
TS_TUN=tailscale0
[ -f /data/gw/rescue/tailscale.env ] && . /data/gw/rescue/tailscale.env

if [ "$TS_TUN" != userspace-networking ] && [ ! -e /dev/net/tun ]; then
    mkdir -p /dev/net
    ln -sf /dev/tun /dev/net/tun
fi

exec /data/gw/rescue/bin/tailscaled \
    --state="$D/tailscaled.state" \
    --statedir="$D" \
    --socket=/data/gw/run/tailscaled.sock \
    --port=41641 \
    --tun="$TS_TUN"
