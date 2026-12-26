# EFT Helper 2.1 · Штаб (План Б)

[![Проверки](https://github.com/bobberdolle1/EFT-Helper/actions/workflows/ci.yml/badge.svg)](https://github.com/bobberdolle1/EFT-Helper/actions/workflows/ci.yml)

**Штаб для одного отряда в Escape from Tarkov (Сезон 2 · UNTAR Control, патч 1.4.0.0).** Тактический портал в эстетике EFT, Telegram-бот с Mini App и пассивный Windows-компаньон `eft-radio.exe` — без чтения памяти, оверлеев и вмешательства в клиент игры.

![Рейд на Эпицентре: метка у офиса, задание «Спасение крота» и два подтверждённых выхода](docs/plan-b.webp)

## Что нового в v2.1

- **Интерфейс в стиле EFT / Nikita Buyanov:** плотная матовая тактическая сетка без лишних рамок, `1280×720` без обрезки выходов, быстрый поиск по `Ctrl+K` поверх карты, кликабельные выходы на карте, чипы ключей и инлайн `+1 / −1` по луту без модальных окон.
- **Вход без ручного копирования кодов:** автоматическая авторизация через Telegram Mini App (`POST /api/auth/telegram` с проверкой `initData` HMAC-SHA256) и одноразовые magic-ссылки `/web` (`?code=...`), а также многоразовая отзывная ссылка-приглашение для отряда.
- **Сезон 2 · UNTAR Control:** 12 карт (включая *End of the Line*), конструктор 56 личных модификаторов (баланс очков, конфликты, теги `NO FLEA`, `FIR POUCH`, `LOCKPICK`, `PK INS`, влияющие на расчёт лута и `/after`), сохраняемые между рейдами правки выходов, статус серверов BSG и подсказки по Кругу Культистов (`350k / 400k`).
- **Автоматика вместо ручной рутины:**
  - `eft-radio.exe` для **всех** игроков (и админа, и друзей без SSH — по личному Bearer-токену): пассивно читает логи EFT (загрузка карты, старт/конец рейда, квесты), отслеживает `PrtScn`-скриншоты (живая GPS-метка на карте с направлением взгляда `Yaw` и этажом) и поддерживает глобальные хоткеи без оверлеев (`Ctrl+Alt+1..5`).
  - **Синхронизация TarkovTracker v2:** импорт активных и закрытых заданий по личному API-токену.
  - **Быстрые пакетные действия:** «Вышел — зачесть всё», «Погиб — сбросить находки» (с учётом *FIR Pouch*), пресеты выходов и добавление квеста вместе с нужным лутом и ключами в 1 клик.
  - **Персональный Undo** и отсутствие конфликтов при одновременных нажатиях разных игроков.

## Первый рейд

1. **Соберите отряд.** Администратор создаёт разовое или многоразовое приглашение через `/invite` (или в панели админа на портале). В личке бота команда `/web` открывает портал сразу через Telegram Mini App или по magic-ссылке — без ручного ввода кода.
2. **Настройте профиль сезона.** Укажите личные модификаторы UNTAR Control, при желании подключите токен TarkovTracker и соберите цели (квесты + лут + ключи в один клик). Штаб сам подскажет локацию с лучшим пересечением целей.
3. **Запустите `eft-radio.exe` (по желанию).** Карта переключится сама при загрузке рейда, `PrtScn` поставит точную GPS-метку с направлением взгляда на общей карте отряда, а `Ctrl+Alt+1..5` отправят быстрые сигналы («Машина уехала», «ООН враждебна», «Погиб», «Точка сбора», «План Б») без Alt-Tab.
4. **Сверьте выходы и разберите лут.** После спавна отметьте выходы пресетом или кликами по карте — штаб рассчитает общий выход и План Б (с учётом лимита 4 ЧВК на машину). После рейда нажмите «Вышел — зачесть всё» или «Погиб — сбросить находки».

Для общей карточки рейда добавьте бота в закрытую группу и отправьте `/bind` от администратора штаба с правами администратора группы. Остальные команды — в `/help`.

## Локальный запуск без Telegram

Нужен **Go 1.26**. Веб-интерфейс и 12 карт встроены в один исполняемый файл.

```sh
go test -race ./...
go build -o dist/eft-shtab .
BOT_TOKEN='' ADMIN_IDS=1 EFT_DIR="$PWD/dist/demo" ./dist/eft-shtab
```

Во втором терминале получите код первого входа и откройте [локальный портал](http://127.0.0.1:8765/):

```sh
EFT_DIR="$PWD/dist/demo" ./dist/eft-shtab first-login
```

`ADMIN_IDS=1` подходит только для локального демо. Для рабочего сервера используйте реальные числовые Telegram ID и не запускайте два экземпляра с одним `BOT_TOKEN`.

## Сервер отряда и безопасный деплой

Цель установки — Linux x86-64 с пользовательским `systemd` (`linger` включён) и SSH-доступом по ключу. На машине сборки нужны **Go 1.26**, **Node.js 22+**, `ssh` и `scp`.

Скопируйте [.env.example](.env.example) в `.env` и заполните переменные:

| Переменная | Назначение |
| --- | --- |
| `BOT_TOKEN` | Токен бота от `@BotFather` (обязательно) |
| `ADMIN_IDS` | Числовые Telegram ID админов через запятую (обязательно) |
| `BOT_USERNAME` | Имя бота без `@` (опционально — определяется автоматически через `getMe`) |
| `PORTAL_URL` | Публичный или LAN URL портала для `/web` и Mini App (`https://...` для Named Tunnel / Tailscale) |
| `EFT_AI_MODEL` | Модель `omp` для `/ask` (по умолчанию `openai-codex/gpt-6-luna`) |
| `HTTPS_PROXY` | SOCKS5-прокси для Telegram и Cloudflare edge (`socks5h://127.0.0.1:10808`) |
| `NO_PROXY` | Исключения прокси; по умолчанию `json.tarkov.dev,status.escapefromtarkov.com,tarkovtracker.org,127.0.0.1,localhost` идут напрямую |
| `CLOUDFLARED_TUNNEL_TOKEN` | Токен **Named Cloudflare Tunnel** (рекомендуется вместо quick tunnel) |
| `CLOUDFLARED_IMAGE` | Зафиксированный образ `cloudflared` (по умолчанию `cloudflare/cloudflared:2026.9.1`) |

Установщик `deploy/install.mjs` автоматически выполняет весь безопасный цикл:
1. Прогоняет `go test -race ./...` и `go vet ./...` (можно пропустить флагом `--skip-build`).
2. Кросс-компилирует `dist/eft-shtab` (Linux) и `dist/eft-radio.exe` (Windows) с `-trimpath -ldflags="-s -w"`.
3. Сохраняет на сервере прошлый бинарник (`~/.local/bin/eft-shtab.prev`) и делает консистентный снимок SQLite (`~/.local/share/eft-shtab/backup/pre-deploy-*.db`) до перезапуска.
4. Загружает новый бинарник и unit-файлы, проверяет `loginctl show-user` (linger), перезапускает `eft-shtab.service` и опрашивает `/healthz` до 15 секунд.
5. Если `/healthz` не отвечает — **автоматически откатывается на `eft-shtab.prev`**, перезапускает сервис и печатает хвост `journalctl`.

```sh
# Деплой только в LAN:
node deploy/install.mjs user@host http://192.168.0.236:8765

# Деплой с прокси и HTTPS-туннелем (Named Tunnel при заданном CLOUDFLARED_TUNNEL_TOKEN, иначе Quick Tunnel):
node deploy/install.mjs user@host http://192.168.0.236:8765 socks5h://127.0.0.1:10808 --share

# Деплой со стабильным URL (Named Cloudflare Tunnel или Tailscale Serve/Funnel):
node deploy/install.mjs user@host http://192.168.0.236:8765 --public-url https://eft.example.com --share
```

### Варианты удалённого HTTPS-доступа для друзей

1. **Named Cloudflare Tunnel (рекомендуется для друзей из интернета):**
   - Создайте туннель в Cloudflare Zero Trust -> Public Hostname -> укажите origin `http://192.168.0.236:8765` (или `http://127.0.0.1:8765`).
   - Пропишите `CLOUDFLARED_TUNNEL_TOKEN=...` и `PORTAL_URL=https://eft.example.com` в `.env` и запустите `deploy/install.mjs ... --share`.
   - Плюсы: постоянный HTTPS-адрес, стабильные сессионные куки, мультисоединения без 502/530 обрывов на простое, работает Telegram Mini App.
   - Метрики `cloudflared` привязаны строго к `127.0.0.1:20241` и не торчат в локальную сеть.
2. **Tailscale Serve / Funnel (если уже стоит `tailscaled`):**
   - На сервере авторизуйте узел (`sudo tailscale up`) и опубликуйте локальный порт:
     - Только для своего tailnet (друзья в Tailscale): `sudo tailscale serve --bg http://192.168.0.236:8765`
     - Публичный HTTPS без аккаунта Tailscale у друзей: `sudo tailscale funnel --bg http://192.168.0.236:8765`
   - Укажите полученный `https://<node>.<tailnet>.ts.net` в `PORTAL_URL` и деплойте **без** `--share` (`eft-share.service` не нужен).
3. **Cloudflare Quick Tunnel (`trycloudflare.com`, запасной вариант):**
   - Включается автоматически при `--share`, если `CLOUDFLARED_TUNNEL_TOKEN` пуст.
   - Встроенный watchdog раз в 30с проверяет `http://127.0.0.1:20241/ready`: при обрыве связи с edge удаляет протухший `public-url` и перезапускает контейнер вместо долгого зависания в `530`. При каждом перезапуске URL меняется — берите новую ссылку через `/web`.

### Резервное копирование и эксплуатация

- **Встроенные снимки:** `eft-shtab` сохраняет консистентные SQLite-снимки (`VACUUM INTO`) в `~/.local/share/eft-shtab/backup/`, плюс `deploy/install.mjs` делает `pre-deploy-*.db` перед каждым обновлением.
- **Внешняя копия (off-host):** локальные бэкапы на том же диске не спасут от его поломки. Для регулярной выгрузки на другой ПК/NAS добавьте в cron или планировщик Windows раз в час:
  ```sh
  scp -oBatchMode=yes user@host:.local/share/eft-shtab/backup/*.db ./eft-backups/
  ```
- **Диагностика на сервере:**
  - `systemctl --user status eft-shtab eft-share`
  - `journalctl --user -u eft-shtab -n 100 -f`
  - `loginctl show-user "$USER" -p Linger` (должно быть `Linger=yes`)

## Компаньон `eft-radio.exe` (Windows) и MCP

`eft-radio.exe` работает полностью пассивно и безопасно для BattlEye: читает только текстовые логи EFT (`Logs/`) и имена файлов скриншотов (`Screenshots/`), использует стандартные `RegisterHotKey` без оверлеев и инжектов.

- **Для друзей (без SSH и без Go):**
  1. На портале откройте раздел подключения радио и сгенерируйте личный токен (`POST /api/radio/token`).
  2. Запустите на Windows скрипт с готовым `dist\eft-radio.exe`:
     ```powershell
     .\deploy\bridge.ps1 -PortalUrl https://eft.example.com -Token <PERSONAL_RADIO_TOKEN>
     ```
- **Для администратора (SSH-мост ИИ `omp` + вотчер логов/GPS/хоткеев):**
  ```powershell
  .\deploy\bridge.ps1 user@host
  ```
- **Управление и диагностика компаньона:**
  ```powershell
  .\deploy\bridge.ps1 -Status
  .\deploy\bridge.ps1 -Logs
  .\deploy\bridge.ps1 -Stop
  ```
- **Глобальные хоткеи (без оверлея):**
  - `Ctrl+Alt+1` — Машина уехала (`car_gone`)
  - `Ctrl+Alt+2` — ООН враждебна (`un_hostile`)
  - `Ctrl+Alt+3` — Я погиб (`dead`)
  - `Ctrl+Alt+4` — Точка сбора (`rally_pin`)
  - `Ctrl+Alt+5` — План Б / пересчёт (`plan_b`)
- **MCP (только чтение):** настройте в клиенте команду `ssh -T -oBatchMode=yes user@host .local/bin/eft-shtab mcp` (`raid_brief`, `loot_needs`, `eft_search`, `map_guides`).

## Данные и лицензии

Справочник использует статический JSON API [Tarkov.dev](https://json.tarkov.dev/) и ссылки на первоисточники в карточках. Данные обычного PvP помечены отдельно и не подтверждают правила текущего сезона. Штаб не читает память игры, не перехватывает трафик и не рисует оверлеи поверх клиента.

Код — MIT. Схемы Tarkov.dev и их адаптации — [CC BY-NC-SA 4.0](https://creativecommons.org/licenses/by-nc-sa/4.0/), только для некоммерческого использования. [Авторы, изменения и условия использования карт](web/maps/credits.html).

[Архив Python-версии](https://github.com/bobberdolle1/EFT-Helper/tree/legacy-python) · Ветка `master` содержит только версию на Go.
