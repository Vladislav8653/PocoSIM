# PocoSIM — голосовой GSM-шлюз на Poco X3 NFC

**Собрать и развернуть с нуля — [docs/REBUILD.md](docs/REBUILD.md).**

Исследование аудиотракта — [docs/research-report.md](docs/research-report.md).
Порядок работ: сначала платформа удалённого управления, которую нельзя «окирпичить», затем сам шлюз.

| Этап | Что | Статус |
| --- | --- | --- |
| 1 | Аудиопроверки — [docs/findings.md](docs/findings.md) | вопросы 2, 5 закрыты; 1, 3 — проверим на живом шлюзе |
| 2 | Аварийный Telegram-бот (rescue-слой) | v0.1 установлен на Poco, переживает перезагрузку (2026-11-27) |
| 3 | Релизы, `apply/confirm/rollback`, автооткат, safe mode — [docs/releases.md](docs/releases.md) | проверено на Poco (2026-11-27), кроме safe mode |
| 4 | Supervisor сервисов управления (`run-svc.sh`) — [docs/mgmt.md](docs/mgmt.md) | работает на Poco |
| 5 | tailscaled (без приложения) + свой SSH-сервер gwsshd — [docs/mgmt.md](docs/mgmt.md) | работает на Poco (2026-11-27): TUN, SSH с Mac по ключу |
| 6 | Watchdog сети, лимит заряда, уведомления о питании, без автообновлений MIUI — [docs/autonomy.md](docs/autonomy.md) | работает на Poco; автовключение от зарядки — решено не делать |
| 7 | Шлюз: baresip в chroot + gatewayd — [docs/gateway.md](docs/gateway.md) | оба сценария работают и проверены живыми звонками (gw-1.5, 2026-11-27) |
| 8 | SMS: входящие — в отдельный Telegram-бот, отправка из бота; слежение за SIM — [docs/sms.md](docs/sms.md) | gw-1.6: работает, проверено вживую — приём, ответ, отправка (2026-11-30) |

## Структура

```
tests/audio/audiocheck.sh   тесты аудиотракта (root, на телефоне)
tests/audio/wavgaps.py      анализ записи downlink (Termux, без su)
rescue/gwbot/               аварийный бот (Go, статический бинарник)
rescue/gw                   утилита управления (sh): status, net, notify, ...
rescue/run-gwbot.sh         держит бота запущенным, откат на gwbot.prev
rescue/install.sh           установка rescue-слоя в /data/gw
magisk/service.d/00-gwbot.sh  автозапуск бота
tools/pack.sh               (Mac) упаковать проект и отдать на телефон по Wi-Fi
```

На телефоне:

```
/data/gw/                     вне /sdcard и вне CE-хранилища (доступно до разблокировки)
  rescue/                     аварийный слой — НЕ версионируется через apply
    bin/gwbot, bin/gwbot.prev
    gw, run-gwbot.sh, gwbot.conf (600)
  releases/<версия>/, current, previous     — этап 3
  state/    gwbot.offset, gwbot.alive, safe_once, bootcount, pending
  log/      gwbot.log, gwbot.out, net.log, ...
  spool/outbox/   *.txt → бот отправит в Telegram (gw notify ...)
  run/      lock- и pid-файлы
/data/adb/service.d/00-gwbot.sh
```

## Почему бот на Go, а не на Python

Аварийный канал не должен зависеть ни от чего, что может сломаться или обновиться:

- Termux живёт в CE-хранилище (`/data/data`) — при PIN-блокировке оно недоступно после перезагрузки до ввода PIN, а `pkg upgrade` может сломать Python;
- chroot может не смонтироваться;
- статический бинарник (`CGO_ENABLED=0`) в `/data/gw` работает сразу после загрузки, в любом из этих случаев.

Две особенности Android при `GOOS=linux` учтены в коде: нет `/etc/resolv.conf` (свои DNS + запасной IP API) и сертификаты лежат в `/system/etc/security/cacerts`.

## Перенос на телефон

На Mac (телефон в той же Wi-Fi сети):

```sh
sh tools/pack.sh
```

Скрипт напечатает команду `curl … | tar xz` для Termux. Альтернатива — `adb push` или отправить `dist/pocosim.tgz` себе в Telegram.

## Сборка gwbot

В Termux (один раз `pkg install golang`):

```sh
cd $HOME/PocoSIM/rescue/gwbot && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o gwbot .
```

Или на Mac — `tools/pack.sh` соберёт сам, если установлен Go.

## Установка бота

1. В Telegram: @BotFather → `/newbot` → получить токен. Включите 2FA на своём аккаунте Telegram.
2. Установка (создаст `/data/gw/rescue/gwbot.conf` из примера):
   ```sh
   su -c "sh $HOME/PocoSIM/rescue/install.sh"
   ```
3. Вписать токен (`chat_id` пока не трогать):
   ```sh
   su -c "vi /data/gw/rescue/gwbot.conf"
   ```
   Если vi неудобен — отредактируйте копию в Termux и скопируйте: `su -c "cp $HOME/gwbot.conf /data/gw/rescue/gwbot.conf && chmod 600 /data/gw/rescue/gwbot.conf"`.
4. Проверка связи: `su -c "/data/gw/rescue/bin/gwbot -check"` → `OK: бот @…`.
5. Запуск: повторно `su -c "sh $HOME/PocoSIM/rescue/install.sh"`. Напишите боту что угодно — в режиме настройки он ответит вашим `chat_id`.
6. Вписать `chat_id=…` в конфиг, затем `su -c "/data/gw/rescue/bin/gwbot -check"` (придёт тестовое сообщение) и `su -c "/data/gw/rescue/gw restart bot"`.
7. Проверить автозапуск: перезагрузить телефон — должно прийти «🟢 gwbot …: загрузка системы».

## Команды бота

| Команда | Что делает |
| --- | --- |
| `/status` | встроенный статус (батарея, питание, uptime, маршрут) + `gw status` |
| `/log [имя] [N]` | список логов или последние N строк (до 300) |
| `/get <путь>` | прислать файл (до 50 МБ; только из `get_roots`) |
| `/restart bot` | перезапуск бота; другие сервисы — после этапа 4 |
| `/net …` | `status`, `wifi on/off`, `data on/off`; выключение — с автооткатом через 120 с без интернета |
| `/rollback` | после этапа 3 |
| `/reboot [safe]` | `svc power reboot` → `reboot` → `reboot(2)`; `safe` — пометка для safe mode |
| `/sh <cmd>` | shell от root, только при `allow_shell=1` |

Опасные команды (`/reboot`, `/rollback`, `/net` с изменением) требуют одноразовый код: бот отвечает `/reboot 4821`, вы отправляете это в течение 90 с. Коды хранятся только в памяти.

Защита от повторов: offset апдейтов пишется на диск до выполнения команды и подтверждается на сервере перед exit/reboot, а команды старше `max_age_min` не выполняются — `/reboot` не может зациклиться.

Уведомления из других компонентов: `gw notify "текст"` (или файл `*.txt` в `spool/outbox/`, запись через `.tmp` + rename). Очередь переживает отсутствие сети.

## Важно до отъезда (нужен физический доступ)

- Подключить Poco к домашнему Wi-Fi. На мобильных данных во время GSM-звонка интернет Poco деградирует
  (3G/2G), а SIP к серверу Linphone и звук через Tailscale идут именно через него.
- iPhone: Linphone (аккаунт sip.linphone.org, IPv6 выключен), Tailscale включён постоянно.

- Прогнать аудиотесты (нужны живые звонки).
- **Снять блокировку экрана** (PIN/графический ключ): иначе после перезагрузки от отключения света CE-хранилище (Termux, данные приложений) останется закрытым до ввода PIN. Rescue-слой в `/data/gw` от этого не зависит, но остальная платформа может зависеть.
- Установить бота и убедиться, что он переживает перезагрузку.

## Правовое

В РБ пропуск VoIP-трафика в сотовую сеть без лицензии запрещён. Проект — только для личного использования своей SIM, без доступа третьих лиц.
