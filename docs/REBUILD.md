# Сборка и развёртывание с нуля

Как повторить всю систему на чистом Poco X3 NFC (или после сброса). Время: 1–2 часа, большая часть — ожидание.
Пошаговая логика и найденные грабли — в остальных документах `docs/`; здесь только порядок действий и команды.

## 0. Что нужно

**Телефон:** Poco X3 NFC (surya), MIUI 12.5.5 / Android 11, разблокированный загрузчик, **Magisk** (root),
TWRP на всякий случай. Termux (F-Droid) — только для первых шагов, дальше всё по SSH. SIM — во 2-м слоте
(если в 1-м: `phone_id=0` и контролы `…MMode1` в `gateway/gateway.conf`, см. docs/findings.md).

**Mac (Apple Silicon):** Homebrew, Go (`brew install go`), Docker Desktop (контейнеры linux/arm64 нативно),
python3, curl. Для звонков — Tailscale и Linphone.

**Аккаунты (бесплатные):** Telegram-бот (@BotFather), Tailscale (Personal), Linphone (sip.linphone.org) для iPhone.

**Правовое:** в РБ пропуск VoIP в сотовую сеть без лицензии запрещён — только личное использование своей SIM.

## 1. Сборка на Mac

```sh
git clone <репозиторий> PocoSIM && cd PocoSIM
sh tools/build-all.sh
```

Скрипт собирает (всё — linux/arm64, статически, кроме baresip/libre для chroot):

| Что | Откуда |
| --- | --- |
| `rescue/gwbot/gwbot` — аварийный Telegram-бот | Go |
| `rescue/gwsshd/gwsshd` — SSH-сервер (ключи, PTY, SFTP) | Go (`x/crypto/ssh`, `creack/pty`, `pkg/sftp`) |
| `gateway/gatewayd/gatewayd` — логика шлюза | Go |
| `gateway/smsd/smsd` — SMS ↔ Telegram, слежение за SIM | Go |
| `tools/sipdump/sipdump` — отладка SIP (не обязателен) | Go |
| `vendor/tailscale/` — tailscaled + tailscale | `tools/fetch-tailscale.sh`: pkgs.tailscale.com + проверка SHA-256 |
| `chroot/debian-rootfs.tgz` — Debian trixie + baresip 1.1.0 | `chroot/build.sh` (Docker) |
| `chroot/baresip-patch/{baresip,libre.so.1}` — с патчами | `chroot/baresip-patch/build.sh` (Docker, исходные пакеты Debian) |

Патчи (в репозитории, применяются при сборке):
- `chroot/baresip-patch/symmetric-rtp.patch` — baresip отвечает RTP туда, откуда он реально приходит
  (без этого звук с Poco не доходит до iPhone за NAT/VPN, Linphone кладёт трубку через 30 с);
- `chroot/baresip-patch/libre-sips-route.patch` — libre шлёт запросы по маршрутам `sips:` через TLS
  (без этого входящий через sip.linphone.org рвётся сразу после ответа).

## 2. Первая установка rescue-слоя (через Termux, пока нет SSH)

На Mac упаковать проект и переслать на телефон (Telegram, adb или по Wi-Fi):

```sh
sh tools/pack.sh -n        # -> dist/pocosim.tgz (с собранными бинарниками и Tailscale)
```

На Poco в Termux (если Termux не читает загрузки Telegram — через `su -c cp` в /data/local/tmp):

```sh
su -c "cp /storage/emulated/0/Download/Telegram/pocosim.tgz /data/local/tmp/ && chmod 644 /data/local/tmp/pocosim.tgz"
mkdir -p $HOME/PocoSIM && cd $HOME/PocoSIM && tar xzf /data/local/tmp/pocosim.tgz
su -c "sh $HOME/PocoSIM/rescue/install.sh"       # создаст /data/gw, конфиг бота, автозапуск Magisk
```

**Бот:** @BotFather → `/newbot` → токен. Записать токен (в историю команд не попадёт):

```sh
read -r -p "Токен: " T && su -c "sed -i '/^token=/d' /data/gw/rescue/gwbot.conf && echo 'token=$T' >> /data/gw/rescue/gwbot.conf && chmod 600 /data/gw/rescue/gwbot.conf"; unset T
su -c "/data/gw/rescue/bin/gwbot -check"
su -c "sh $HOME/PocoSIM/rescue/install.sh"       # запуск; напишите боту — он ответит вашим chat_id
su -c "sed -i '/^chat_id=/d' /data/gw/rescue/gwbot.conf && echo 'chat_id=<ВАШ_ID>' >> /data/gw/rescue/gwbot.conf"
su -c "/data/gw/rescue/gw restart bot"
```

Если на аккаунте Telegram включена 2FA — можно разрешить `/sh` (root-оболочка из бота):
`allow_shell=1` в `/data/gw/rescue/gwbot.conf`, затем `gw restart bot`.

## 3. Tailscale и SSH

Функция для Termux: `echo 'gw() { su -c "/data/gw/rescue/gw $*"; }' >> ~/.bashrc && source ~/.bashrc`

```sh
gw svc                                   # tailscaled, gwsshd, netsync, netwatch, chargectl — «работает»
gw ts up --hostname=poco-gw --accept-dns=false --netfilter-mode=off   # откройте ссылку, войдите
gw ts ip -4                              # 100.x.y.z
```

- В https://login.tailscale.com/admin/machines у `poco-gw`: **Disable key expiry** (иначе через 180 дней
  телефон выпадет из сети без возможности вернуть удалённо).
- На Mac: `brew install --cask tailscale`, войти тем же аккаунтом; `ssh-keygen -t ed25519`.
- Ключ — боту: отправить файл `~/.ssh/id_ed25519.pub`, затем `/sshkey id_ed25519.pub` и код.
- Проверка: `ssh -p 2222 root@poco-gw`.

Если tailscaled не выходит в сеть (`network is unreachable`) — проверьте, что работает сервис `netsync`
(копирует маршрут текущей сети Android в таблицу `main`; см. docs/mgmt.md).

С этого момента всё делается с Mac по SSH: `tools/deploy.sh rescue` — обновить rescue-слой целиком,
`tools/deploy.sh bot` — только бота (с автооткатом).

## 4. Настройки Android (по SSH, один раз)

```sh
ssh -p 2222 root@poco-gw 'pm disable-user --user 0 com.android.updater'   # без автообновлений MIUI
```

Остальное делают сервисы сами: `netwatch` (Wi-Fi/данные), `chargectl` (заряд 60–80 %), `gatewayd`
(без вибрации при соединении). **Подключите Poco к домашнему Wi-Fi** — на мобильных данных во время
GSM-звонка интернет деградирует.

## 5. Шлюз

```sh
sh tools/deploy.sh chroot            # Debian rootfs -> /data/gw/debian (один раз, ~60 МБ)
sh tools/deploy.sh release gw-1.6    # релиз: gatewayd, smsd, пропатченные baresip/libre, конфиги
# проверить звонок, затем:
ssh -p 2222 root@poco-gw /data/gw/rescue/gw confirm
```

Перед первым релизом поправьте `gateway/gateway.conf`:
- `in_target=sip:<ваш_логин>@sip.linphone.org;transport=tls` — куда переадресовывать входящие;
- `allow_out=+375,80` — куда разрешены исходящие;
- `phone_id`, `inj_ctl`, `dec_*` — если другой слот SIM или прошивка.

Проверка без звонков: тестовый INVITE на чужой номер должен получить `180 Ringing | 486 Rejected`
(шлюз проверил номер и отказал, по GSM ничего не набирая).

**SMS-бот** (необязательно): отдельный бот от @BotFather, токен — в `/data/gw/secrets/smsbot.conf`,
затем `gw svc restart smsd`. Подробно — docs/sms.md.

## 6. iPhone

1. **Tailscale** (App Store), тот же аккаунт, VPN включён постоянно.
2. **Linphone** (App Store): аккаунт sip.linphone.org (создаётся в приложении); в настройках сети
   **выключить IPv6**; разрешить микрофон и уведомления; энергосбережение — выкл.
3. Исходящий: `sip:+375XXXXXXXXX@<адрес Tailscale Poco>` (именно IP, не имя `poco-gw`).
4. Входящий: уведомление в Telegram → «Открыть Linphone» → звонок придёт сразу
   (сам push Linphone идёт 25–35 с). iPhone не должен сидеть на раздаче самого Poco.

## 7. Проверка после перезагрузки

```sh
ssh -p 2222 root@poco-gw 'svc power reboot'   # или /reboot в боте
```

Через ~2 минуты: в Telegram «🟢 gwbot …: загрузка системы» и «🔄 Загрузка #1 … Релиз: gw-…»;
`ssh -p 2222 root@poco-gw /data/gw/rescue/gw status` — все сервисы «работает».

## Шпаргалка

| Задача | Команда |
| --- | --- |
| состояние | `/status` в боте или `gw status` |
| логи | `/log gatewayd 50`, `/log baresip`, `/log tailscaled` |
| сервисы | `/svc`, `/svc restart baresip` |
| откат шлюза | `/rollback` (код подтверждения) |
| безопасный режим | `/safe on|off`, `/reboot safe` |
| файл на телефон | отправить боту → `/install …` (релиз) или `/botupdate …` |
| shell без SSH | `/sh <команда>` (если `allow_shell=1`) |
