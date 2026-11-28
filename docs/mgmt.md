# Tailscale + SSH (этапы 4–5)

## Что работает на Poco

| Компонент | Что | Где |
| --- | --- | --- |
| `run-svc.sh <имя>` | простой supervisor: держит сервис запущенным, перезапуск с паузой | `/data/gw/rescue/` |
| `tailscaled` | официальный статический бинарник 1.104.7 (linux/arm64), режим TUN | `rescue/bin/`, состояние `rescue/tailscale/` |
| `gwsshd` | свой SSH-сервер на Go: только ключи, shell/exec с PTY, SFTP (scp), `ssh -L` | `rescue/bin/`, ключи `rescue/ssh/` |
| `05-mgmt.sh` | автозапуск обоих сервисов при загрузке | `/data/adb/service.d/` |

Оба сервиса — часть rescue-слоя: работают и в безопасном режиме, не зависят от Termux и релизов.

Порядок загрузки: `00-gwbot.sh` (бот) → `05-mgmt.sh` (tailscaled, gwsshd) → `10-gateway.sh` (`gw boot`, релиз).

## Установка

### На Mac

1. Tailscale: `brew install --cask tailscale` (или App Store), запустить, войти (Google/Apple/GitHub/Microsoft — бесплатный Personal).
2. SSH-ключ (если ещё нет): `ssh-keygen -t ed25519` (Enter на все вопросы).

### На Poco

1. Перенести архив и установить:
   ```sh
   cd $HOME/PocoSIM && tar xzf /storage/emulated/0/Download/Telegram/pocosim.tgz && su -c "sh $HOME/PocoSIM/rescue/install.sh"
   ```
   В конце: `tailscaled  работает, pid …` и `gwsshd  работает, pid …`.
2. Войти в Tailscale (команда напечатает ссылку и будет ждать):
   ```sh
   gw ts up --hostname=poco-gw --accept-dns=false --netfilter-mode=off
   ```
   Открыть ссылку в браузере (на Poco или Mac), подтвердить. Проверка: `gw ts ip -4` → `100.x.y.z`.
3. В https://login.tailscale.com/admin/machines: у `poco-gw` → ⋯ → **Disable key expiry**.
   Иначе через 180 дней телефон выпадет из сети и войти обратно без рук будет нельзя.
4. Отправить боту файл `~/.ssh/id_ed25519.pub` с Mac → `/sshkey id_ed25519.pub` → код.

### Проверка с Mac

```sh
ssh -p 2222 root@poco-gw
```

Если имя `poco-gw` не находится — по адресу из `gw ts ip -4`. Удобно добавить в `~/.ssh/config`:

```
Host poco
    HostName poco-gw
    Port 2222
    User root
```

После этого: `ssh poco`, `scp файл poco:/data/gw/incoming/`.

## Если tailscaled не поднимается

- Лог: `/log tailscaled` в боте или `gw log tailscaled`.
- Запасной режим без TUN: `gw ts-mode userspace`. SSH в нём работает (входящие на 100.x пробрасываются
  на localhost), но для SIP позже нужен TUN.
- `/svc` — состояние, `/svc restart tailscaled` — перезапуск.

## Найдено при установке (2026-11-27)

tailscaled в режиме TUN на Android: служебный трафик (control, DERP) помечается fwmark 0x80000 и по правилам
tailscale ищет маршрут в таблице `main`, а Android держит маршруты в таблицах сетей — `main` пустая,
итог `network is unreachable`. Решение — сервис `netsync`: копирует default текущей сети Android
(из правила netd `fwmark 0x0/0xffff iif lo lookup <таблица>`) в `main` и обновляет при смене сети.
После этого вход, MagicDNS-имя `poco-gw` и SSH с Mac работают.

Вторая находка: при загрузке Magisk запускает сервисы без `HOME`/`TMPDIR`, а `/tmp` и `/var` на Android нет —
tailscaled паниковал `no safe place found to store log state`. Исправлено: `run-svc.sh` задаёт
`HOME=/data/gw TMPDIR=/data/local/tmp`, `tailscaled.sh` — `TS_LOGS_DIR`. Проверено перезагрузкой
2026-11-27: через ~2 мин после старта бот, tailscaled, gwsshd, netsync работают, SSH с Mac доступен,
`gw boot` отработал (загрузка #1, релиз demo-a).
