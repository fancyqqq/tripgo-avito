# TripGo: trip-service

Сервис поездок на Go. После ЛР4 операции доступны через HTTP и gRPC, Push Service вызывается по gRPC, завершение поездки публикует событие в Kafka, а входящие команды создают поездки с защитой от повторной доставки и DLQ для ошибок. Сохранены PostgreSQL, транзакции, HTTP-идемпотентность, маршруты, фоновый запрос координат и OpenTelemetry из ЛР1–3.

## Запуск

Нужны Go 1.27.1+, Docker, make и [tripgoctl](https://github.com/course-go-autumn-2026/course-infra). Для `make generate` нужен установленный `protoc`, для ручной проверки gRPC — `grpcurl`. Для установки линтера нужен curl, для нагрузочного скрипта — Python 3 и psql. goose, oapi-codegen, mockgen, protoc-gen-go и protoc-gen-go-grpc закреплены в `go.mod` и вызываются через `go tool`.

```bash
tripgoctl cluster start
tripgoctl environment start
tripgoctl connect
make migrate
make run
```

[environment.toml](environment.toml) выбирает окружение ЛР4: PostgreSQL, наблюдаемость, Push Service и Redpanda. Makefile читает созданный `tripgoctl` файл `.env`. Адреса компонентов, Redpanda Console и готовые команды `rpk` показывает `tripgoctl connect`. Миграции применяются отдельно от запуска приложения; миграция `00006` создаёт inbox `processed_commands` для команд Kafka.

## HTTP API

| Метод | Путь | Назначение |
|---|---|---|
| POST | `/api/v1/trips` | создать поездку |
| GET | `/api/v1/trips/{tripId}` | получить поездку |
| POST | `/api/v1/trips/{tripId}/finish` | завершить поездку |
| POST | `/api/v1/trips/{tripId}/positions` | сохранить координату |
| GET | `/api/v1/trips/{tripId}/positions` | получить маршрут |
| GET | `/health` | liveness |
| GET | `/ready` | проверка БД; при недоступности — 503 |

Контракт — [trip-service.openapi.yaml](contracts/openapi/trip-service.openapi.yaml). Ошибки возвращаются в `application/problem+json` со стабильным полем `code`.

Координата сохраняется с ответом `201`; отсутствующая поездка даёт `404`, завершённая — `409`, неверные координаты или дата более чем на минуту в будущем — `400`. Маршрут доступен после завершения, сортируется по `recorded_at, id`; без точек возвращается `{"positions":[]}`.

Для существующей активной поездки укажи её UUID в `TRIP_ID`:

```bash
RECORDED_AT=$(date -u +%FT%TZ)
curl -i -X POST "localhost:8080/api/v1/trips/$TRIP_ID/positions" \
  -H 'Content-Type: application/json' \
  -d "{\"coordinates\":{\"latitude\":59.935,\"longitude\":30.335},\"recorded_at\":\"$RECORDED_AT\"}"
curl -i "localhost:8080/api/v1/trips/$TRIP_ID/positions"
```

Вставка точки и обновление `last_position_at` выполняются в одной транзакции. `GREATEST` сохраняет максимальное время при приходе точек не по порядку, `FOR UPDATE` согласует запись с завершением поездки.

Создание поездки поддерживает `Idempotency-Key` на 24 часа: первый запрос — `201`, повтор с теми же данными — `200`, с другими — `409 idempotency_conflict`.

## gRPC API

Сервер слушает `GRPC_ADDR` (в окружении курса — `:9091`) параллельно с HTTP. Контракт — [trip_service.proto](contracts/proto/trip/v1/trip_service.proto), полное имя сервиса — `tripgo.trip.v1.TripService`. Оба транспорта вызывают одни и те же usecase; преобразование protobuf и доменных типов находится в gRPC-слое. Время передаётся через `google.protobuf.Timestamp`, цена — `int64`, статус — enum с нулевым `TRIP_STATUS_UNSPECIFIED`.

| Метод | Назначение |
|---|---|
| `CreateTrip` | создать поездку |
| `GetTrip` | получить поездку по `trip_id` |
| `FinishTrip` | завершить поездку и опубликовать событие |
| `AddPosition` | сохранить координату |
| `ListPositions` | получить маршрут; необязательные `from`, `to`, `limit` фильтруют ответ |

HTTP-заголовок `Idempotency-Key` относится к HTTP API; в gRPC-контракте отдельного ключа создания нет. Интерцепторы обеспечивают восстановление после panic, логирование, трассировку и метрики. Включены reflection и `grpc.health.v1.Health/Check`; `/ready` по HTTP отдельно проверяет доступность БД.

Ошибки преобразуются в одном месте — [domainerror.go](internal/grpc/domainerror/domainerror.go):

| Ошибка | gRPC | HTTP |
|---|---|---|
| валидация | `INVALID_ARGUMENT` | `400` |
| `ErrTripNotFound` | `NOT_FOUND` | `404` |
| `ErrTripCompleted` | `FAILED_PRECONDITION` | `409` |
| `ErrDriverBusy` | `ALREADY_EXISTS` | `409` |
| прочие ошибки | `INTERNAL` | `500` |

Отмена контекста и истечение deadline дают `CANCELLED` и `DEADLINE_EXCEEDED` соответственно.

После запуска сервиса проверь reflection, health и данные существующей поездки:

```bash
grpcurl -plaintext localhost:9091 list
grpcurl -plaintext -d '{"service":"tripgo.trip.v1.TripService"}' \
  localhost:9091 grpc.health.v1.Health/Check
grpcurl -plaintext -d "{\"trip_id\":\"$TRIP_ID\"}" \
  localhost:9091 tripgo.trip.v1.TripService/GetTrip
curl -sS "localhost:8080/api/v1/trips/$TRIP_ID"
```

## Kafka: события, команды и DLQ

Форматы JSON описаны в [контрактах событий](contracts/events/README.md). Топики создаёт окружение курса, приложение использует готовые. Цена передаётся в целых рублях, время — RFC 3339 в UTC. Имена полей команды проверяются с учётом регистра, в том числе внутри координат. Неизвестные поля игнорируются. Например, `PRICE` не меняет значение `price`, а без обязательного `price` команда попадает в DLQ.

| Топик | Назначение | Ключ | Заголовки |
|---|---|---|---|
| `trip.events.v1` | исходящий `TripCompletedEvent` | `trip_id` | `event_type=trip.completed`, `event_id`, `content-type=application/json` |
| `trip.commands.v1` | входящий `CreateTripCommand`, группа `trip-service` | `driver_id` | `content-type=application/json`; при наличии — W3C TraceContext |
| `trip.commands.v1.dlq` | команды, которые не удалось обработать | исходный ключ | исходные заголовки и шесть заголовков `dlq.*` |

Ключ `driver_id` направляет команды одного водителя в одну партицию и сохраняет порядок их обработки. Ключ `trip_id` группирует события одной поездки.

### Публикация завершения

HTTP и gRPC завершают поездку через общий сценарий: сначала транзакция БД фиксирует `completed`, затем вызывается producer. Он отправляет JSON с `event_id`, `event_type`, `trip_id`, `user_id`, `driver_id`, `price`, `started_at`, `finished_at`, `occurred_at`. UUID `event_id` создаётся один раз на событие и совпадает в теле и заголовке. Producer ждёт подтверждения от всех синхронных реплик до истечения `BROKER_REQUEST_TIMEOUT` или более раннего срока запроса. Для записи HTTP-ответа обработчик оставляет 10% от `HTTP_WRITE_TIMEOUT`, максимум 100 мс.

**Где теряется событие:** между коммитом БД и подтверждённой публикацией нет общей транзакции. Если процесс остановится после коммита до отправки или брокер окажется недоступен и отправка завершится ошибкой, поездка останется завершённой, а событие может не попасть в Kafka. Ошибка пишется уровнем `Error`, увеличивает `tripgo.events.published{result="error"}` и не отменяет завершение: HTTP возвращает `200`, gRPC — успешный ответ. Автоматического восстановления события нет; transactional outbox в ЛР4 не реализован. При неоднозначном результате отправки возможна повторная доставка, поэтому получателям нужен `event_id` для дедупликации.

### Обработка команд

```text
Kafka → проверка JSON и ключа → транзакция inbox + создание поездки → commit offset
                            → повтор command_id: без новой поездки → commit offset
                            → ошибка: публикация исходного сообщения в DLQ → commit offset
```

Вставка `command_id` в `processed_commands` и создание поездки выполняются через `TxManager` в одной транзакции. При ошибке откатываются обе записи. Повтор уже обработанной команды считается успехом с результатом `duplicate`, новая поездка не создаётся. Новый `command_id` для занятого водителя считается конфликтом и попадает в DLQ.

Автокоммит выключен. Offset фиксируется вручную после успешной обработки, обнаружения дубликата или подтверждённой отправки в DLQ. Если сервис упадёт между коммитом БД и коммитом offset, Kafka доставит команду повторно, а inbox отсечёт дубликат: доставка — at-least-once, создание поездки идемпотентно по `command_id`.

Consumer приостанавливает чтение занятой партиции до завершения её пачки. Пока есть свободные воркеры, новые сообщения из других партиций обрабатываются независимо. Внутри партиции сохраняется порядок, одновременно обрабатывается не более `CONSUMER_WORKERS` партиций. Любая ошибка разбора или выполнения команды, включая временную ошибку БД, ведёт в DLQ без повторного выполнения бизнес-операции. Это упрощение ЛР4: исправлять и повторно отправлять такие команды нужно отдельно.

В DLQ сохраняются исходные ключ, тело и заголовки, добавляются:

| Заголовок | Содержимое |
|---|---|
| `dlq.reason` | `invalid_command` при ошибке разбора/структуры/ключа, `processing_failed` при ошибке сценария |
| `dlq.error` | текст ошибки |
| `dlq.original_topic` | исходный топик |
| `dlq.original_partition` | исходная партиция |
| `dlq.original_offset` | исходный offset |
| `dlq.occurred_at` | время формирования DLQ-сообщения в UTC |

Маршрутизация в DLQ логируется уровнем `Error`. Если сама публикация в DLQ не удалась, offset не фиксируется: consumer возвращается к сообщению, повторяя доставку в DLQ. Пока процесс жив, решение об ошибке сохраняется, бизнес-сценарий повторно не запускается. При недоступности брокера HTTP продолжает работать, consumer переподключается после восстановления связи.

### Ручная проверка

В Redpanda Console из `tripgoctl connect` опубликуй в `trip.commands.v1` сообщение с ключом `8860b315-ec86-42eb-a17c-7c163d721ff5`, заголовком `content-type=application/json` и телом ниже. Для нового прогона используй новые UUID команды и свободного водителя; `issued_at` замени текущим временем UTC.

```json
{
  "command_id": "3a7c1e55-2f90-4b6d-9a11-6d4e0f2b8c73",
  "user_id": "5cb72c04-7650-45c9-a79b-bcdba0631e0c",
  "driver_id": "8860b315-ec86-42eb-a17c-7c163d721ff5",
  "start_point": {"latitude": 59.9398, "longitude": 30.3146},
  "end_point": {"latitude": 59.9290, "longitude": 30.3626},
  "price": 1450,
  "issued_at": "2026-12-09T12:00:00Z"
}
```

1. Найди `trip_id` в `processed_commands` по `command_id` и получи поездку через HTTP и gRPC. Данные должны совпадать.
2. Отправь ту же команду с тем же ключом ещё раз: поездка останется одна, увеличится счётчик `duplicate`.
3. Отправь тело `{` с любым ключом: оно должно появиться в `trip.commands.v1.dlq` с заполненными заголовками. Следующая валидная команда должна обработаться.
4. Заверши созданную поездку и найди событие с её `trip_id` в `trip.events.v1`.

Для `rpk` загрузи адрес брокера из `.env` в текущий shell; Makefile экспортирует его только своим командам:

```bash
set -a
. ./.env
set +a
curl -sS -X POST "localhost:8080/api/v1/trips/$TRIP_ID/finish"
rpk topic consume trip.events.v1 --num 1 --brokers "$BROKER_BROKERS"
rpk topic consume trip.commands.v1.dlq --num 1 --brokers "$BROKER_BROKERS"
rpk group describe "$CONSUMER_GROUP" --brokers "$BROKER_BROKERS"
```

Команды consume показывают сообщение из топика; нужное событие выбирай по ключу поездки. После обработки лаг группы должен уходить в ноль.

## Опрос устаревших поездок

```text
тикер → сканер → приоритетная очередь → фиксированные воркеры → Push Service
POST positions → COMMIT → отмена ожидающей задачи
```

На каждом тике сканер читает из PostgreSQL активные поездки порциями по `POSITION_SCAN_BATCH_SIZE` строк. Порог устаревания вычисляется в SQL. Порядок задаёт пара `(COALESCE(last_position_at, started_at), id)`. Следующая порция начинается строго после последней пары из предыдущей. Благодаря `id` поездки с одинаковым временем не теряются на границе порций. [План запроса второй порции на 20 000 поездках](reports/positions/stale-trips-explain.txt) показывает `Index Scan` по частичному индексу `trips_active_last_position_idx`.

Воркеры выбирают из всей очереди поездку с самым ранним временем активности независимо от тика. При равном времени первой обрабатывается задача, которая попала в очередь раньше. Две кучи хранят ссылки на одни и те же задачи. Одна даёт доступ к самой старой поездке, другая — к самой свежей. Постановка, извлечение и отмена занимают `O(log n)`. В пустой очереди воркеры ждут сигнала через `sync.Cond`.

| Результат постановки | Поведение |
|---|---|
| `queued` | задача поставлена |
| `duplicate` | поездка уже ожидает обработки или обрабатывается |
| `dropped` | поездка отброшена или вытеснена, её ID записан в лог уровня Warn |

При заполнении очереди более старая поездка вытесняет самую свежую из ожидающих. Сканер учитывает новую задачу как `queued`, а вытесненную как `dropped`. Если приоритет новой задачи ниже или равен минимальному, отбрасывается она сама. Первый `dropped` завершает обход. На следующем тике сканер снова начинает с первой порции. Гистограмма `tripgo.stale_checks.rows_read` учитывает все строки, полученные за тик, включая непросмотренный остаток последней порции.

Обе кучи и реестр задач защищены общим мьютексом. После коммита координаты ожидающая задача сразу удаляется из очереди и освобождает место. Уже начатая отправка завершается по своему контексту. Если при отправке возникает паника, воркер записывает ошибку со стеком, освобождает задачу и продолжает работу.

Гейтвей отправляет `REQUEST_POSITION`: получатель — водитель, в данных — `trip_id`. По умолчанию `PUSH_TRANSPORT=grpc`: соединение создаётся один раз при старте и переиспользуется, каждый вызов получает deadline `PUSH_REQUEST_TIMEOUT`. Коды `UNAVAILABLE`, `DEADLINE_EXCEEDED`, `RESOURCE_EXHAUSTED` различаются в логах и метриках. Интерфейс гейтвея, бизнес-сценарии и пул воркеров при смене транспорта сохранены.

Для прежней HTTP-реализации задай `PUSH_TRANSPORT=http` и `PUSH_HTTP_URL`; она использует собственный клиент с таймаутами, ожидает `202` и закрывает тело ответа. В режиме gRPC нужен `PUSH_GRPC_ADDR`. Ошибка любого транспорта не останавливает воркер, автоматических повторов push в ЛР4 нет.

Время отправки не хранится: если координата не пришла, поездку снова обнаружит следующий обход. Дедупликация действует в пределах процесса.

По SIGINT/SIGTERM HTTP- и gRPC-серверы прекращают принимать новые запросы и дожидаются завершения текущих. gRPC использует `GracefulStop`. После остановки обоих серверов consumer прекращает чтение и дорабатывает текущие сообщения. Затем останавливается сканер, воркеры дорабатывают очередь, закрываются клиенты и БД, отправляется телеметрия. Бюджет `SHUTDOWN_TIMEOUT` общий. По его истечении операции отменяются, gRPC принудительно останавливается; остаток очереди отбрасывается, поездки остаются в БД для следующего запуска.

## Конфигурация

Обязательные переменные задаются в `.env`:

| Переменная | Пример |
|---|---|
| `HTTP_ADDR` | `:8080` |
| `GRPC_ADDR` | `:9091` |
| `LOG_LEVEL` | `info` |
| `SHUTDOWN_TIMEOUT` | `10s` |
| `DATABASE_URL` | адрес из tripgoctl |
| `DATABASE_MAX_CONNS`, `DATABASE_MIN_CONNS` | `10`, `2` |
| `DATABASE_MAX_CONN_LIFETIME` | `30m` |
| `DATABASE_CONNECT_TIMEOUT`, `DATABASE_QUERY_TIMEOUT` | `5s`, `3s` |
| `OTEL_SERVICE_NAME` | `trip-service` |
| `PUSH_GRPC_ADDR` | адрес из tripgoctl при `PUSH_TRANSPORT=grpc` |
| `PUSH_HTTP_URL` | адрес из tripgoctl при `PUSH_TRANSPORT=http` |
| `BROKER_BROKERS` | адреса `host:port` через запятую из tripgoctl |

Параметры ЛР3 со значениями по умолчанию:

| Переменная | Значение | Назначение |
|---|---|---|
| `POSITION_CHECK_INTERVAL` | `30s` | период обхода |
| `POSITION_STALE_AFTER` | `60s` | порог устаревания |
| `POSITION_SCAN_BATCH_SIZE` | `100` | максимальное число поездок в одной порции, должно быть положительным |
| `POSITION_WORKERS` | `4` | число воркеров |
| `POSITION_QUEUE_SIZE` | `100` | число мест для ожидающих задач |
| `PUSH_REQUEST_TIMEOUT` | `1s` | таймаут отправки |

Параметры ЛР4 со значениями по умолчанию:

| Переменная | Значение | Назначение |
|---|---|---|
| `PUSH_TRANSPORT` | `grpc` | транспорт Push Service: `grpc` или `http` |
| `BROKER_REQUEST_TIMEOUT` | `3s` | таймаут отправки и операций с брокером, минимум `1s` |
| `BROKER_DIAL_ADDRESS_MAP` | пусто | подмена адресов при подключении: `исходный_host:port=доступный_host:port`, несколько пар через запятую |
| `TRIP_EVENTS_TOPIC` | `trip.events.v1` | события завершения |
| `TRIP_COMMANDS_TOPIC` | `trip.commands.v1` | команды создания |
| `TRIP_COMMANDS_DLQ_TOPIC` | `trip.commands.v1.dlq` | необработанные команды |
| `CONSUMER_GROUP` | `trip-service` | группа consumer |
| `CONSUMER_WORKERS` | `4` | максимум одновременно обрабатываемых партиций |
| `CONSUMER_BATCH_SIZE` | `100` | максимум сообщений за один poll |
| `CONSUMER_LAG_INTERVAL` | `15s` | период измерения лага |
| `COMMAND_REQUEST_TIMEOUT` | `10s` | таймаут выполнения команды |

HTTP-таймауты по умолчанию: `HTTP_READ_TIMEOUT=10s`, `HTTP_READ_HEADER_TIMEOUT=5s`, `HTTP_WRITE_TIMEOUT=30s`, `HTTP_IDLE_TIMEOUT=60s`. Неположительные размеры и таймауты, некорректные адреса брокеров и совпадающие имена топиков отклоняются при старте. Переменные ЛР5 из `.env.example` в ЛР4 ещё не используются.

OpenTelemetry использует стандартные `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_PROTOCOL`, `OTEL_RESOURCE_ATTRIBUTES`, `OTEL_TRACES_SAMPLER`. Версия ресурса по умолчанию — `dev`, идентификатор экземпляра — UUID; оба переопределяются через `OTEL_RESOURCE_ATTRIBUTES`. Пример переменных — [.env.example](.env.example).

## Наблюдаемость и нагрузка

Трейсы и метрики отправляются через OTLP/HTTP. Спан воркера связан с проверкой через span link. W3C TraceContext передаётся в HTTP-заголовках, gRPC metadata и Kafka headers: producer создаёт спан `publish`, consumer извлекает контекст и продолжает его спаном `consume`. Логи — JSON в stdout с `service`, `trace_id` и `span_id`.

Метрики ЛР3: `tripgo.positions.saved`, `tripgo.stale_checks{result}`, `tripgo.stale_checks.rows_read`, `tripgo.position_requests.queue.size`, `tripgo.position_requests.workers.active`, `tripgo.position_requests{result}`, `tripgo.position_requests.duration`. Gauge читаются из текущего состояния пула, длительность измеряется в секундах.

Метрики ЛР4:

| Метрика | Атрибуты и смысл |
|---|---|
| `rpc.server.duration` | `rpc.method`, `rpc.grpc.status_code`: длительность входящих RPC |
| `rpc.client.duration` | `rpc.method`, `rpc.grpc.status_code`: длительность push RPC |
| `messaging.publish.duration` | `messaging.destination.name` — длительность каждой попытки публикации события или отправки в DLQ по фактическому топику |
| `tripgo.events.published` | `event_type=trip.completed`, `result=ok\|error` |
| `tripgo.commands.consumed` | `result=ok\|duplicate\|dlq` |
| `tripgo.consumer.lag` | сумма лага партиций топика команд для текущей группы |

Длительности указаны в секундах, gRPC-код — числом (`0` — OK, `4` — DEADLINE_EXCEEDED, `8` — RESOURCE_EXHAUSTED, `14` — UNAVAILABLE). В Prometheus точки заменяются подчёркиваниями, счётчики получают `_total`, гистограммы — `_bucket`, `_sum`, `_count`. Например: `tripgo_commands_consumed_total{result="duplicate"}` и `rpc_client_duration_seconds_count{rpc_grpc_status_code="14"}`.

Импортируй [дашборд](deploy/grafana/positions.json) в Grafana с источником `prometheus`. В окружении курса экземпляр приложения выбирается по метке `exported_instance`.

```bash
PUSH_TRANSPORT=http make test-position-pool-load
```

Нагрузочный сценарий ЛР3 запускается с HTTP-гейтвеем. Скрипт создаёт отдельную схему и процесс: 200 поездок, очередь 10, четыре воркера, задержка пушей 5 с и таймаут 1 с. Проверяет переполнение, доступность HTTP и возвращение пула к нулю после разгрузки. Затем удаляет схему и сбрасывает задержку заглушки. Запускай отдельно от работающего сервиса и остальных тестов той же заглушки.

Результаты: [JSON](reports/positions/worker-pool-load.json), [отчёт](reports/positions/worker-pool-load.txt), [график нагрузки](reports/positions/worker-pool-load.png). Скрипт обновляет JSON; изображение фиксирует сохранённый прогон.

## Архитектура и проверки

`domain` содержит правила, `usecase` — сценарии, `repository` — SQL, `http` и `grpc` — транспорты. Сканер и пул находятся в `internal/worker/positions`, push-гейтвеи — в `internal/gateway/push`, публикация событий — в `internal/gateway/events`, обработчик команд — в `internal/consumer/tripcommands`, клиенты Kafka — в `internal/infra/kafka`. Зависимости собираются в `internal/container`. Интерфейсы объявляет потребитель, правила слоёв проверяет depguard.

`make generate` обновляет OpenAPI, protobuf сервиса поездок и Push Service, а также моки. Go-плагины берутся из `go.mod`, внешний `protoc` должен находиться в PATH. Результат генерации хранится в `internal/generated` и коммитится.

```bash
make generate
make build
make lint
GOFLAGS=-count=2 make test
make test-integration
make cover
```

Тесты проверяют атомарность, старые точки, сортировку, SQL-выборку, дедупликацию, отмену, переполнение, фиксированный параллелизм и остановку. В ЛР4 добавлены проверки пяти gRPC-методов и кодов ошибок, конвертации protobuf, push по gRPC, тела и заголовков событий, транзакционного inbox, DLQ и восстановления consumer после разрыва соединения. Используются `-race`, `goleak`, моки и управляемый тикер. Интеграционные тесты включаются тегом `integration`; им нужны PostgreSQL, Push Service и Kafka из окружения ЛР4. `make test-integration` экспортирует настройки из `.env`.

Итоговый прогон ЛР4 включал `make generate`, `make lint`, `make test`, интеграционные тесты с `-race -count=2`, сборку и запуск Docker, миграции up → down → up в отдельной схеме и остановку/возврат реального брокера. Сервис продолжал отвечать по HTTP, завершение сохранялось при ошибке публикации, а consumer восстанавливался без перезапуска приложения. Результаты и образец DLQ-сообщения с заголовками сохранены в [JSON-отчёте](reports/lab4/verification.json). К PR нужно приложить скриншот сообщения из Redpanda Console с видимыми заголовками `dlq.*`.

## Docker

```bash
make docker-build
make migrate
make docker-run
```

Образ `trip-service:lab4` запускается от nonroot в сети `kind`. Наружу публикуются HTTP `8080` и gRPC `9091`. Через узел `tripgo-local-control-plane` используются NodePort окружения ЛР4:

| Компонент | NodePort |
|---|---|
| Kafka | `30402` |
| PostgreSQL | `30403` |
| OTLP/HTTP | `30406` |
| Push HTTP | `30408` |
| Push gRPC | `30409` |

Адреса переопределяются через `DOCKER_DATABASE_URL`, `DOCKER_PUSH_HTTP_URL`, `DOCKER_PUSH_GRPC_ADDR`, `DOCKER_OTLP_ENDPOINT`, `DOCKER_BROKER_BROKERS`. Внешние порты — через `DOCKER_HTTP_PORT` и `DOCKER_GRPC_PORT`, сеть и узел — через `DOCKER_NETWORK` и `DOCKER_NODE`.

Kafka возвращает клиенту advertised address, который в локальном окружении указывает на адрес хоста из `.env`. Для контейнера этот адрес может быть недоступен. `make docker-run` задаёт начальный адрес брокера через NodePort и автоматически подменяет advertised address с помощью `BROKER_DIAL_ADDRESS_MAP`. Подмену можно переопределить через `DOCKER_BROKER_DIAL_ADDRESS_MAP`; для нескольких брокеров перечисли все пары адресов через запятую.
