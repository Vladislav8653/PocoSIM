#!/system/bin/sh
# Сервис netsync: держит в таблице main копию маршрута по умолчанию текущей сети Android.
#
# Зачем: tailscaled метит свой служебный трафик (control, DERP, WireGuard) fwmark 0x80000
# и добавляет правила «помеченное — lookup main, иначе unreachable». Android хранит маршруты
# в таблицах сетей (wlan0, rmnet_data*), а main у него пустая → network is unreachable.
#
# Сеть по умолчанию берём из правила netd «fwmark 0x0/0xffff iif lo lookup <таблица>»,
# а не из `ip route get`: иначе после смены сети можно подхватить собственный старый маршрут.

LOG_TAG="[netsync]"
last4=""; last6=""

log() { echo "$(date '+%F %T') $LOG_TAG $*"; }

sync_family() {   # sync_family 4|6
    f=$1
    tbl=$(ip -$f rule 2>/dev/null | sed -n 's/.*fwmark 0x0\/0xffff iif lo lookup \([^ ]*\).*/\1/p' | head -1)
    def=""
    [ -n "$tbl" ] && def=$(ip -$f route show table "$tbl" 2>/dev/null | grep '^default' | head -1)
    cur=$(ip -$f route show table main 2>/dev/null | grep '^default' | head -1)
    if [ -z "$def" ]; then
        if [ -n "$cur" ]; then
            ip -$f route del default table main 2>/dev/null
            log "IPv$f: сети по умолчанию нет — убран default из main"
        fi
        eval "last$f=''"
        return
    fi
    via=$(echo "$def" | sed -n 's/.* via \([^ ]*\).*/\1/p')
    dev=$(echo "$def" | sed -n 's/.* dev \([^ ]*\).*/\1/p')
    [ -n "$dev" ] || return
    want="default"; [ -n "$via" ] && want="$want via $via"; want="$want dev $dev"
    case "$cur " in
        "$want "*) ;;   # уже актуально
        *)
            if ip -$f route replace $want table main 2>/dev/null; then
                log "IPv$f: main <- $want (таблица $tbl)"
                eval "prev=\$last$f"
                if [ -n "$prev" ] && [ "$prev" != "$dev" ]; then
                    /data/gw/rescue/gw notify "🔀 Сеть по умолчанию сменилась: $prev → $dev" 2>/dev/null
                fi
                eval "last$f=\$dev"
            else
                log "IPv$f: не удалось ip route replace $want table main"
            fi ;;
    esac
}

log "старт"
while :; do
    sync_family 4
    sync_family 6
    sleep 5
done
