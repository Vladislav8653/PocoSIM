#!/system/bin/sh
# install.sh — установка/обновление rescue-слоя из дерева исходников.
#
#   su -c "sh $HOME/PocoSIM/rescue/install.sh [путь/к/gwbot]"
#
# По умолчанию бинарник берётся из rescue/gwbot/gwbot (собрать заранее).
# Конфиг не перезаписывается. Бот после установки (пере)запускается.

set -e
export PATH=/system/bin:/system/xbin:/vendor/bin:$PATH
SRC=$(cd "$(dirname "$0")" && pwd)
GW_ROOT=/data/gw
R=$GW_ROOT/rescue
BIN_SRC=${1:-$SRC/gwbot/gwbot}

[ "$(id -u)" = 0 ] || { echo "нужен root: su -c \"sh $0\""; exit 1; }

mkdir -p "$R/bin" "$GW_ROOT/state" "$GW_ROOT/log" "$GW_ROOT/spool/outbox" "$GW_ROOT/run"
chmod 700 "$GW_ROOT"

if [ -f "$BIN_SRC" ]; then
    if [ -f "$R/bin/gwbot" ] && ! cmp -s "$BIN_SRC" "$R/bin/gwbot"; then
        cp -p "$R/bin/gwbot" "$R/bin/gwbot.prev"
        echo "предыдущий gwbot сохранён как gwbot.prev"
    fi
    cp "$BIN_SRC" "$R/bin/gwbot.new"
    chmod 755 "$R/bin/gwbot.new"
    mv -f "$R/bin/gwbot.new" "$R/bin/gwbot"     # rename: не мешает работающему процессу
    echo "gwbot: $("$R/bin/gwbot" -version)"
else
    echo "ВНИМАНИЕ: нет $BIN_SRC — бинарник не обновлён (соберите, см. README)"
fi

for f in gw run-gwbot.sh run-svc.sh; do
    cp "$SRC/$f" "$R/$f.new" && chmod 755 "$R/$f.new" && mv -f "$R/$f.new" "$R/$f"
done
mkdir -p "$R/services" "$R/ssh" && chmod 700 "$R/ssh"
cp "$SRC"/services/*.sh "$R/services/"

# Бинарники сервисов управления: замена через rename; изменённые — перезапустить.
CHANGED=""
inst_bin() {    # inst_bin <источник> <имя> <сервис>
    [ -f "$1" ] || { echo "ВНИМАНИЕ: нет $1"; return 0; }
    if [ -f "$R/bin/$2" ] && cmp -s "$1" "$R/bin/$2"; then return 0; fi
    cp "$1" "$R/bin/$2.new" && chmod 755 "$R/bin/$2.new" && mv -f "$R/bin/$2.new" "$R/bin/$2"
    echo "обновлён $2"
    CHANGED="$CHANGED $3"
}
inst_bin "$SRC/gwsshd/gwsshd" gwsshd gwsshd
inst_bin "$SRC/../vendor/tailscale/tailscaled" tailscaled tailscaled
inst_bin "$SRC/../vendor/tailscale/tailscale" tailscale ""
cp "$SRC/gwbot.conf.example" "$R/gwbot.conf.example"

if [ ! -f "$R/gwbot.conf" ]; then
    cp "$SRC/gwbot.conf.example" "$R/gwbot.conf"
    NEWCONF=1
fi
chmod 600 "$R/gwbot.conf"

mkdir -p /data/adb/service.d "$GW_ROOT/releases" "$GW_ROOT/incoming"
for s in 00-gwbot.sh 05-mgmt.sh 10-gateway.sh; do
    cp "$SRC/../magisk/service.d/$s" /data/adb/service.d/$s
    chmod 755 /data/adb/service.d/$s
    echo "установлен /data/adb/service.d/$s"
done

if [ -n "$NEWCONF" ]; then
    echo
    echo "Создан $R/gwbot.conf из примера. Впишите token и запустите:"
    echo "  su -c \"sh $SRC/install.sh\"   (повторно — запустит бота)"
    exit 0
fi

# перезапуск: гасим gwbot, run-gwbot.sh поднимет новый; если лаунчера нет — стартуем
pid=$(pidof gwbot || true)
[ -n "$pid" ] && kill $pid && echo "gwbot ($pid) остановлен для перезапуска"
sh /data/adb/service.d/00-gwbot.sh

# сервисы управления: поднять надзор (уже работающие не дублируются), обновлённые — перезапустить
sh /data/adb/service.d/05-mgmt.sh
sleep 3
for s in $CHANGED; do [ -n "$s" ] && sh "$R/gw" svc restart "$s"; done
sleep 2
echo "gwbot: pid $(pidof gwbot || echo 'НЕ ЗАПУЩЕН — см. /data/gw/log/gwbot.out')"
sh "$R/gw" svc status
