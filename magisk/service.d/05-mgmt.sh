#!/system/bin/sh
# /data/adb/service.d/05-mgmt.sh — Magisk late_start service.
# Запускает сервисы управления rescue-слоя (tailscaled, gwsshd), каждый под своим
# run-svc.sh. Работают и в безопасном режиме: это каналы восстановления.

GW_ROOT=/data/gw
R=$GW_ROOT/rescue
[ -f "$R/run-svc.sh" ] || exit 0

for def in "$R"/services/*.sh; do
    [ -f "$def" ] || continue
    name=$(basename "$def" .sh)
    nohup /system/bin/sh "$R/run-svc.sh" "$name" </dev/null >/dev/null 2>&1 &
done
