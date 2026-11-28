#!/system/bin/sh
# audiocheck.sh — проверки аудиотракта шлюза (открытые вопросы 1, 2, 3, 5).
#
# Запуск из Termux (от root):
#   su -c "sh /data/local/tmp/ta/audiocheck.sh <команда> [аргументы]"
#
# Команды:
#   watch            — монитор: логирует КАЖДОЕ изменение состояния вызова
#                      (telephony.registry) и ключевых mixer-контролов (вопросы 2, 5)
#   state            — однократно напечатать разобранное состояние вызова
#   snap <метка>     — сохранить полные дампы telephony.registry и telecom
#   gw on|off        — включить/выключить режим шлюза (TX_DEC=0 + инъекция + захват)
#   long [сек] [wav] — длинный duplex-тест (вопросы 1, 3), по умолчанию 600 с
#
# Результаты: /sdcard/gwtest/ (переопределяется переменной OUT).

export PATH=/system/bin:/system/xbin:/vendor/bin:$PATH

OUT=${OUT:-/sdcard/gwtest}
CARD=${CARD:-0}
INTERVAL=${INTERVAL:-0.5}

DEC_IDX="0 1 2 3 4 5 6 7"
DEC_NORMAL=84
CTL_INJ='Incall_Music_2 Audio Mixer MultiMedia9'
CTL_CAP='MultiMedia1 Mixer VOC_REC_DL'
CTL_TX1='VoiceMMode1_Tx Mixer TX_CDC_DMA_TX_3_MMode1'
CTL_TX2='VoiceMMode2_Tx Mixer TX_CDC_DMA_TX_3_MMode2'
CTL_INJ1='Incall_Music Audio Mixer MultiMedia9'
PCM_PLAY=27
PCM_CAP=0

mkdir -p "$OUT"

stamp() { echo "$(date +%H:%M:%S) up=$(cut -d' ' -f1 /proc/uptime)"; }

# Значение контрола (первый канал): число для INT, On/Off для BOOL; '?' если контрола нет.
# Формат этой прошивки: "TX_DEC0 Volume: 84 (dsrange 0->124)", "...MultiMedia9: Off Off".
mixget() {
    v=$(tinymix -D "$CARD" "$1" 2>/dev/null | sed -e 's/^[^:]*: *//' | awk 'NR==1 {print $1}')
    echo "${v:-?}"
}

mixstate() {
    d=""
    for i in $DEC_IDX; do d="$d$(mixget "TX_DEC$i Volume") "; done
    echo "DEC[${d% }] INJ2=$(mixget "$CTL_INJ") INJ1=$(mixget "$CTL_INJ1") CAP=$(mixget "$CTL_CAP") TX1=$(mixget "$CTL_TX1") TX2=$(mixget "$CTL_TX2")"
}

# Компактное состояние вызова по каждому Phone Id.
# PreciseCallState: -1 NOT_VALID, 0 IDLE, 1 ACTIVE, 2 HOLDING, 3 DIALING,
#                   4 ALERTING, 5 INCOMING, 6 WAITING, 7 DISCONNECTED, 8 DISCONNECTING
# mCallState:       0 IDLE, 1 RINGING, 2 OFFHOOK
callstate_from() {
    awk '
    /^[ \t]*Phone Id=/ { s=$0; sub(/^[ \t]*Phone Id=/, "", s); ph=s; next }
    /^[ \t]*(mCallState|mRingingCallState|mForegroundCallState|mBackgroundCallState|mPreciseCallState|mCallNetworkType|mCallIncomingNumber|mCallDisconnectCause)=/ {
        s=$0; sub(/^[ \t]*/, "", s)
        gsub(/Ringing call state: /, "R", s); gsub(/Foreground call state: /, "F", s)
        gsub(/Background call state: /, "B", s); gsub(/Precise disconnect cause: /, "pdc", s)
        gsub(/Disconnect cause: /, "dc", s)
        sub(/^mCallState=/, "cs=", s); sub(/^mRingingCallState=/, "ring=", s)
        sub(/^mForegroundCallState=/, "fg=", s); sub(/^mBackgroundCallState=/, "bg=", s)
        sub(/^mPreciseCallState=/, "precise=", s); sub(/^mCallNetworkType=/, "net=", s)
        sub(/^mCallIncomingNumber=/, "num=", s); sub(/^mCallDisconnectCause=/, "disc=", s)
        printf "[%s] %s  ", (ph == "" ? "-" : ph), s
    }'
}

callstate() {
    r=$(timeout 5 dumpsys telephony.registry 2>/dev/null | callstate_from)
    echo "${r:-(поля состояния не найдены — пришлите snap)}"
}

logline() { echo "$1"; [ -n "$LOG" ] && echo "$1" >> "$LOG"; }

cmd_state() { callstate; echo; mixstate; }

cmd_watch() {
    LOG="$OUT/watch_$(date +%Y%m%d_%H%M%S).log"
    t0=$(date +%s); mixstate >/dev/null; callstate >/dev/null; t1=$(date +%s)
    logline "# watch: лог $LOG, интервал $INTERVAL с, один цикл ~$((t1 - t0)) с. Ctrl+C — выход."
    logline "# cs: 0 IDLE 1 RINGING 2 OFFHOOK | precise R/F/B: 0 IDLE 1 ACTIVE 2 HOLD 3 DIALING 4 ALERTING 5 INCOMING 6 WAITING 7 DISC 8 DISCONNECTING"
    pcs=""; pmx=""
    while :; do
        cs=$(callstate); mx=$(mixstate)
        [ "$cs" != "$pcs" ] && { logline "$(stamp) CALL $cs"; pcs=$cs; }
        [ "$mx" != "$pmx" ] && { logline "$(stamp) MIX  $mx"; pmx=$mx; }
        sleep "$INTERVAL"
    done
}

cmd_snap() {
    label=${1:-x}
    tag="$(date +%H%M%S)_$label"
    timeout 10 dumpsys telephony.registry > "$OUT/snap_${tag}_registry.txt" 2>&1
    timeout 10 dumpsys telecom > "$OUT/snap_${tag}_telecom.txt" 2>&1
    echo "сохранено: $OUT/snap_${tag}_registry.txt, $OUT/snap_${tag}_telecom.txt"
}

gw_on() {
    for i in $DEC_IDX; do tinymix -D "$CARD" "TX_DEC$i Volume" 0; done
    tinymix -D "$CARD" "$CTL_INJ" 1
    tinymix -D "$CARD" "$CTL_CAP" 1
}

gw_off() {
    tinymix -D "$CARD" "$CTL_CAP" 0
    tinymix -D "$CARD" "$CTL_INJ" 0
    for i in $DEC_IDX; do tinymix -D "$CARD" "TX_DEC$i Volume" "$DEC_NORMAL"; done
}

cmd_gw() {
    case "$1" in
        on)  gw_on;  echo "режим шлюза ВКЛ";  mixstate ;;
        off) gw_off; echo "режим шлюза ВЫКЛ"; mixstate ;;
        *)   echo "использование: gw on|off"; exit 1 ;;
    esac
}

pcmstate() {
    s=$(grep -m1 '^state:' "/proc/asound/card$CARD/pcm$1/sub0/status" 2>/dev/null | awk '{print $2}')
    echo "${s:-closed}"
}

# Сеть/качество вызова из одного дампа telephony.registry.
netinfo() {
    d=$(timeout 5 dumpsys telephony.registry 2>/dev/null)
    # звонки идут по 3G (CS): берём WCDMA rscp/ecno, для LTE — rsrp; 2147483647 = «нет данных»
    sig=$(echo "$d" | grep -m1 'mSignalStrength=' | grep -oE '(rscp|ecno|rsrp|rsrq)=-?[0-9]+|primary=[A-Za-z]+' | grep -v 2147483647 | head -4 | tr '\n' ' ')
    cq=$(echo "$d" | grep -m1 'mCallQuality=' | grep -oE '(downlinkCallQualityLevel|numRtpPacketsNotReceived|numRtpPacketsTransmittedLost|averageRelativeJitter|codecType)=-?[0-9]+' | tr '\n' ' ')
    cn=$(echo "$d" | grep -m1 -E '^[[:space:]]*mCallNetworkType=' | sed 's/^[[:space:]]*mCallNetworkType=/callnet=/')
    echo "net=$(getprop gsm.network.type) $cn sig[${sig% }] cq[${cq% }]"
}

LONG_CAP=""; LONG_PLAY=""
long_cleanup() {
    trap - INT TERM EXIT
    [ -n "$LONG_CAP" ] && kill -INT "$LONG_CAP" 2>/dev/null
    [ -n "$LONG_PLAY" ] && kill "$LONG_PLAY" 2>/dev/null
    sleep 1
    gw_off >/dev/null 2>&1
    logline "$(stamp) режим шлюза выключен, DEC=$(mixget 'TX_DEC0 Volume')"
}

cmd_long() {
    dur=${1:-600}
    wav=${2:-/data/local/tmp/ta/tone600.wav}
    [ -f "$wav" ] || { echo "нет $wav — создайте тон (см. docs/audio-tests.md)"; exit 1; }
    if ! timeout 5 dumpsys telephony.registry | grep -qE '^[[:space:]]*mCallState=2'; then
        echo "нет активного звонка (mCallState=2). Сначала ответьте на звонок."; exit 1
    fi
    tag=$(date +%Y%m%d_%H%M%S)
    cap="$OUT/long_${tag}_dl.wav"
    LOG="$OUT/long_${tag}.log"
    logline "# long: $dur с, тон $wav, запись $cap"
    logline "$(stamp) до: $(mixstate)"
    trap 'long_cleanup; exit 130' INT TERM
    trap long_cleanup EXIT
    gw_on >/dev/null
    tinycap "$cap" -D "$CARD" -d "$PCM_CAP" -c 1 -r 48000 -T "$dur" >>"$LOG" 2>&1 &
    LONG_CAP=$!
    tinyplay "$wav" -D "$CARD" -d "$PCM_PLAY" >>"$LOG" 2>&1 &
    LONG_PLAY=$!
    t0=$(date +%s); play_done=0
    while kill -0 "$LONG_CAP" 2>/dev/null; do
        el=$(( $(date +%s) - t0 ))
        logline "t=${el}s play=$(pcmstate ${PCM_PLAY}p) cap=$(pcmstate ${PCM_CAP}c) DEC0=$(mixget 'TX_DEC0 Volume') INJ2=$(mixget "$CTL_INJ") $(netinfo)"
        if [ $play_done = 0 ] && ! kill -0 "$LONG_PLAY" 2>/dev/null; then
            logline "!! tinyplay завершился на ${el}s"; play_done=1
        fi
        sleep 10
    done
    wait "$LONG_CAP" 2>/dev/null; rc=$?
    LONG_CAP=""
    logline "$(stamp) tinycap завершён rc=$rc, размер $(stat -c %s "$cap" 2>/dev/null) байт"
    long_cleanup
    chmod 644 "$cap" "$LOG" 2>/dev/null
    echo
    echo "Готово. Анализ (в Termux, без su):"
    echo "  python \$HOME/PocoSIM/tests/audio/wavgaps.py $cap"
}

case "$1" in
    watch) cmd_watch ;;
    state) cmd_state ;;
    snap)  shift; cmd_snap "$@" ;;
    gw)    shift; cmd_gw "$@" ;;
    long)  shift; cmd_long "$@" ;;
    *) sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'; exit 1 ;;
esac
