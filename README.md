# TripGo

TripGo управляет поездками и хранит их маршруты. Сервис принимает запросы по HTTP и gRPC, запрашивает координаты через Push Service и обменивается событиями и командами через Kafka.

## Требования

- Go 1.27.1
- `tripgoctl`
- `protoc` для `make generate`
- `golangci-lint` v2
- Docker для контейнерного запуска

## Локальный запуск

```bash
tripgoctl cluster start
tripgoctl environment start
tripgoctl connect
make migrate
make run
```

`cluster start` выполняется один раз. Окружение ЛР4 включает PostgreSQL, телеметрию, Push Service, Redpanda и Redpanda Console. `environment start` создаёт топики и записывает адреса компонентов в `.env`. Добавьте недостающие поля из примера, сохранив сгенерированные адреса. [.env.example](.env.example)

Makefile загружает `.env` для всех целей. Примените миграции до запуска сервиса. При старте сервис проверяет доступность PostgreSQL.

## Переменные окружения

Переменные ниже обязательны. Длительности задаются в формате Go и должны быть положительными. Параметры `POSITION_*` и `PUSH_*` описаны в разделе опроса. [.env.example](.env.example)

| Переменная | Назначение |
|---|---|
| `HTTP_ADDR` | Адрес HTTP-сервера |
| `GRPC_ADDR` | Адрес gRPC-сервера, по умолчанию `:9091` |
| `LOG_LEVEL` | Уровень JSON-логов: `debug`, `info`, `warn`, `error` |
| `SHUTDOWN_TIMEOUT` | Таймаут остановки компонентов |
| `DATABASE_URL` | Подключение к PostgreSQL из `.env` |
| `DATABASE_MAX_CONNS` | Максимальное число соединений пула |
| `DATABASE_MIN_CONNS` | Минимальное число соединений пула |
| `DATABASE_MAX_CONN_LIFETIME` | Максимальное время жизни соединения |
| `DATABASE_CONNECT_TIMEOUT` | Таймаут подключения и стартовой проверки БД |
| `DATABASE_QUERY_TIMEOUT` | Таймаут запросов к БД |
| `HTTP_READ_TIMEOUT` | Таймаут чтения запроса |
| `HTTP_READ_HEADER_TIMEOUT` | Таймаут чтения заголовков |
| `HTTP_WRITE_TIMEOUT` | Таймаут записи ответа |
| `HTTP_IDLE_TIMEOUT` | Таймаут неактивного соединения |
| `IDEMPOTENCY_TTL` | Срок действия ключа идемпотентности |
| `IDEMPOTENCY_CLEANUP_INTERVAL` | Период очистки просроченных ключей |
| `OTEL_SERVICE_NAME` | Имя сервиса |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Адрес OTel Collector из `.env` |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | Протокол экспорта: `http/protobuf` |
| `OTEL_RESOURCE_ATTRIBUTES` | Атрибуты ресурса, включая namespace и окружение |
| `OTEL_TRACES_SAMPLER` | `parentbased_always_on`, `always_on` или `always_off` |
| `PUSH_GRPC_ADDR` | Адрес Push Service для gRPC из `.env`. При отсутствии используется `PUSH_HTTP_URL` |
| `BROKER_BROKERS` | Адреса брокеров Kafka через запятую |
| `TRIP_EVENTS_TOPIC` | Топик событий, по умолчанию `trip.events.v1` |
| `TRIP_COMMANDS_TOPIC` | Топик команд, по умолчанию `trip.commands.v1` |
| `TRIP_COMMANDS_DLQ_TOPIC` | Топик необработанных команд, по умолчанию `trip.commands.v1.dlq` |
| `CONSUMER_GROUP` | Группа потребителя команд, по умолчанию `trip-service` |

## gRPC API

Сервис `tripgo.trip.v1.TripService` использует те же сценарии, что HTTP. Доступны health check и reflection.

| RPC | Результат |
|---|---|
| `CreateTrip` | Созданная поездка |
| `GetTrip` | Поездка по ID |
| `FinishTrip` | Завершённая поездка |
| `AddPosition` | Сохранённая координата |
| `ListPositions` | Маршрут по возрастанию `recorded_at, id`. Границы `from` и `to` включены, нулевой `limit` возвращает все подходящие точки |
| `WatchTripPositions` | Поток новых сохранённых координат. Буфер у каждого подписчика ограничен 16 координатами, переполнение завершает его поток с `RESOURCE_EXHAUSTED` |

| Ошибка | Код gRPC |
|---|---|
| Ошибка валидации | `INVALID_ARGUMENT` |
| Поездка не найдена | `NOT_FOUND` |
| Поездка уже завершена | `FAILED_PRECONDITION` |
| Водитель занят | `ALREADY_EXISTS` |
| Внутренняя ошибка | `INTERNAL` |

```bash
grpcurl -plaintext localhost:9091 list
grpcurl -plaintext -d "{\"trip_id\":\"$TRIP_ID\"}" localhost:9091 tripgo.trip.v1.TripService/GetTrip
```

Для опроса координат воркеры используют одно gRPC-соединение с Push Service. `PUSH_REQUEST_TIMEOUT` ограничивает каждый вызов. Коды `UNAVAILABLE`, `DEADLINE_EXCEEDED` и `RESOURCE_EXHAUSTED` видны в логах воркера и метрике `rpc.client.duration`.

## Kafka

| Топик | Ключ | Содержимое |
|---|---|---|
| `trip.events.v1` | `trip_id` | JSON-событие `trip.completed` с заголовками `event_type`, `event_id`, `content-type` и контекстом трассировки |
| `trip.commands.v1` | `driver_id` | JSON-команда создания поездки с UUID `command_id` |
| `trip.commands.v1.dlq` | Исходный ключ | Исходные байты команды, исходные заголовки и поля `dlq.reason`, `dlq.error`, `dlq.original_topic`, `dlq.original_partition`, `dlq.original_offset`, `dlq.occurred_at` |

Consumer группы `trip-service` обрабатывает команды по порядку внутри партиции и параллельно между партициями. Поездка, начальный статус и запись `processed_commands` сохраняются одной транзакцией. Повторный `command_id` даёт `duplicate` и подтверждается без создания второй поездки. Невалидная команда, ошибка БД или новый `command_id` для занятого водителя идут в DLQ.

Оффсет продвигается после коммита БД, определения дубля или подтверждения записи в DLQ. Если DLQ временно недоступна, потребитель возвращается к неподтверждённому оффсету. Повторная доставка после сбоя между записью и коммитом оффсета возможна и для DLQ.

`trip.completed` публикуется после коммита PostgreSQL. При сбое в этом окне поездка остаётся завершённой, клиент получает успешный ответ, а событие может потеряться. Ошибка записывается в лог и учитывается в `tripgo.events.published`. При недоступном брокере HTTP и gRPC остаются доступны. После возврата брокера потребитель продолжает работу.

Для проверки опубликуйте в Redpanda Console валидную команду из [контракта](contracts/events/README.md), повторите её с тем же `command_id` и отправьте битый JSON в ту же партицию. Проверьте записи в DLQ, результат следующей валидной команды и лаг группы через `rpk group describe trip-service`. `make test-integration` использует PostgreSQL и Redpanda из `.env`.

ЛР4 добавляет `rpc.server.duration`, `rpc.client.duration`, `messaging.publish.duration`, `tripgo.events.published`, `tripgo.commands.consumed` и `tripgo.consumer.lag`. Трейсы gRPC и Kafka связываются через W3C TraceContext в метаданных или заголовках сообщения.

## HTTP API

| Метод и путь | Результат |
|---|---|
| `POST /api/v1/trips` | Создание поездки: `201` и `Location` |
| `GET /api/v1/trips/{tripId}` | Получение поездки: `200` |
| `POST /api/v1/trips/{tripId}/finish` | Завершение поездки: `200` |
| `POST /api/v1/trips/{tripId}/positions` | Сохранение координаты в активной поездке: `201` |
| `GET /api/v1/trips/{tripId}/positions` | Маршрут по `recorded_at` и `id`: `200` |
| `GET /health` | `200`, без обращения к БД |
| `GET /ready` | Проверка БД: `200` или `503` |

Ошибки поездок возвращаются как `application/problem+json`: `invalid_request` (`400`), `trip_not_found` (`404`), `driver_busy`, `trip_completed`, `idempotency_conflict` (`409`), `internal_error` (`500`). Полный контракт - в [OpenAPI](contracts/openapi/trip-service.openapi.yaml).

Пример создания при `HTTP_ADDR=:8080`:

```bash
curl -i -X POST http://localhost:8080/api/v1/trips \
  -H 'Content-Type: application/json' \
  -d '{"user_id":"5cb72c04-7650-45c9-a79b-bcdba0631e0c","driver_id":"8860b315-ec86-42eb-a17c-7c163d721ff5","start_point":{"latitude":59.9398,"longitude":30.3146},"end_point":{"latitude":59.9290,"longitude":30.3626},"price":1450}'
```

Для идемпотентности передайте `Idempotency-Key` со значением UUID: первый запрос вернёт `201`, повтор с тем же телом - `200` и ту же поездку, с другим телом - `409 idempotency_conflict`.

Для сохранения координаты задайте `TRIP_ID` после создания поездки и передайте время фиксации точки в `recorded_at`.

```bash
curl -fsS -X POST "http://localhost:8080/api/v1/trips/$TRIP_ID/positions" \
  -H 'Content-Type: application/json' \
  -d "{\"coordinates\":{\"latitude\":59.93,\"longitude\":30.33},\"recorded_at\":\"$(date -u +%FT%TZ)\"}"
curl -fsS "http://localhost:8080/api/v1/trips/$TRIP_ID/positions"
```

У поездки без точек маршрут выглядит как `{"positions":[]}`. Маршрут остаётся доступен после завершения. Автоматический опрос использует наибольшее сохранённое `recorded_at`, поэтому запоздавшие точки достраивают маршрут и сохраняют время свежести. `POST` возвращает `400 invalid_request` для времени более чем на минуту в будущем и `409 trip_completed` для завершённой поездки.

## Проверки и генерация

```bash
go build ./...
make lint
make test
make test-integration
make generate
```

`make test` запускает unit-тесты с `-race -count=2` и печатает покрытие. Интеграционные тесты требуют PostgreSQL из `.env` с применёнными миграциями и сами очищают свои данные.
`make generate` обновляет OpenAPI-код и моки gomock; версии генераторов закреплены в `go.mod`, отдельная установка не нужна.
Тесты фоновых компонентов используют управляемый тикер и проверяют утечки горутин через `goleak`.

## Архитектура

```text
HTTP → usecase → domain
         └─ интерфейсы ← repository / transaction / telemetry
container создаёт и связывает реализации; main управляет запуском.
```

- `domain/trip` - бизнес-правила и ошибки.
- `usecase/trip/*` — операции с поездками и маршрутом.
- `http/*` - обработчики и валидация запросов.
- `repository/trip` - SQL-запросы.
- `infra/*` - подключение к БД, транзакции и телеметрия.
- `worker/*` — опрос устаревших поездок и очистка ключей идемпотентности.
- `gateway/push` — HTTP-клиент Push Service.

Интерфейсы объявлены в `contract.go` тех пакетов, которые их используют. Например, usecase описывает только нужные ему методы репозитория. Все зависимости создаются в `internal/container`, правила импортов проверяет `depguard`.

`http/domainerror` переводит доменные ошибки в HTTP-ответы. При внутренней ошибке клиент получает `500 internal_error` без подробностей.

## Принятые решения

- **Транзакции:** `Do` передаёт транзакцию через контекст. Поездка, история и ключ идемпотентности записываются атомарно; ошибка или panic вызывают rollback. Используется `READ COMMITTED`: операциям не нужен неизменный снимок данных.
- **Конкурентность:** частичный уникальный индекс запрещает две активные поездки одного водителя; условный `UPDATE` защищает от повторного завершения.
- **Идемпотентность:** UUID ключа, SHA-256 тела и ссылка на поездку хранятся в БД. Просроченные ключи очищает фоновый worker.

## Опрос устаревших поездок

```text
PostgreSQL → сканер батчей → приоритетная очередь → воркеры → Push Service
                                    ↑
                       отмена после commit координаты
```

Сканер читает поездки батчами. В первом запросе PostgreSQL фиксирует порог свежести на весь тик. В выборку попадают активные поездки, у которых `COALESCE(last_position_at, started_at)` старше этого порога. Следующий запрос продолжает чтение после пары `(время свежести, id)` последней строки. Частичный индекс поддерживает фильтрацию и этот порядок. Тики обрабатываются последовательно.

| Переменная | По умолчанию | Назначение |
| --- | --- | --- |
| `POSITION_CHECK_INTERVAL` | `30s` | Период SQL-проверки и повторной постановки |
| `POSITION_STALE_AFTER` | `60s` | Порог устаревания координаты |
| `POSITION_WORKERS` | `4` | Число воркеров |
| `POSITION_QUEUE_SIZE` | `100` | Ёмкость очереди задач |
| `POSITION_SCAN_BATCH_SIZE` | `100` | Максимум строк в одном запросе сканера |
| `PUSH_HTTP_URL` | Из `.env` | Обязательный базовый URL Push Service |
| `PUSH_REQUEST_TIMEOUT` | `1s` | Таймаут одной попытки |
| `PUSH_ADMIN_URL` | Из `tripgoctl connect` | Базовый адрес админки для тестов задержки |

Воркеры забирают самые старые задачи среди ожидающих. Постановка неблокирующая. Если поездка уже ожидает или обрабатывается, результат `duplicate`. Когда очередь полна, более старая задача вытесняет самую свежую. При равном или более свежем времени сбрасывается входящая задача. Сканер записывает `dropped` и `Warn` для сброшенной поездки и завершает тик после первого сброса. Следующий тик снова читает с начала. Каждый воркер делает одну попытку отправки для взятой задачи.

После commit координаты ожидающая задача удаляется и сразу освобождает место в очереди. Уже начатый вызов завершается в пределах таймаута. Опрос восстанавливается из PostgreSQL после рестарта.

При `SIGINT` или `SIGTERM` сервис завершает HTTP-запросы, останавливает сканер и даёт воркерам разобрать очередь. Затем закрывает исходящие HTTP-соединения, телеметрию и пул БД в пределах общего `SHUTDOWN_TIMEOUT`. При исчерпании времени оставшиеся операции прерываются.

Для проверки оставьте активную поездку без координат до первого тика после порога и проверьте `REQUEST_POSITION` командой `tripgoctl environment logs push-service`. Если отправлять точки каждые пять секунд, поездка остаётся свежей. Для проверки под нагрузкой уменьшите `POSITION_QUEUE_SIZE` до `10`, создайте 200 устаревших активных поездок и проверьте `dropped` и доступность `/ready`. Задержку заглушки можно задать через `/admin/behaviour` со значением `{"latency_ms":5000}`. После проверки сбросьте `latency_ms` в `0`.

## Observability

Трейсы и метрики уходят по OTLP в Collector, далее - в Jaeger и Prometheus/Grafana. Ссылки и данные для входа печатает `tripgoctl connect`.

Middleware: `Recover → Tracing → Logging → Metrics → router`. JSON-логи в stdout содержат `trace_id` и `span_id`; HTTP span включает дочерние DB spans. В route используется шаблон без UUID. Счётчики поездок увеличиваются после успешной транзакции, число активных поездок измеряется по БД. Недоступность коллектора не останавливает API.

Метрики опроса показывают результаты постановки (`tripgo.stale_checks`), распределение числа прочитанных строк за тик (`tripgo.stale_checks.rows_read`), глубину очереди (`tripgo.position_requests.queue.size`), занятость воркеров (`tripgo.position_requests.workers.active`), результат и длительность исходящих вызовов (`tripgo.position_requests` и `tripgo.position_requests.duration`) и число сохранённых координат (`tripgo.positions.saved`). В Jaeger спан `positions.request` связан со спаном `positions.scan` через span link и содержит клиентский спан `push.request_position`.

Материалы проверки ЛР3. [Метрики пула под нагрузкой](reports/lab3-grafana-pool.png) · [EXPLAIN запроса с курсором на 5000 поездках](reports/lab3-explain.md)

Скриншоты ЛР2. [Трейс в Jaeger](reports/jaeger-trace.png) · [Метрики в Grafana](reports/grafana-metrics.png)

## Docker

После подготовки окружения в Linux:

```bash
docker build -f deploy/Dockerfile -t tripgo-lab3:latest .
docker run --rm --network host --env-file .env tripgo-lab3:latest
```

Образ использует `distroless` и непривилегированного пользователя. Сеть хоста даёт доступ к компонентам из `.env`. Готовность сервиса проверяется через `/ready`.
