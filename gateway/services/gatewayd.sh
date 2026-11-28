#!/system/bin/sh
REL=$(cd "$(dirname "$0")/.." && pwd)
exec "$REL/bin/gatewayd" -c "$REL/gateway.conf"
