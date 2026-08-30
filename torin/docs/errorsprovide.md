# TORIN — Отчёт по исправлениям кода (errorsprovide)

Date: 2026-08-30 · Scope: только изменения **кода** этой сессии.
Операционные/окруженческие инциденты (PG elevated, Discord 4004 и т.д.) —
см. `docs/errors.md`; здесь они упомянуты лишь как контекст верификации.

---

## Сводка

| # | Тип | Файл(ы) | Суть | Коммит |
|---|---|---|---|---|
| FIX-1 | bug (startup) | `cmd/torin/main.go` | Убран дубликат регистрации `torin_events_*` в Prometheus — паника при старте | `e758df7` |
| FIX-2 | bug (data loss) | `internal/postgres/repositories.go` | `UpdateModLogChannel`: UPDATE → UPSERT — `/setup` терял ID mod-log | `82026b2` |
| FIX-3 | style | 6 файлов | `gofmt` | `43b5889` |
| SYNC | repo sync | 15+ файлов | Долив незакоммиченной voice-волны (миграции, ratelimit, v2-interactions) | `226d204..fcaddfd` |

Верификация после всех правок: `go build` ✅ · `go vet` ✅ · `gofmt -l` пусто ✅ ·
`go test ./...` все пакеты ok ✅ · бот проходит PG → Valkey → миграции v2/v3 →
health-регистри → падает только на Discord-авторизации (токен, не код).

---

## FIX-1 — Паника при старте: дубликат Prometheus-метрики

**Коммит:** `e758df7` — `fix(cmd): register event metrics once — duplicate fqName panicked at startup`

**Симптом (runtime):**
```
panic: a previously registered descriptor with the same fully-qualified name
as Desc{fqName: "torin_events_published_total", help: "Total events accepted
by the Event Engine", ...} has different label names or a different help string
goroutine 1 [running]: prometheus.(*Registry).MustRegister(...) main.run(...) cmd/torin/main.go:163
```
Процесс умирал сразу после коннекта к PostgreSQL/Valkey; `/readyz` не поднимался.

**Причина:** одно и то же имя метрики регистрировалось дважды с *разным*
help-текстом. `prometheus.Registry` разрешает дубликат только при полном
совпадении дескриптора (fqName + help + labels) — при расхождении help
паникует.

**Было** (`cmd/torin/main.go`, до правки):
```go
// main.go:106 — владелец event-метрик (все torin_events_*):
observability.RegisterEventEngine(metrics, engine)

// main.go:163 — второй блок, ТЕ ЖЕ имена, ДРУГОЙ help:
metrics.MustRegister(
	observability.NewCounterFunc("torin_events_published_total",
		"Total events accepted by the Event Engine", func() float64 {
			return float64(engine.Snapshot().Published)
		}),
	observability.NewCounterFunc("torin_events_processed_total", /* ... */),
	observability.NewCounterFunc("torin_events_shed_total", /* ... */),
	observability.NewCounterFunc("torin_events_duplicate_total", /* ... */),
	observability.NewCounterFunc("torin_events_panicked_total", /* ... */),
	observability.NewCounterFunc("torin_events_errored_total", /* ... */),
	// + 4 × torin_automation_*
)
```

**Стало:**
```go
// Prometheus metrics (plan §29) read existing atomic counters from the
// engines on scrape — no separate update loop needed. Event Engine
// metrics are owned by observability.RegisterEventEngine above; only
// the automation counters are registered here (duplicate fqNames with
// a different help string panic the registry at startup).
metrics.MustRegister(
	observability.NewCounterFunc("torin_automation_dispatched_total",
		"Total automation dispatches", func() float64 {
			return float64(autoEngine.Snapshot().Dispatched)
		}),
	observability.NewCounterFunc("torin_automation_succeeded_total", /* ... */),
	observability.NewCounterFunc("torin_automation_already_handled_total", /* ... */),
	observability.NewCounterFunc("torin_automation_failed_total", /* ... */),
)
```

**Инвариант после фикса:** у каждой метрики ровно один владелец регистрации:
`torin_events_*` + `torin_events_queue_depth` → `observability.RegisterEventEngine`,
`torin_automation_*` → `cmd/torin/main.go`.

**Профилактика:** при добавлении метрики — регистрировать в одном месте;
смоук-тест «поднять реестр двумя путями» — кандидат в CI.

---

## FIX-2 — `/setup` не сохранял ID канала модераторского лога

**Коммит:** `82026b2` — `fix(postgres): make UpdateModLogChannel UPSERT so /setup persists mod-log id`

**Симптом:** `/setup` создавал категорию/каналы, но
`guild_settings.mod_log_channel_id` оставался NULL — модерационный аудит
не знал, куда постить.

**Причина:** порядок операций. `/setup` (ADR-017) создаёт каналы **до**
первого сообщения гильдии; строку `guild_settings` в этот момент ещё никто
не материализовал (`EnsureDefaults` вызывается только в конвейере
сообщений). Чистый `UPDATE ... WHERE` затрагивал 0 строк и молча «успешно»
возвращался.

**Было** (`internal/postgres/repositories.go`):
```go
// UpdateModLogChannel persists the channel TORIN posts moderation audit to.
// The row is created on first touch by EnsureDefaults, so this only updates.
func (r *SettingsRepo) UpdateModLogChannel(ctx context.Context, guildID, channelID int64) error {
	_, err := r.pool.Exec(ctx, `
UPDATE guild_settings SET mod_log_channel_id = $2, updated_at = now()
WHERE guild_id = $1`, guildID, channelID)
	return err
}
```

**Стало:**
```go
// UpdateModLogChannel persists the channel TORIN posts moderation audit to.
// Implemented as UPSERT so it works whether or not EnsureDefaults has run
// yet (e.g. the /setup command creates the channel before any event has
// materialized the settings row — ADR-017).
func (r *SettingsRepo) UpdateModLogChannel(ctx context.Context, guildID, channelID int64) error {
	_, err := r.pool.Exec(ctx, `
INSERT INTO guild_settings (guild_id, mod_log_channel_id, escalation)
VALUES ($1, $2, $3::jsonb)
ON CONFLICT (guild_id) DO UPDATE
SET mod_log_channel_id = EXCLUDED.mod_log_channel_id, updated_at = now()
`, guildID, channelID, defaultEscalationJSON())
	return err
}

// defaultEscalationJSON returns the baseline ladder JSON used when a
// settings row is created implicitly by UpdateModLogChannel.
func defaultEscalationJSON() string {
	b, _ := json.Marshal(storage.DefaultEscalation)
	return string(b)
}
```

**Семантика:** если строки нет — создаётся с дефолтной лестницей эскалации;
если есть — обновляется только `mod_log_channel_id` (существующая
эскалация не перезаписывается, `EXCLUDED` берётся лишь по одному полю).
Путь `EnsureDefaults` (`ON CONFLICT DO NOTHING`) не конфликтует.

**Тест:** `internal/postgres/integration_test.go` → `TestUpdateModLogChannelUpserts`:
1. вызов на гильдии **без** предсозданной строки → `mod_log_channel_id = 777`,
   `Escalation` = 3 дефолтных шага;
2. повторный вызов → `888`, escalation не изменился.

**Инвариант после фикса:** любые «обновления» конфиг-строк — UPSERT либо
гарантированная материализация строки перед update.

---

## FIX-3 — gofmt

**Коммит:** `43b5889` — `style: gofmt`. Файлы: `discord/interactions_test.go`,
`discord/setup.go`, `discord/voicepanel.go`, `events/simulation_test.go`,
`voicepanel/controller.go`, `migrations/embed.go`. Только форматирование,
поведения не меняет.

---

## SYNC — долив voice-волны в репозиторий

Рабочая копия содержала незакоммиченную фазу (random voice + voice panel +
v2-интеракции); на GitHub её не было — свежий клон был бы нерабочим.
Разложено в логические коммиты:

| Коммит | Содержание |
|---|---|
| `226d204` | `feat(voice)` — миграции `000002_voice_chat`, `000003_add_random_voice`; `storage.VoiceConfiguration.RandomChannelID`; random-voice в `voice.Manager`; `/setup` создаёт `🔀・Случайная・🔀` рядом с join-to-create hub |
| `df31015` | `fix(postgres)` — `ensureGuild`/`ensureUser` перед вставкой moderation case (FK safety) |
| `045c3be` | `feat(discord)` — v2-рендеринг интеракций (+253 строки в `interactions.go`), дополнения `session.go`, тест `v2_render_test.go` |
| `e031c90` | `feat(ratelimit)` — пакет `internal/ratelimit` |
| `3e6b832` | `feat(observability)` — интерфейс `EventEngine` в `metrics.go` (разворязка реестра от internals events-пакета) |
| `fcaddfd` | `chore` — compose публикует `8080:8080`, `.gitignore` + `.env*`, конфиг Valkey, `CHANGELOG.md`, план-док |
| `dd6d481` | `chore` — LF/CRLF-нормализация (фантомные `M` очищены) |

Проверка SYNC: бот на этой рабочей копии стартовал и применил миграции
v2/v3 (`migration applied version=2 name=voice_chat`, `version=3
name=add_random_voice`) — см. лог запуска 2026-08-30.

---

## Что осталось открытым (не код)

- **Discord 4004 Authentication failed** — токен сброшен на стороне
  Developer Portal; нужен новый (см. `docs/errors.md` ERR-004). Код
  обработан корректно: fail-fast с понятным `fatal:` вместо зависания.
