# Шлюз (этап 7)

## Архитектура

```
Linphone (Польша) ──SIP/RTP по Tailscale──▶ baresip (Debian chroot /data/gw/debian, 100.x:5060)
                                              │ ctrl_tcp 127.0.0.1:4444
                                              ▼
                                           gatewayd (Go, вне chroot, root)
                                              │ dumpsys / am / input / tinymix
                                              ▼
                                        Android-телефония + микшер (PCM 27 / PCM 0)
```

- **baresip 1.1.0** из Debian trixie (rootfs собирается в Docker: `chroot/build.sh`, ставится один раз
  в `/data/gw/debian`). SIP только на адресе Tailscale. Звук: `alsa,plughw:0,27` (в звонок) и
  `alsa,plughw:0,0` (голос собеседника). Кодеки: opus, G.722, G.711.
- **gatewayd** — конечный автомат вызова; отличие от первоначального плана: на Go и вне chroot, поэтому
  отдельный android-agent не нужен.
- Шлюз — **релиз** (`tools/mkrelease.sh` → `dist/gw-<версия>.tgz`): `gw install` → `gw apply` → `gw confirm`.
  Сервисы релиза (`baresip`, `gatewayd`) работают под тем же `run-svc.sh`, `gw svc` их показывает.

## Сценарий 1 — звонок из Linphone

1. Linphone: `sip:+375XXXXXXXXX@100.71.237.114` (именно IP, не имя `poco-gw` — см. ниже).
2. baresip отвечает `180 Ringing`, gatewayd берёт номер из `callstat` (`local_uri`), проверяет `allow_out`
   (по умолчанию `+375,80`) и набирает GSM: `am start -a android.intent.action.CALL`.
3. Precise state `fg=1` (ACTIVE) → `TX_DEC*=0`, `Incall_Music_2 MultiMedia9=1`, `VOC_REC_DL=1` → `accept` SIP.
4. Отбой любой стороной → вторая нога кладётся (`KEYCODE_ENDCALL` / `hangup`), микшер в норму.
   Набор > 90 с — сброс. Нет RTP 15 с — baresip кладёт SIP (`rtp_timeout`).

**Проверено живым звонком 2026-11-27 (gw-0.8):** iPhone (Linphone + Tailscale) → Poco → GSM на белорусский
мобильный: двусторонний звук, без задержки и эха, разговор > 1 мин, у собеседника — белорусский номер.
Отбой с обеих сторон закрывает вторую ногу, микшер возвращается в норму.

## Найдено

- baresip 1.1 не кладёт Request-URI в событие `CALL_INCOMING`; номер есть в выводе `callstat` (`local_uri`).
- Аккаунт без регистрации принимает INVITE на чужое имя, только если хост — «свой» адрес baresip
  (`uri_host_local`: localhost или `net_laddr`). Поэтому `net_interface tailscale0`; адрес в URI — IP Tailscale.
  `catchall` в 1.1.0 из конфига не включается (только модулем b2bua).
- Кодеки регистрируются как `opus/48000/1` (моно) и `G722/16000/1` — в `audio_codecs` нужны точные имена.

## Найдено на живых звонках

| Симптом | Причина | Решение |
| --- | --- | --- |
| `Wrong address family` | Linphone пишет IPv6 в `o=`, медиа по IPv4; baresip берёт семейство из первого `IN IP` | в Linphone выключить IPv6 |
| `No audio codecs` (1) | при `opus_stereo no` baresip регистрирует `opus/48000/1`, Linphone предлагает `opus/48000/2` | `opus_stereo yes`, `audio_codecs=opus/48000/2,…` |
| `No audio codecs` (2) | Linphone сначала предлагает SRTP (`RTP/SAVP`), потом повторяет без шифрования | работает со второй попытки; позже — модуль srtp |
| GSM не набирается | `CALL` перехватывает окно выбора приложения (Viber тоже обработчик) | `dial_component=com.android.server.telecom/.components.UserCallActivity` |
| собеседника не слышно, обрыв на 31 с | в SDP iPhone — LAN/внешний адрес, недоступный с Poco; baresip 1.1 шлёт RTP строго по SDP; Linphone кладёт трубку после 30 с без RTP | **патч symmetric RTP** в baresip (`chroot/baresip-patch`), бинарник в релизе |
| гудки и вибрация на Poco | Android выводит звонок в динамик; MIUI вибрирует при соединении | `spk_mute_ctls` (усилители TAS256x), `vibrate_off` |
| захват голоса собеседника | при 2 каналах PCM 0 голосовая запись раскладывает каналы иначе | `ausrc_channels 1` |

Настройки Linphone на iPhone: SIP-аккаунт (sip.linphone.org или любой), IPv6 выключен, звонок на
`sip:+375XXXXXXXXX@100.71.237.114`.

## Сценарий 2 — входящий на белорусский номер

1. GSM `cs=1`, номер звонящего из `mCallIncomingNumber`. Динамики Poco глушатся (рингтона нет).
2. Сразу — уведомление в Telegram: «📞 Звонит <номер>» со ссылкой **Открыть Linphone**.
3. baresip создаёт временный UA `sip:<номер звонящего>@<адрес шлюза>` (`uanew`, выбор по индексу в `dial`)
   и звонит на `in_target` (`sip:arefinvlad@sip.linphone.org;transport=tls`). Сервер Linphone будит iPhone push.
   На iPhone видно номер звонящего (и имя из контактов).
4. Ответ на iPhone (`CALL_ESTABLISHED`) → GSM принимается (`KEYCODE_HEADSETHOOK`, при неудаче `KEYCODE_CALL`)
   → `fg=1` → маршруты микшера и звук ALSA.
5. Нет ответа 35 с с момента `180 Ringing` (всего не больше 75 с), отказ на iPhone или звонящий сбросил →
   GSM отклоняется, в Telegram «📵 Пропущенный от …» со ссылкой **Перезвонить через шлюз**.

**Push Linphone доходит за 25–35 с** — звонящий часто не ждёт. Поэтому основной путь — уведомление в Telegram
(≈1 с) и ссылка: открытый Linphone сразу подключается к серверу и получает ожидающий звонок.

**Проверено 2026-11-27 (gw-1.5):** входящий от реального номера → уведомление в Telegram → «Открыть Linphone»
→ звонок на iPhone сразу → разговор. Обязательно: iPhone не на раздаче самого Poco (во время GSM-звонка его
мобильные данные деградируют), Poco — на Wi-Fi.

Ответ iPhone приходит с `Record-Route`/`Contact` вида `sips:` — libre 2.0.1 такие маршруты не умела (ENOSYS на ACK,
обрыв сразу после ответа). Патч `chroot/baresip-patch/libre-sips-route.patch`: `sips:` отправляется через TLS;
пропатченная `libre.so.1` в релизе, подключается только нашему baresip (`LD_LIBRARY_PATH`).

Ссылки: Telegram на iOS открывает из сообщений только http(s), поэтому gatewayd раздаёт на адресе Tailscale
(`http://100.71.237.114:8090`) страницы-перенаправления: `/open` → `org.linphone:` (схема зарегистрирована,
но ничего не делает — просто открывает приложение), `/call?n=N` → `linphone-sip:N@<шлюз>` (сразу звонит).

### Звук в обоих сценариях

По умолчанию у baresip устройства `alsa,null`: без активного голосового вызова PCM 27/0 не открываются
(`EINVAL`), и baresip рвал бы SIP сразу после ответа iPhone. Когда GSM активен и маршруты включены, gatewayd
переключает вызов на `plughw:0,27` / `plughw:0,0` командами `/auplay`, `/ausrc`; после вызова возвращает `null`.

### SIP к серверу Linphone

baresip слушает все интерфейсы (`sip_listen 0.0.0.0`), основной адрес — Tailscale (`net_interface`).
Исходящий TLS к sip.linphone.org идёт через обычный интернет. Файрвол `gw-sip` (iptables/ip6tables):
SIP 5060 и RTP 10000–10050 только с `tailscale0`, `lo` и по соединениям, открытым самим Poco.
Анонимные звонки на пользователей linphone.org сервер пропускает — второй аккаунт не понадобился.
