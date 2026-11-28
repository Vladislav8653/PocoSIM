#!/system/bin/sh
# Сервис gwsshd: SSH только по ключам (/data/gw/rescue/ssh/authorized_keys), порт 2222.
exec /data/gw/rescue/bin/gwsshd -listen :2222 -dir /data/gw/rescue/ssh
