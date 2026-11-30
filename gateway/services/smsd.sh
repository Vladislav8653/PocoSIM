#!/system/bin/sh
# SMS <-> отдельный Telegram-бот; токен — /data/gw/secrets/smsbot.conf (без него — только наблюдение за SIM)
REL=$(cd "$(dirname "$0")/.." && pwd)
exec "$REL/bin/smsd" -c /data/gw/secrets/smsbot.conf
