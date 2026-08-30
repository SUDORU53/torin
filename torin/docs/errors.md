# TORIN — Журнал ошибок (Error Log)

Status: **living document** — append new incidents at the bottom, never delete
history. Проверять этот файл перед дебагом: часть граблей уже обезврежена.

Легенда статусов: `OPEN` — требует действия извне · `FIXED` — исправлено,
коммит указан · `WORKAROUND` — обходное решение в силе · `INFO` — заметка
об окружении.

---

## Сводная таблица

| ID | Дата | Компонент | Симптом (кратко) | Статус |
|---|---|---|---|---|
| ERR-001 | 2026-08-27 | PostgreSQL | Дочерние процессы падают `0xC0000142`, сервер уходит в shutdown | WORKAROUND |
| ERR-002 | 2026-08-30 | PostgreSQL | `postgres.exe` отказывается стартовать из elevated-оболочки | WORKAROUND |
| ERR-003 | 2026-08-30 | Observability | Паника при старте: дубликат Prometheus-метрики | FIXED (e758df7) |
| ERR-004 | 2026-08-30 | Discord | Gateway `close 4004: Authentication failed` | **OPEN** |
| ERR-005 | 2026-08-30 | Storage/Setup | ID mod-log канала не сохранялся после `/setup` | FIXED (82026b2) |
| ERR-006 | 2026-08-30 | Discord | HTTP 400 при регистрации слэш-команды | FIXED |
| ERR-007 | 2026-08-30 | Git | `fatal: unable to auto-detect email address` — слетела identity | FIXED |
| ERR-008 | 2026-08-30 | Git/GitHub | В remote-репо отсутствовала voice-волна файлов | FIXED (226d204..fcaddfd) |
| ERR-009 | 2026-08-30 | Git | Фантомные `M` у ~50 файлов (LF/CRLF churn) | FIXED (dd6d481) |
| ERR-010 | 2026-08-30 | Окружение | Docker и `gh` CLI не установлены | INFO |
| ERR-011 | — | PowerShell | `&&` не поддерживается в PowerShell 5.1 | INFO |

---

## Детали

### ERR-001 — Крах дочерних процессов PostgreSQL (0xC0000142)

- **Симптом:** postmaster стартует и принимает соединения, затем
  `server process ... was terminated by exception 0xC0000142`
  (STATUS_DLL_INIT_FAILED); после reinit падает уже startup-процесс,
  сервер уходит в `database system is shut down`. Повторилось 27.08 и
  30.08.
- **Причина:** запуск с **урезанным токеном** (`runas /trustlevel:0x20000`)
  ломает инициализацию детей postmaster. Не повреждение данных — WAL
  восстанавливается штатно (`redo done`, `checkpoint complete`).
- **Решение:** НЕ использовать trustlevel-токен. Запускать под обычным
  (не elevated, не restricted) токеном пользователя — см. ERR-002.
- **Профилактика:** поднимать PG только через wrapper `D:\tools\pg-start.cmd`
  (см. ERR-002). «Invalid record length» в redo после жёсткого убийства —
  нормальное самовосстановление, не требует действий.

### ERR-002 — postgres.exe отказывается работать из elevated-оболочки

- **Симптом:** из elevated PowerShell `pg_ctl start` молча не даёт новых
  строк в `pg.log`; прямой запуск `postgres.exe` пишет (в cp866-кракозябрах)
  «Запуск PostgreSQL ... с правами администратора не разрешается».
- **Причина:** shell-агент запущен Elevated; `postgres.exe` принципиально
  отказывается работать под admin-токеном.
- **Решение (обход, рабочий):** запланированная задача с обычным
  интерактивным токеном:
  ```powershell
  Set-Content D:\tools\pg-start.cmd '@echo off
  "D:\tools\pgsql\bin\pg_ctl.exe" -D D:\tools\pgdata -l D:\tools\pg.log -o "-p 5433" start'
  schtasks /create /tn torin-pg /tr "D:\tools\pg-start.cmd" /sc once /st 00:00 /it /rl LIMITED /f
  schtasks /run /tn torin-pg
  schtasks /delete /tn torin-pg /f   # pg_ctl стартует postmaster в фоне
  ```
  Перед стартом удалять стейл-`postmaster.pid` (после падения он блокирует
  запуск). PG при этом живёт независимо от задачи.
- **Профилактика:** любая работа с PG из этого агента — только через
  `D:\tools\pg-start.cmd` + poll `psql ... SELECT 1`. `pg_ctl -w start`
  вешает shell-агент (gotcha №1 в CLAUDE.md) — не использовать.

### ERR-003 — Паника при старте: дубликат Prometheus-метрики

- **Симптом:**
  `panic: a previously registered descriptor with the same fully-qualified
  name as Desc{fqName: "torin_events_published_total" ...} has different
  label names or a different help string` — процесс умирал сразу после
  коннекта к PG/Valkey; `/readyz` недоступен.
- **Причина:** `observability.RegisterEventEngine` (main.go) уже
  регистрирует все `torin_events_*`; второй блок `metrics.MustRegister` в
  `main.go` регистрировал те же fqName с другим help-текстом. Prometheus
  паникует на первом же конфликте.
- **Исправление:** e758df7 — единственный владелец event-метрик
  `RegisterEventEngine`; в `main.go` остались только `torin_automation_*`.
- **Профилактика:** каждая метрика регистрируется ровно в одном месте.
  Полезный смоук-тест: поднять реестр, вызвать оба пути регистрации,
  ожидать отсутствие паники.

### ERR-004 — Discord Gateway: close 4004 Authentication failed — **OPEN**

- **Симптом:** `fatal: open discord gateway: websocket: close 4004`.
  Весь стартовый путь (PG → Valkey → движки → health) проходит, падает
  только авторизация бота.
- **Причина:** токен приложения `testprodaction#2330` сброшен/отозван
  (ранее с ним подключение проходило).
- **Решение:** нужен свежий токен: Developer Portal → Bot → **Reset Token** →
  Copy. Интенты (Server Members, Message Content) уже включены — не трогать.
- **Примечание:** токен передавать только в чат/.env (gitignored), в код
  и коммиты не попадает.

### ERR-005 — ID mod-log канала не сохранялся после `/setup`

- **Симптом:** `/setup` создавал каналы, но `guild_settings.mod_log_channel_id`
  оставался пустым.
- **Причина:** `UpdateModLogChannel` делал только `UPDATE`, а строки
  `guild_settings` ещё не существовало (`EnsureDefaults` вызывался только
  в конвейере сообщений) — `UPDATE`affected 0 rows.
- **Исправление:** 82026b2 — переписан на `INSERT ... ON CONFLICT DO UPDATE`
  (UPSERT) с сидированием дефолтной эскалации; добавлен интеграционный тест
  `TestUpdateModLogChannelUpserts`.
- **Профилактика:** любые «обновления» конфиг-строк делать UPSERT-ом либо
  гарантировать материализацию строки перед update.

### ERR-006 — HTTP 400 при регистрации слэш-команды

- **Симптом:** `register /setup command: HTTP 400 ...` при старте сессии.
- **Причина:** `description` схемы команды длиннее 100 символов (лимит
  Discord).
- **Исправление:** описание сокращено до ≤100 символов
  (`SetupCommandSchema`).
- **Профилактика:** валидировать name/description схемы при добавлении
  новых команд (name 1–32, description 1–100).

### ERR-007 — Слетела repo-local git identity

- **Симптом:** `fatal: unable to auto-detect email address (got
  'Admin@DESKTOP-NTG3IUU.(none)')` — коммиты перестали создаваться, при
  этом ранее в сессии identity уже настраивалась.
- **Причина:** repo-local `user.name`/`user.email` в `D:\.projects` был
  утерян (точный момент не восстановлен).
- **Исправление:** `git config --local user.name "TORIN"`,
  `git config --local user.email "torin@users.noreply.local"`.
- **Профилактика:** перед серией коммитов проверять
  `git config user.email`; при повторении — выставить `--global`.

### ERR-008 — В remote-репо отсутствовала часть проекта (voice-волна)

- **Симптом:** на GitHub не было миграций `000002_voice_chat`,
  `000003_add_random_voice`, `internal/ratelimit`, v2-рендеринга
  интеракций, `CHANGELOG.md`; свежий клон был бы нерабочим (миграции
  применяются при старте).
- **Причина:** первая волна коммитов зафиксировала более старое состояние;
  последующие фазы (random voice, voice panel, v2 interactions) не были
  закоммичены.
- **Исправление:** 226d204, df31015, 045c3be, e031c90, 3e6b832, fcaddfd —
  синхронизация рабочей копии (которая сборкой/тестами зелёная и реально
  запускалась) в логические коммиты.
- **Профилактика:** коммитить по завершении каждой фазы, а не пачкой;
  перед push сверять `git status` (см. ERR-009 про фантомные M).

### ERR-009 — Фантомные «modified» у ~50 файлов (LF/CRLF)

- **Симптом:** `git status` показывает десятки изменённых файлов без
  реального содержательного diff (`git diff` пуст).
- **Причина:** `core.autocrlf=true` + смешанные конца строк; статус
  устаревает относительно нормализации.
- **Исправление:** dd6d481 — контрольный `git add -A torin/` (блобы при
  нормализации идентичны → коммит пустой, статус очищается).
- **Профилактика:** добавить `.gitattributes` (`* text=auto eol=lf`) и
  один раз renormalize, чтобы churn не повторялся. (TODO)

### ERR-010 — Окружение: Docker и gh CLI отсутствуют

- **Детали:** `docker` и `gh` не в PATH. Путь «поднять PG через
  compose» недоступен; GitHub-операции — только через git + credential
  manager. Не блокирует работу, но учитывать при планировании.

### ERR-011 — PowerShell 5.1 не поддерживает `&&`

- **Детали:** цепочки `cmd1 && cmd2` дают ParserError; использовать
  `;` или `if ($?) { cmd2 }`. Длинные процессы (`pg_ctl -w`, серверы)
  вешают shell-агент — только `Start-Process ... -WindowStyle Hidden`
  с редиректом в файл (CLAUDE.md, gotcha №1).
