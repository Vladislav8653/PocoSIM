#!/system/bin/sh
# /data/adb/service.d/10-gateway.sh — Magisk late_start service.
# Ждёт загрузки Android и выполняет `gw boot`: счётчик загрузок, автооткат
# неподтверждённого релиза, безопасный режим, запуск текущего релиза.
# (На этапе 4 здесь же будет запускаться gw-supervisor.)

GW_ROOT=/data/gw
GW=$GW_ROOT/rescue/gw
[ -f "$GW" ] || exit 0
[ -f "$GW_ROOT/state/disable_gateway" ] && exit 0

(
    i=0
    while [ "$(getprop sys.boot_completed)" != 1 ] && [ $i -lt 120 ]; do
        sleep 5; i=$((i + 1))
    done
    sleep 10
    /system/bin/sh "$GW" boot
) </dev/null >>"$GW_ROOT/log/boot.log" 2>&1 &
