#!/system/bin/sh
# Сервис chargectl: держит заряд батареи в пределах LO..HI (по умолчанию 60–80 %),
# останавливает заряд при перегреве и сообщает в Telegram о пропаже/возврате питания
# (отключение света) и о низком заряде во время отключения.
#
# battery_charging_enabled=0 останавливает заряд батареи, но телефон продолжает
# питаться от USB. Настройки — /data/gw/rescue/charge.env (CHG_LO, CHG_HI, CHG_TEMP_MAX).

PS=/sys/class/power_supply
NODE=$PS/battery/battery_charging_enabled
[ -w "$NODE" ] || NODE=$PS/battery/charging_enabled
CHG_LO=60
CHG_HI=80
CHG_TEMP_MAX=45     # °C — выше этого заряд стоп
[ -f /data/gw/rescue/charge.env ] && . /data/gw/rescue/charge.env

log() { echo "$(date '+%F %T') [chargectl] $*"; }
notify() { /data/gw/rescue/gw notify "$*" 2>/dev/null; }
rd() { cat "$1" 2>/dev/null; }
set_chg() { [ "$(rd "$NODE")" = "$1" ] && return; echo "$1" > "$NODE" && log "заряд $([ "$1" = 1 ] && echo ВКЛ || echo ВЫКЛ): $2"; }

# При остановке сервиса заряд всегда возвращаем — иначе батарея может разрядиться.
trap 'echo 1 > "$NODE"; log "остановлен, заряд включён"; exit 0' INT TERM HUP

powered() { [ "$(rd $PS/usb/online)" = 1 ] || [ "$(rd $PS/dc/online)" = 1 ]; }

log "старт: $NODE, лимит ${CHG_LO}–${CHG_HI} %, перегрев > ${CHG_TEMP_MAX} °C"
# Состояние питания храним на диске: перезапуск сервиса не должен давать повторных уведомлений.
PST=/data/gw/state/power_state       # "<0|1> <с какого момента>"
read was_powered off_since < "$PST" 2>/dev/null
case "$was_powered" in 0|1) ;; *) was_powered=1; off_since=0 ;; esac
warned=100
save_pst() { echo "$was_powered $off_since" > "$PST"; }
while :; do
    cap=$(rd $PS/battery/capacity); temp=$(( $(rd $PS/battery/temp || echo 0) / 10 ))
    case "$cap" in ""|*[!0-9]*) sleep 60; continue ;; esac

    if [ "$temp" -ge "$CHG_TEMP_MAX" ]; then
        set_chg 0 "перегрев ${temp} °C"
    elif [ "$cap" -ge "$CHG_HI" ]; then
        set_chg 0 "заряд ${cap} % >= ${CHG_HI}"
    elif [ "$cap" -le "$CHG_LO" ]; then
        set_chg 1 "заряд ${cap} % <= ${CHG_LO}"
    fi

    if powered; then
        if [ $was_powered = 0 ]; then
            mins=$(( ($(date +%s) - off_since) / 60 ))
            notify "🔌 Питание вернулось (отсутствовало ~${mins} мин). Батарея ${cap} %."
            log "питание вернулось через ${mins} мин"
            was_powered=1; save_pst
        fi
        warned=100
    else
        if [ $was_powered = 1 ]; then
            off_since=$(date +%s)
            notify "⚡️ Пропало питание (отключение света?). Работаю от батареи: ${cap} %."
            log "питание пропало, батарея ${cap} %"
            was_powered=0; save_pst
        fi
        for lvl in 30 15 5; do
            if [ "$cap" -le $lvl ] && [ $warned -gt $lvl ]; then
                warned=$lvl
                notify "🪫 Батарея ${cap} % без внешнего питания."
                break
            fi
        done
    fi
    sleep 60
done
