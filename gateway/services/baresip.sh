#!/system/bin/sh
# baresip в Debian chroot. Адрес SIP = адрес Tailscale (снаружи tailnet не виден).
REL=$(cd "$(dirname "$0")/.." && pwd)
ROOT=/data/gw/debian
TSIP=$(/data/gw/rescue/bin/tailscale --socket=/data/gw/run/tailscaled.sock ip -4 2>/dev/null | head -1)
if [ -z "$TSIP" ]; then echo "нет адреса Tailscale — жду"; sleep 20; exit 1; fi
mkdir -p "$ROOT/etc/gw-baresip"
cp "$REL"/etc/baresip/* "$ROOT/etc/gw-baresip/"
sed -i "s/@TSIP@/$TSIP/g" "$ROOT/etc/gw-baresip/config" "$ROOT/etc/gw-baresip/accounts"

# Файрвол: SIP 5060 и RTP 10000-10050 — только с Tailscale, localhost и по соединениям,
# открытым самим Poco (регистрация на sip.linphone.org). Иначе через шлюз мог бы звонить
# кто угодно из домашней сети или сети оператора.
fw() {
    for ipt in iptables ip6tables; do
        $ipt -w -N gw-sip 2>/dev/null
        $ipt -w -F gw-sip
        $ipt -w -A gw-sip -i lo -j RETURN
        $ipt -w -A gw-sip -i tailscale0 -j RETURN
        $ipt -w -A gw-sip -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN
        $ipt -w -A gw-sip -j DROP
        for rule in "-p udp --dport 5060" "-p tcp --dport 5060" "-p udp --dport 10000:10050"; do
            $ipt -w -C INPUT $rule -j gw-sip 2>/dev/null || $ipt -w -I INPUT $rule -j gw-sip
        done
    done
}
fw && echo "файрвол gw-sip: SIP/RTP только с tailscale0" || echo "ВНИМАНИЕ: файрвол не настроен"

# Аккаунт Poco на sip.linphone.org (сценарий 2): логин/пароль только на устройстве.
SEC=/data/gw/secrets/linphone.conf
if [ -f "$SEC" ]; then
    LU=$(sed -n 's/^user=//p' "$SEC"); LP=$(sed -n 's/^pass=//p' "$SEC")
    if [ -n "$LU" ] && [ -n "$LP" ]; then
        printf '<sip:%s@sip.linphone.org;transport=tls>;auth_pass=%s;outbound="sip:sip.linphone.org;transport=tls";regint=600;answermode=manual;audio_codecs=opus/48000/2,G722/16000/1,PCMA/8000/1,PCMU/8000/1\n' \
            "$LU" "$LP" >> "$ROOT/etc/gw-baresip/accounts"
        chmod 600 "$ROOT/etc/gw-baresip/accounts"
        echo "аккаунт linphone: $LU@sip.linphone.org"
    fi
fi
# пропатченный baresip (symmetric RTP) из релиза; если его нет — пакетный
BIN=/usr/bin/baresip
if [ -f "$REL/bin/baresip" ]; then
    cp "$REL/bin/baresip" "$ROOT/usr/local/bin/baresip-gw" && chmod 755 "$ROOT/usr/local/bin/baresip-gw"
    BIN=/usr/local/bin/baresip-gw
fi
# пропатченная libre (маршруты sips: через TLS — без этого ACK к sip.linphone.org не уходит):
# только для нашего baresip, пакетные файлы chroot не трогаем
LIBP=
if [ -f "$REL/bin/libre.so.1" ]; then
    mkdir -p "$ROOT/usr/local/lib/gw" && cp "$REL/bin/libre.so.1" "$ROOT/usr/local/lib/gw/libre.so.1"
    LIBP=/usr/local/lib/gw
fi
echo "baresip ($BIN, libre: ${LIBP:-пакетная}) на $TSIP:5060"
exec "$REL/bin/gwchroot" /usr/bin/env LD_LIBRARY_PATH="$LIBP" "$BIN" -f /etc/gw-baresip
