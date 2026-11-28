#!/system/bin/sh
# run-gwbot.sh — держит gwbot запущенным: перезапуск с backoff,
# после 5 быстрых падений подряд — откат на gwbot.prev.
# Запускается из /data/adb/service.d/00-gwbot.sh, независимо от supervisor.

GW_ROOT=/data/gw
R=$GW_ROOT/rescue
BIN=$R/bin/gwbot
CONF=$R/gwbot.conf
OUT=$GW_ROOT/log/gwbot.out
PIDF=$GW_ROOT/run/run-gwbot.pid
WAKELOCK=${WAKELOCK:-1}   # телефон всегда на зарядке: не даём CPU засыпать

export PATH=/system/bin:/system/xbin:/vendor/bin:$R:$PATH
umask 077
mkdir -p "$GW_ROOT/log" "$GW_ROOT/run" "$GW_ROOT/state" "$GW_ROOT/spool/outbox"

if [ -f "$PIDF" ]; then
    old=$(cat "$PIDF")
    if [ -n "$old" ] && [ "$old" != $$ ] && grep -q run-gwbot "/proc/$old/cmdline" 2>/dev/null; then
        echo "run-gwbot уже работает (pid $old)"
        exit 0
    fi
fi
echo $$ > "$PIDF"

echo -1000 > /proc/$$/oom_score_adj 2>/dev/null   # наследуется gwbot
[ "$WAKELOCK" = 1 ] && echo gwbot > /sys/power/wake_lock 2>/dev/null

log() { echo "$(date '+%F %T') [run-gwbot] $*" >> "$OUT"; }

fails=0
while :; do
    if [ -f "$OUT" ] && [ "$(stat -c %s "$OUT" 2>/dev/null || echo 0)" -gt 1048576 ]; then
        mv -f "$OUT" "$OUT.1"
    fi
    if [ ! -x "$BIN" ]; then
        log "нет $BIN"
        sleep 60
        continue
    fi
    t0=$(date +%s)
    log "старт $BIN"
    "$BIN" -c "$CONF" >>"$OUT" 2>&1
    rc=$?
    dt=$(( $(date +%s) - t0 ))
    log "выход rc=$rc через ${dt} с"

    if [ $rc -eq 2 ]; then          # ошибка конфига — бинарник не виноват
        sleep 60
        continue
    fi
    if [ $dt -lt 60 ]; then fails=$((fails + 1)); else fails=0; fi
    if [ $fails -ge 5 ] && [ -x "$BIN.prev" ]; then
        log "5 быстрых падений подряд — откат на gwbot.prev"
        mv -f "$BIN" "$BIN.bad"
        cp -p "$BIN.prev" "$BIN"
        fails=0
    fi
    s=$((fails * 10 + 2))
    [ $s -gt 300 ] && s=300
    sleep $s
done
