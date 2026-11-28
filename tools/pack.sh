#!/bin/sh
# pack.sh — (на Mac) собрать gwbot, если есть Go, упаковать проект и
# поднять HTTP-сервер, чтобы забрать архив на телефон по Wi-Fi.
set -e
cd "$(dirname "$0")/.."
mkdir -p dist

if command -v go >/dev/null 2>&1; then
    for m in gwbot gwsshd; do (cd rescue/$m && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
        go build -trimpath -ldflags "-s -w" -o $m .); done
    echo "собраны rescue/gwbot/gwbot и rescue/gwsshd/gwsshd (linux/arm64)"
else
    echo "Go не найден — gwbot соберёте в Termux (см. README)"
fi

COPYFILE_DISABLE=1 tar czf dist/pocosim.tgz --no-xattrs --no-mac-metadata --no-fflags --exclude dist --exclude .git --exclude "vendor/*.tgz" --exclude "vendor/*.sha256" --exclude "chroot/*.tgz" .
if [ "$1" = "-n" ]; then
    echo "архив: $(pwd)/dist/pocosim.tgz — перешлите его на телефон (например, через Telegram)"
    exit 0
fi
IP=$(ipconfig getifaddr en0 2>/dev/null || hostname -I 2>/dev/null | awk '{print $1}')
echo
echo "На телефоне в Termux:"
echo "  mkdir -p \$HOME/PocoSIM && cd \$HOME/PocoSIM && curl -fsS http://$IP:8765/pocosim.tgz | tar xz"
echo
echo "Раздаю dist/ на порту 8765 (Ctrl+C — стоп)…"
cd dist && exec python3 -m http.server 8765
