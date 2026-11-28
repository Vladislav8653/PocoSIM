#!/system/bin/sh
# Сервис netwatch: следит за интернетом и восстанавливает связь по нарастающей.
#
# Выбор сети (домашний Wi-Fi основной, мобильные данные в запасе) делает сам Android:
# валидированный Wi-Fi предпочитается, при его отказе трафик уходит в сотовую сеть
# (mobile_data_always_on=1, network_avoid_bad_wifi=1 — выставляем при старте).
# netwatch вмешивается, только когда интернета нет вообще:
#    2 мин — включить Wi-Fi и мобильные данные, выключить режим полёта
#    5 мин — перезапустить Wi-Fi
#   10 мин — перезапустить мобильные данные
#   30 мин — перезагрузить телефон (не чаще раза в 6 ч и если uptime > 30 мин)
# Пороги — /data/gw/rescue/netwatch.env.

NW_STEP1=120; NW_STEP2=300; NW_STEP3=600; NW_REBOOT=1800
NW_REBOOT_MIN_GAP=21600
[ -f /data/gw/rescue/netwatch.env ] && . /data/gw/rescue/netwatch.env
STATE=/data/gw/state

log() { echo "$(date '+%F %T') [netwatch] $*"; }
notify() { /data/gw/rescue/gw notify "$*" 2>/dev/null; }

net_ok() {
    for ip in 1.1.1.1 8.8.8.8 77.88.8.8; do
        ping -c 1 -W 4 "$ip" >/dev/null 2>&1 && return 0
    done
    return 1
}

settings put global mobile_data_always_on 1
settings put global network_avoid_bad_wifi 1
log "старт: шаги ${NW_STEP1}/${NW_STEP2}/${NW_STEP3} с, перезагрузка ${NW_REBOOT} с"

down_since=0; step=0
while :; do
    now=$(date +%s)
    if net_ok; then
        if [ $down_since -ne 0 ]; then
            mins=$(( (now - down_since) / 60 ))
            log "интернет восстановлен после ~${mins} мин (шаг $step)"
            notify "🌐 Интернет восстановлен после ~${mins} мин простоя (сеть: $(ip route get 1.1.1.1 2>/dev/null | sed -n 's/.* dev \([^ ]*\).*/\1/p'))."
        fi
        down_since=0; step=0
    else
        [ $down_since -eq 0 ] && { down_since=$now; log "интернета нет"; }
        dur=$(( now - down_since ))
        if [ $step -lt 1 ] && [ $dur -ge $NW_STEP1 ]; then
            step=1; log "шаг 1: включаю Wi-Fi и данные, выключаю режим полёта"
            cmd connectivity airplane-mode disable 2>/dev/null
            svc wifi enable; svc data enable
        elif [ $step -lt 2 ] && [ $dur -ge $NW_STEP2 ]; then
            step=2; log "шаг 2: перезапуск Wi-Fi"
            svc wifi disable; sleep 5; svc wifi enable
        elif [ $step -lt 3 ] && [ $dur -ge $NW_STEP3 ]; then
            step=3; log "шаг 3: перезапуск мобильных данных"
            svc data disable; sleep 5; svc data enable
        elif [ $step -lt 4 ] && [ $dur -ge $NW_REBOOT ]; then
            step=4
            up=$(cut -d. -f1 /proc/uptime)
            last=$(cat "$STATE/netwatch_reboot" 2>/dev/null || echo 0)
            if [ "$up" -gt "$NW_REBOOT" ] && [ $(( now - last )) -gt "$NW_REBOOT_MIN_GAP" ]; then
                log "шаг 4: интернета нет ${dur} с — перезагрузка"
                echo "$now" > "$STATE/netwatch_reboot"
                notify "🔁 Интернета не было ~$((dur / 60)) мин — перезагрузил телефон."
                sync; svc power reboot netwatch
            else
                log "шаг 4: перезагрузка пропущена (uptime ${up} с или недавно уже перезагружал)"
            fi
        fi
    fi
    sleep 30
done
