#!/bin/sh
# deploy.sh — выкладка на Poco по SSH (Tailscale + gwsshd должны уже работать).
#
#   tools/deploy.sh rescue           — rescue-слой (бот, gw, сервисы, tailscale, gwsshd) через rescue/install.sh
#   tools/deploy.sh chroot           — Debian rootfs в /data/gw/debian + /data/gw/bin/gwchroot (один раз)
#   tools/deploy.sh release <версия> — собрать релиз шлюза, gw install + gw apply (подтвердить: gw confirm)
#   tools/deploy.sh bot              — обновить только gwbot (gw bot-update, с автооткатом)
#
# Хост: POCO=root@poco-gw, порт SSH 2222 (переопределяются переменными POCO, PORT).
set -e
cd "$(dirname "$0")/.."
POCO=${POCO:-root@poco-gw}
PORT=${PORT:-2222}
SSH="ssh -p $PORT -o BatchMode=yes $POCO"
SCP="scp -q -P $PORT -o BatchMode=yes"

case "$1" in
    rescue)
        # дерево исходников -> /data/local/tmp/pocosim, затем установщик (он же перезапустит сервисы)
        COPYFILE_DISABLE=1 tar czf - --no-xattrs --no-mac-metadata --no-fflags \
            rescue/gw rescue/run-gwbot.sh rescue/run-svc.sh rescue/install.sh rescue/gwbot.conf.example \
            rescue/services rescue/gwbot/gwbot rescue/gwsshd/gwsshd magisk vendor/tailscale \
            | $SSH 'rm -rf /data/local/tmp/pocosim && mkdir -p /data/local/tmp/pocosim && tar xzf - -C /data/local/tmp/pocosim && sh /data/local/tmp/pocosim/rescue/install.sh'
        ;;
    chroot)
        [ -f chroot/debian-rootfs.tgz ] || sh chroot/build.sh
        $SCP chroot/debian-rootfs.tgz "$POCO:/data/local/tmp/debian-rootfs.tgz"
        $SSH 'mkdir -p /data/gw/bin; R=/data/gw/debian; if [ -x $R/usr/bin/baresip ]; then echo "rootfs уже есть"; else mkdir -p $R && tar xzf /data/local/tmp/debian-rootfs.tgz -C $R; fi; rm -f /data/local/tmp/debian-rootfs.tgz; du -sh $R'
        $SCP gateway/bin/gwchroot "$POCO:/data/gw/bin/gwchroot"
        $SSH 'chmod 755 /data/gw/bin/gwchroot && /data/gw/bin/gwchroot sh -c "cat /etc/debian_version; baresip -h 2>&1 | head -1"'
        ;;
    release)
        VER=${2:?укажите версию, например gw-1.6}
        sh tools/mkrelease.sh "$VER"
        $SCP "dist/$VER.tgz" "$POCO:/data/gw/incoming/$VER.tgz"
        $SSH "cd /data/gw/rescue && ./gw install /data/gw/incoming/$VER.tgz $VER && ./gw apply $VER"
        echo "Проверьте звонок и подтвердите: $SSH /data/gw/rescue/gw confirm  (иначе автооткат через 10 мин)"
        ;;
    bot)
        V=$(cd rescue/gwbot && sed -n 's/^var version = "\(.*\)"/\1/p' main.go)
        $SCP rescue/gwbot/gwbot "$POCO:/data/gw/incoming/gwbot-$V"
        $SSH "/data/gw/rescue/gw bot-update /data/gw/incoming/gwbot-$V"
        ;;
    *)
        sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//'; exit 1 ;;
esac
