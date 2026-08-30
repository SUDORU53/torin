# TORIN — Enterprise Production Development Plan

## 0. Роль и цель

Ты работаешь над **TORIN** — автономной enterprise-платформой автоматизации и модерации Discord.

TORIN не должен проектироваться как обычный Discord-бот.

Целевая система:

- production;
- 10 000+ одновременных пользователей;
- высокая нагрузка на Discord events;
- максимально автономная работа;
- минимальное влияние человеческого фактора;
- автоматическое принятие решений;
- автоматическое обслуживание;
- отказоустойчивость;
- горизонтальное масштабирование;
- предсказуемая производительность.

Главный принцип:

> Администратор занимается сообществом. TORIN занимается технической эксплуатацией, модерацией и автоматизацией.

Любая безопасная операция, которую можно автоматизировать, не должна требовать ручного вмешательства администратора.

---

# 1. Технологический стек

## Core

Основной язык:

**Go**

Не использовать Rust, C++, Python или другие языки в core-системе без отдельного архитектурного обоснования.

Go используется для:

- Discord Gateway;
- Event Engine;
- Policy Engine;
- Automation Engine;
- Moderation;
- Anti-Spam;
- Voice Manager;
- Scheduler;
- Storage layer;
- Health;
- Observability;
- Self-Healing.

## Infrastructure

Использовать:

- Docker;
- Docker Compose на начальном этапе;
- PostgreSQL;
- Valkey.

Контейнеры:

```text
torin
valkey
postgres
```

Каждый сервис изолирован.

PostgreSQL и Valkey не должны находиться внутри контейнера TORIN.

---

# 2. Главный архитектурный принцип

Архитектура должна быть:

```text
Event-driven
+
Policy-driven
+
Automation-first
+
Stateless
+
Failure-tolerant
+
Performance-oriented
+
Horizontally scalable
```

Базовый pipeline:

```text
Discord Event
      ↓
Event Engine
      ↓
Rule Engine
      ↓
Policy Engine
      ↓
Decision Engine
      ↓
Automation Engine
      ↓
Action Executor
      ↓
Audit / State
```

Не смешивать Discord transport logic и business logic.

---

# 3. Контейнерная архитектура

Начальная архитектура:

```text
                    INTERNET
                       │
                       ▼
                  DISCORD API
                       │
                       ▼
             ┌──────────────────┐
             │      TORIN       │
             │      Go          │
             │    container     │
             └────────┬─────────┘
                      │
            ┌─────────┴─────────┐
            ▼                   ▼
      ┌───────────┐       ┌────────────┐
      │  Valkey   │       │ PostgreSQL │
      │ container │       │  container │
      └───────────┘       └────────────┘
```

Все контейнеры находятся во внутренней Docker network.

Наружу не публиковать:

```text
Valkey
PostgreSQL
```

если это не требуется специальной инфраструктурной задачей.

---

# 4. Zero-Config / Autonomous принцип

TORIN не должен требовать десятков ручных конфигураций.

Использовать:

```text
Smart Defaults
+
Configuration by Exception
```

После установки TORIN должен самостоятельно:

1. проверить permissions;
2. проверить структуру сервера;
3. определить существующие технические ресурсы;
4. создать необходимые ресурсы;
5. настроить безопасные permissions;
6. активировать базовые политики;
7. проверить зависимости;
8. начать мониторинг;
9. сохранить состояние;
10. самостоятельно перейти в рабочее состояние.

Администратор не должен вручную:

- чистить strikes;
- удалять временные voice;
- следить за Redis/Valkey;
- следить за PostgreSQL;
- перезапускать TORIN;
- вручную восстанавливать соединения;
- постоянно регулировать anti-spam;
- обслуживать внутренние очереди;
- выполнять технический cleanup.

---

# 5. Архитектура проекта

Не создавать гигантский `main.go`.

Начальная структура:

```text
/cmd
  /torin
    main.go

/internal
  /core
  /config
  /discord
  /events
  /policy
  /automation
  /moderation
  /antispam
  /voice
  /scheduler
  /storage
  /valkey
  /postgres
  /permissions
  /audit
  /health
  /observability

/migrations

/deploy

/docs

Dockerfile
compose.yml
go.mod
go.sum
README.md
```

Каждый пакет должен иметь одну четкую ответственность.

---

# 6. Discord Event Engine

Все важные Discord events должны проходить через единую систему.

Архитектурно поддержать:

- message create;
- message update;
- message delete;
- member join;
- member leave;
- member update;
- reaction;
- role update;
- channel update;
- voice state update;
- ban;
- unban;
- timeout;
- interactions;
- slash commands.

Event Engine обязан поддерживать:

- normalization;
- routing;
- cancellation;
- timeout;
- retries там, где они безопасны;
- idempotency;
- backpressure;
- bounded concurrency.

Нельзя создавать бесконтрольное количество goroutines.

---

# 7. Rule Engine

Rule Engine отвечает за определение условий.

Пример:

```text
MESSAGE_CREATE
    ↓
message frequency > threshold
    ↓
SPAM RULE
    ↓
VIOLATION
```

Rule Engine не должен непосредственно выполнять Discord API actions.

Rule Engine только определяет факт и severity нарушения.

---

# 8. Policy Engine

Policy Engine определяет, что делать с событием.

Пример:

```text
Violation
   ↓
Active strikes = 0
   ↓
Policy
   ↓
Timeout 1 hour
```

Следующее нарушение:

```text
Active strikes = 1
   ↓
Timeout 24 hours
```

Третье:

```text
Active strikes = 2
   ↓
Timeout 7 days
```

Политика не должна быть захардкожена в handlers.

Она должна быть отдельным доменным механизмом.

---

# 9. Automation Engine

Automation Engine выполняет решение Policy Engine.

Пример:

```text
EVENT
 ↓
RULE
 ↓
POLICY
 ↓
DECISION
 ↓
ACTION
 ↓
AUDIT
```

Действия могут включать:

- timeout;
- warn;
- kick;
- ban;
- unban;
- purge;
- role action;
- voice action;
- cleanup;
- internal maintenance.

---

# 10. Moderation Engine

Централизованный модуль модерации.

Поддержать:

```text
warn
timeout
kick
ban
unban
purge
moderation case
audit log
strike system
automatic punishment
```

Каждое наказание должно иметь:

```text
case_id
guild_id
user_id
action
reason
severity
source
created_at
expires_at
```

`source` должен позволять понять:

```text
manual
automatic
system
```

---

# 11. Strike System

Активная память о нарушениях пользователя — **7 дней**.

Базовая policy:

```text
1 активное нарушение → timeout 1 час
2 активных нарушения → timeout 1 день
3 последовательных активных нарушения → timeout 7 дней
```

Нельзя жестко зашивать эти значения непосредственно в handlers.

Strike содержит:

```text
guild_id
user_id
violation_type
severity
created_at
expires_at
case_id
```

После `expires_at` strike перестает учитываться автоматически.

Не требовать ручной очистки.

---

# 12. Audit History

Критически важно:

**Strike memory и Audit History — разные системы.**

### Active Strike Memory

Хранится 7 дней.

Используется для:

- escalation;
- punishment calculation;
- anti-abuse logic.

### Audit History

Используется для:

- расследования;
- истории модерации;
- прозрачности;
- аналитики;
- debugging.

Нельзя удалять всю историю модерации через 7 дней только потому, что strike истек.

---

# 13. Anti-Spam

Отдельный high-performance subsystem.

Поддержать архитектурно:

- flood;
- repeated messages;
- mention spam;
- emoji spam;
- caps spam;
- link spam;
- invite spam;
- abnormal message frequency;
- abnormal join patterns;
- NWFS/18+ policy violations;
- raid-like behavior.

Anti-Spam должен работать через:

```text
Event
 ↓
Counters / state
 ↓
Rule
 ↓
Violation
 ↓
Strike
 ↓
Punishment
```

---

# 14. Valkey

Использовать **Valkey вместо Redis**.

Valkey отвечает за ephemeral и high-speed state.

Использовать Valkey для:

- anti-spam counters;
- rate limits;
- TTL state;
- cooldowns;
- temporary sessions;
- deduplication;
- distributed locks;
- ephemeral voice state;
- internal coordination.

Valkey не является authoritative business database.

Не хранить незаменимые бизнес-данные только в Valkey.

Использовать TTL для временных данных.

Пример:

```text
user:123:messages:5s
```

После TTL ключ должен автоматически исчезнуть.

---

# 15. Valkey Performance

Для hot paths использовать:

- connection pooling;
- pipelining;
- batching;
- минимизацию round-trips;
- TTL;
- bounded command concurrency.

Не делать:

```text
network request
network request
network request
network request
```

если операции можно безопасно объединить.

Следить за:

- command latency;
- memory;
- connections;
- blocked operations;
- throughput;
- errors;
- key expiration;
- hit/miss metrics там, где они применимы.

---

# 16. PostgreSQL

PostgreSQL является authoritative source of truth.

Минимальные сущности:

```text
guilds
users
guild_settings
moderation_cases
strikes
violations
audit_logs
voice_configuration
automation_policies
permissions
```

Использовать migrations.

Обязательно:

- foreign keys;
- proper indexes;
- composite indexes там, где необходимо;
- connection pooling;
- parameterized queries;
- transaction boundaries;
- pagination;
- bounded result sets.

Не использовать `SELECT *` в hot paths без причины.

Не допускать N+1 queries.

---

# 17. PostgreSQL Performance

Критические запросы должны измеряться.

Использовать:

```text
EXPLAIN ANALYZE
query latency
connection pool metrics
rows scanned
index usage
```

Перед оптимизацией сначала получить измерение.

Не делать преждевременную оптимизацию без workload evidence.

---

# 18. Performance Engineering

Производительность является частью архитектуры с первого дня.

Не оставлять performance на финальную фазу.

Цели:

- высокий event throughput;
- низкая latency;
- стабильный p95/p99;
- bounded memory usage;
- controlled CPU;
- controlled goroutine count;
- controlled allocations;
- predictable behavior under burst load;
- backpressure;
- bounded queues.

---

# 19. Go Concurrency

Использовать:

- goroutines;
- channels;
- worker pools;
- context cancellation;
- deadlines;
- bounded concurrency;
- backpressure.

Запрещено:

- бесконтрольное создание goroutines;
- бесконечные очереди;
- бесконечные retries;
- blocking operations в hot path без причины.

Каждая долгоживущая операция должна иметь возможность cancellation.

---

# 20. Performance Profiling

Добавить поддержку:

```text
CPU profiling
memory profiling
goroutine profiling
mutex profiling
block profiling
allocation analysis
benchmarks
```

Использовать Go tooling:

```text
go test
go test -race
go test -bench
pprof
```

Performance claims должны подтверждаться измерениями.

Не использовать фразу "масштабируется" без benchmark/load-test evidence.

---

# 21. Performance Budgets

После появления базового workload установить измеряемые цели для:

```text
Event ingestion
Event routing
Rule evaluation
Policy evaluation
Moderation decision
Valkey operation
PostgreSQL critical query
Automation dispatch
```

Отслеживать минимум:

```text
p50
p95
p99
```

Особое внимание уделять p99.

Средняя latency не является достаточной метрикой.

---

# 22. Backpressure

При перегрузке:

```text
load increases
      ↓
queue grows
      ↓
concurrency remains bounded
      ↓
backpressure
      ↓
system remains responsive
```

Не допускать:

```text
load increases
      ↓
unlimited goroutines
      ↓
RAM exhaustion
      ↓
OOM
```

---

# 23. Idempotency

Discord events и внутренние jobs могут быть обработаны повторно.

Критические операции должны быть idempotent.

Обязательно проверить:

- moderation action;
- strike creation;
- voice creation;
- cleanup;
- automation dispatch;
- database writes;
- event processing.

Один event не должен создавать два наказания.

---

# 24. Self-Healing

TORIN должен автоматически восстанавливаться после transient failures.

Отслеживать:

```text
Discord Gateway
Valkey
PostgreSQL
network
internal workers
```

При проблеме:

```text
detect
 ↓
retry
 ↓
backoff
 ↓
reconnect
 ↓
validate
 ↓
resume
```

Использовать ограниченные retries и exponential backoff.

Не создавать бесконечные retry loops.

---

# 25. Graceful Shutdown

При остановке:

```text
stop accepting new work
        ↓
cancel new operations
        ↓
finish safe in-flight operations
        ↓
shutdown workers
        ↓
close Discord
        ↓
close Valkey
        ↓
close PostgreSQL
        ↓
exit
```

---

# 26. Temporary Voice

Voice Manager должен поддерживать:

- temporary voice;
- owner;
- permissions;
- settings;
- navigation;
- random voice;
- automatic cleanup;
- recovery after restart.

Сценарий:

```text
User joins Create Voice
        ↓
TORIN creates channel
        ↓
User moved there
        ↓
Owner assigned
        ↓
Settings applied
```

Пустой voice:

```text
0 users
   ↓
grace period
   ↓
automatic deletion
```

Не оставлять мусорные каналы.

После рестарта сверять состояние TORIN с фактическим состоянием Discord.

---

# 27. Random Voice

При выборе random voice:

1. получить подходящие каналы;
2. проверить permissions;
3. проверить capacity;
4. исключить недоступные;
5. выбрать случайный подходящий;
6. переместить пользователя.

Не выбирать канал без проверки состояния.

---

# 28. Autonomous Cleanup

TORIN самостоятельно очищает:

- expired strikes;
- temporary voice;
- expired sessions;
- ephemeral state;
- temporary jobs;
- internal stale state.

Cleanup не должен требовать команды администратора.

---

# 29. Observability

Добавить:

- structured logs;
- metrics;
- health;
- readiness;
- liveness;
- tracing hooks;
- latency metrics;
- error metrics.

Метрики:

```text
events/sec
event latency
p50
p95
p99
moderation actions
automation actions
Valkey latency
PostgreSQL latency
queue depth
goroutines
CPU
RAM
GC
allocations
Discord reconnects
Discord API errors
rate limits
```

---

# 30. Health System

TORIN должен сам знать состояние:

```text
Discord      OK/FAIL
Valkey       OK/FAIL
PostgreSQL   OK/FAIL
Event Engine OK/FAIL
Automation   OK/FAIL
Moderation   OK/FAIL
Voice        OK/FAIL
Scheduler    OK/FAIL
```

При обнаружении проблемы:

```text
detect
 ↓
attempt recovery
 ↓
verify
 ↓
only then alert
```

---

# 31. Security

Security by default.

Требования:

- no hardcoded secrets;
- no hardcoded bot token;
- environment/secrets;
- minimal Discord permissions;
- input validation;
- parameterized SQL;
- secure Docker configuration;
- private database services;
- auditability;
- safe defaults.

---

# 32. Docker

Использовать multi-stage build.

Production image должна содержать только необходимое runtime.

Контейнеры:

```text
torin
valkey
postgres
```

PostgreSQL:

- persistent volume.

Valkey:

- отдельный container;
- отдельная configuration;
- отдельный lifecycle.

TORIN:

- stateless;
- no persistent business state in container filesystem.

---

# 33. Horizontal Scaling

Не проектировать приложение как single-process forever.

Архитектура должна позволять:

```text
TORIN-1
TORIN-2
TORIN-3
TORIN-N
```

При этом состояние находится во внешних системах:

```text
Valkey
PostgreSQL
```

Application layer не должен зависеть от локальной RAM конкретного экземпляра.

---

# 34. Discord Scaling

Учесть дальнейшее использование Discord sharding.

Не считать 10 000 online окончательным лимитом.

Архитектура должна быть пригодна к дальнейшему росту guilds/users/events.

---

# 35. Не усложнять раньше времени

На первой стадии НЕ добавлять без необходимости:

- Kubernetes;
- Kafka;
- NATS;
- RabbitMQ;
- десятки микросервисов;
- Valkey Cluster;
- PostgreSQL replicas;
- отдельный API service;
- отдельный Worker service.

Сначала:

```text
TORIN
+
Valkey
+
PostgreSQL
```

Но код должен иметь четкие границы, позволяющие позже вынести отдельные компоненты.

---

# 36. Database Design Phase

До реализации большого количества бизнес-логики:

1. спроектировать сущности;
2. создать ER model;
3. определить relations;
4. определить indexes;
5. определить retention;
6. определить transactions;
7. определить idempotency;
8. определить cleanup.

Не создавать таблицы бессистемно по мере разработки handlers.

---

# 37. Testing

Обязательные уровни:

## Unit tests

Проверять:

- policies;
- rules;
- strike calculation;
- expiration;
- anti-spam;
- permissions;
- automation.

## Integration tests

Проверять:

- PostgreSQL;
- Valkey;
- Discord adapters;
- moderation workflows;
- voice lifecycle.

## Race tests

Использовать:

```text
go test -race ./...
```

## Benchmarks

Использовать:

```text
go test -bench ./...
```

для критических компонентов.

---

# 38. Load Testing

Проверить минимум:

```text
10,000 simulated users
```

Scenarios:

1. normal workload;
2. message burst;
3. spam burst;
4. raid-like burst;
5. moderation burst;
6. voice burst;
7. Valkey latency;
8. PostgreSQL latency;
9. Discord reconnect;
10. duplicate events;
11. service restart;
12. dependency outage.

Измерять:

```text
throughput
p50
p95
p99
CPU
RAM
goroutines
GC
allocations
Valkey latency
PostgreSQL latency
queue depth
error rate
```

---

# 39. Failure Testing

Обязательно проверить:

```text
Valkey unavailable
PostgreSQL unavailable
Discord Gateway reconnect
temporary network loss
database latency spike
Valkey latency spike
worker overload
duplicate events
TORIN restart
container restart
temporary Discord API failure
```

Система должна деградировать контролируемо.

---

# 40. Documentation

Создать:

```text
/docs
  requirements.md
  architecture.md
  decisions.md
  database.md
  performance.md
  operations.md
  security.md
  testing.md
```

Не писать документацию только после завершения проекта.

Архитектурные решения фиксировать по мере разработки.

---

# 41. Development Phases

## PHASE 0 — Architecture

До большого объема кода:

- проанализировать требования;
- определить архитектурные границы;
- спроектировать event model;
- спроектировать domain model;
- спроектировать database;
- спроектировать Valkey usage;
- определить performance goals;
- определить failure scenarios.

Создать:

```text
docs/requirements.md
docs/architecture.md
docs/decisions.md
docs/database.md
docs/performance.md
```

---

## PHASE 1 — Foundation

Реализовать:

- Go module;
- project structure;
- configuration;
- logging;
- context;
- errors;
- Docker;
- Compose;
- health;
- graceful shutdown.

Запустить:

```text
TORIN
Valkey
PostgreSQL
```

---

## PHASE 2 — Storage

Реализовать:

- PostgreSQL pool;
- migrations;
- repositories;
- Valkey client;
- TTL;
- health checks.

Добавить tests.

---

## PHASE 3 — Discord Core

Реализовать:

- Gateway;
- reconnect;
- event normalization;
- interaction framework;
- permission layer.

Не размещать domain logic в handlers.

---

## PHASE 4 — Event Engine

Реализовать:

- event abstraction;
- routing;
- bounded worker pools;
- context cancellation;
- backpressure;
- idempotency.

Провести первые benchmarks.

---

## PHASE 5 — Rule + Policy + Automation

Реализовать:

```text
Rule Engine
Policy Engine
Decision Engine
Automation Engine
Action Executor
Audit
```

Провести performance tests.

---

## PHASE 6 — Moderation

Реализовать:

- cases;
- warn;
- timeout;
- kick;
- ban;
- unban;
- purge;
- strikes;
- expiration;
- automatic punishment;
- audit.

---

## PHASE 7 — Anti-Spam

Реализовать:

- flood;
- repeated content;
- mention spam;
- links;
- invites;
- abnormal frequency;
- strike escalation.

Valkey должен использоваться в hot paths.

Провести load tests.

---

## PHASE 8 — Voice

Реализовать:

- temporary channels;
- owner;
- permissions;
- settings;
- random voice;
- navigation;
- cleanup;
- restart recovery.

---

## PHASE 9 — Autonomous Operations

Реализовать:

- automatic cleanup;
- expiration;
- self-healing;
- reconnect;
- dependency recovery;
- health monitoring;
- stale-state cleanup.

---

## PHASE 10 — Performance Engineering

Не просто benchmark.

Провести:

- CPU profiling;
- memory profiling;
- goroutine profiling;
- allocation analysis;
- pprof;
- PostgreSQL query analysis;
- Valkey latency tests;
- burst tests;
- concurrency tests;
- 10k simulation.

Обнаруженные bottlenecks исправлять на основании measurements.

---

## PHASE 11 — Production Hardening

Проверить:

- security;
- secrets;
- migrations;
- failure recovery;
- graceful shutdown;
- observability;
- data retention;
- backups;
- persistence;
- deployment;
- load.

---

# 42. Правила для Claude Code

Не начинать с написания всей системы.

Сначала PHASE 0.

Не создавать тысячи строк кода без архитектурного основания.

После каждого этапа:

1. показать что создано;
2. показать измененную структуру;
3. запустить тесты;
4. исправить ошибки;
5. проверить performance;
6. зафиксировать архитектурные решения;
7. перейти дальше.

Не оставлять critical TODO вместо заявленной функциональности.

Не использовать fake implementations.

Не объявлять функцию реализованной, если она фактически не работает.

Не добавлять технологию без технической причины.

Не делать premature microservices.

Не оптимизировать без измерения.

Не считать отсутствие ошибок достаточным доказательством производительности.

---

# 43. Definition of Done

TORIN не считается production-ready, пока не выполнены все условия:

```text
[x] Go core
[x] Docker isolation
[x] Valkey isolated
[x] PostgreSQL isolated
[x] Persistent PostgreSQL
[x] Stateless application
[x] Event Engine
[x] Rule Engine
[x] Policy Engine
[x] Automation Engine
[x] Moderation Engine
[x] Anti-Spam
[x] Strike system
[x] 7-day active strike expiration
[x] Audit history
[x] Temporary Voice
[x] Random Voice
[x] Automatic cleanup
[x] Self-healing
[x] Graceful shutdown
[x] Health checks
[x] Structured logging
[ ] Metrics
[x] Idempotency
[x] Backpressure
[x] Rate limiting
[x] Bounded concurrency
[x] PostgreSQL optimization
[x] Valkey optimization
[x] Unit tests
[ ] Integration tests
[x] Race tests
[ ] Benchmarks
[ ] Load tests
[ ] Failure tests
[ ] 10k+ simulation
[x] Security review
[x] Documentation
```

---

# 44. Финальное видение TORIN

Целевая система:

```text
                         DISCORD
                            │
                            ▼
                   ┌────────────────┐
                   │   TORIN / Go   │
                   │                │
                   │ Event Engine   │
                   │ Rule Engine    │
                   │ Policy Engine  │
                   │ Automation     │
                   │ Moderation     │
                   │ Anti-Spam      │
                   │ Voice          │
                   │ Scheduler      │
                   │ Self-Healing   │
                   │ Observability  │
                   └───────┬────────┘
                           │
                ┌──────────┴──────────┐
                ▼                     ▼
          ┌────────────┐       ┌──────────────┐
          │   Valkey   │       │  PostgreSQL  │
          │ ephemeral  │       │ authoritative│
          │   state    │       │    state     │
          └────────────┘       └──────────────┘
```

TORIN должен быть:

**Autonomous**
**Stateless**
**Self-Healing**
**Policy-Driven**
**Performance-Oriented**
**Production-Grade**
**Horizontally Scalable**

Главный приоритет:

```text
Correctness
>
Reliability
>
Predictable Performance
>
Scalability
>
Feature count
```

Начни с PHASE 0.

Не переходи к большому объему реализации, пока архитектурные документы, границы компонентов, схема PostgreSQL, модель Valkey и performance strategy не зафиксированы.