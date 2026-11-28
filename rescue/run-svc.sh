#!/system/bin/sh
# run-svc.sh <имя> — держит сервис rescue-слоя запущенным (простой supervisor).
#
# Описание сервиса: /data/gw/rescue/services/<имя>.sh — должен сделать `exec` демона
# в foreground. Перезапуск с нарастающей паузой; state/disable_<имя> — сервис остановлен
# (gw svc stop/start). Каждый сервис — свой независимый цикл: падение одного не трогает другие.

GW_ROOT=/data/gw
R=$GW_ROOT/rescue
# аргумент — имя сервиса rescue-слоя или путь к сервису релиза (…/services/<имя>.sh)
case "$1" in
    */*) DEF=$1; NAME=$(basename "$1" .sh) ;;
    *)   NAME=$1; DEF=$R/services/$NAME.sh ;;
esac
OUT=$GW_ROOT/log/$NAME.log
LPID=$GW_ROOT/run/$NAME.svc       # pid этого цикла
CPID=$GW_ROOT/run/$NAME.pid       # pid демона (gw status показывает *.pid)
DIS=$GW_ROOT/state/disable_$NAME

export PATH=/system/bin:/system/xbin:/vendor/bin:$R:$R/bin:$PATH
# При загрузке Magisk не задаёт HOME/TMPDIR, а /tmp и /var на Android нет —
# программы, ищущие $HOME/.cache или временный каталог, падают (tailscaled так и падал).
export HOME=/data/gw TMPDIR=/data/local/tmp
umask 077
[ -n "$NAME" ] && [ -f "$DEF" ] || { echo "нет сервиса $NAME ($DEF)"; exit 1; }
mkdir -p "$GW_ROOT/log" "$GW_ROOT/run" "$GW_ROOT/state"

if [ -f "$LPID" ]; then
    old=$(cat "$LPID")
    if [ -n "$old" ] && [ "$old" != $$ ] && grep -q "run-svc" "/proc/$old/cmdline" 2>/dev/null; then
        echo "$NAME уже под надзором (pid $old)"
        exit 0
    fi
fi
echo $$ > "$LPID"
echo -1000 > /proc/$$/oom_score_adj 2>/dev/null

log() { echo "$(date '+%F %T') [run-svc] $*" >> "$OUT"; }

fails=0
while :; do
    if [ -f "$DIS" ]; then
        sleep 10
        continue
    fi
    if [ -f "$OUT" ] && [ "$(stat -c %s "$OUT" 2>/dev/null || echo 0)" -gt 1048576 ]; then
        mv -f "$OUT" "$OUT.1"
    fi
    t0=$(date +%s)
    log "старт $NAME"
    # Вывод — через pipe, а не прямо в файл: команды Android (settings, svc, cmd, dumpsys)
    # передают system_server свои stdout/stderr, а писать в файлы /data/gw
    # (system_data_root_file) ему запрещает SELinux — транзакция падает.
    # Внутренний sh записывает свой pid и делает exec сервиса (pid сохраняется).
    /system/bin/sh -c 'echo $$ > "$1"; exec /system/bin/sh "$2"' run-svc "$CPID" "$DEF" </dev/null 2>&1 \
        | cat >> "$OUT" &
    wait $!         # cat завершится, когда сервис закроет pipe
    rc=$?
    rm -f "$CPID"
    dt=$(( $(date +%s) - t0 ))
    log "$NAME завершился rc=$rc через ${dt} с"
    if [ $dt -lt 60 ]; then fails=$((fails + 1)); else fails=0; fi
    s=$((fails * 10 + 2))
    [ $s -gt 300 ] && s=300
    sleep $s
done
