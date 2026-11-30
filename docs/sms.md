# SMS: пересылка в Telegram и отправка

Сервис `smsd` (gateway/smsd, Go) входит в релиз шлюза (с gw-1.6) и запускается вместе с baresip/gatewayd.
Работает через штатные утилиты Android, без своего APK:

| Что | Как |
| --- | --- |
| входящие | `content query --uri content://sms/inbox --where _id>N` — только когда меняется `mmssms.db` (и раз в минуту) |
| отправка | `service call isms 5` (`sendTextForSubscriber`) или `8` (`sendMultipartTextForSubscriber`, длинные — склеиваемым SMS) |
| итог отправки | `persist=1` → запись в «Отправленных»: `type=2` отправлено, `5` ошибка |
| подписка SIM | `dumpsys isub` → `{id=N … simSlotIndex=<слот>}` (меняется при замене SIM) |
| состояние SIM | `getprop gsm.sim.state` — рабочие `READY`/`LOADED` |

Коды транзакций `ISms` взяты из framework.jar этой прошивки (dexdump), на другой прошивке — проверить:

```sh
scp -P 2222 root@poco-gw:/system/framework/framework.jar . && unzip -o framework.jar 'classes*.dex'
docker run --rm -v "$PWD":/w debian:trixie sh -c 'apt-get update -qq && apt-get install -y -qq dexdump >/dev/null;
  for f in /w/classes*.dex; do dexdump $f | grep -A1 "TRANSACTION_send.*Subscriber"; done'
```

Номер последнего пересланного SMS — `/data/gw/state/smsd.last`; при первом запуске старые SMS не пересылаются.

## Бот

Отдельный бот (не аварийный), чтобы SMS не смешивались с системными уведомлениями.

1. @BotFather → `/newbot` → токен.
2. На Poco (`ssh -p 2222 root@poco-gw`):
   ```sh
   mkdir -p /data/gw/secrets && chmod 700 /data/gw/secrets
   read -r T && printf 'token=%s\n' "$T" > /data/gw/secrets/smsbot.conf && chmod 600 /data/gw/secrets/smsbot.conf; unset T
   /data/gw/current/bin/smsd -check && /data/gw/rescue/gw svc restart smsd
   ```
   Остальные ключи — `gateway/smsbot.conf.example`; `chat_id` по умолчанию берётся из конфига аварийного бота.
3. Написать боту `/start`.

Команды:
- входящее SMS приходит как `📩 <отправитель> · <время>` и текст;
- **ответ (Reply)** на такое сообщение — SMS этому номеру (буквенным отправителям вроде банков — нельзя);
- `/sms +375291234567 текст`;
- `/last [N]` — последние SMS (📩 входящие, 📤 отправленные, ❌ ошибки);
- `/status` — SIM, оператор, подписка.

Защиты: команды только из чата владельца; номера — только с префиксами `allow_to` (по умолчанию `+375,80`);
команды, пришедшие пока телефон был офлайн (старше 10 мин), не выполняются; не больше 6 частей.

Без токена `smsd` всё равно работает: следит за SIM и пишет в аварийный бот
«⚠️ SIM недоступна» / «📶 SIM снова в сети».

## Проверка с Mac (без бота)

```sh
ssh -p 2222 root@poco-gw '/data/gw/current/bin/smsd -last 5'
ssh -p 2222 root@poco-gw '/data/gw/current/bin/smsd -send +375XXXXXXXXX "текст"'
```

Проверено 2026-11-30: отправка с Mac, пересылка входящего в @sms_pocosim_bot, ответ Reply.
