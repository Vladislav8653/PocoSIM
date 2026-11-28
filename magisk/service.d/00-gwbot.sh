#!/system/bin/sh
# /data/adb/service.d/00-gwbot.sh — Magisk late_start service.
# Аварийный бот стартует первым и отдельно от supervisor (10-gateway.sh):
# сломанная платформа не должна утянуть за собой канал восстановления.
# Не ждём sys.boot_completed: бот сам повторяет попытки, пока не появится сеть.

GW_ROOT=/data/gw
[ -f "$GW_ROOT/rescue/run-gwbot.sh" ] || exit 0
[ -f "$GW_ROOT/state/disable_gwbot" ] && exit 0   # ручной выключатель для отладки

nohup /system/bin/sh "$GW_ROOT/rescue/run-gwbot.sh" </dev/null >/dev/null 2>&1 &
