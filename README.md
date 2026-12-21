# Trip Service

Создание, получение и завершение поездок, запись маршрута и запрос координат через Push Service. Go 1.26.1+, Gin, gRPC, PostgreSQL, Redpanda и OpenTelemetry.

## Запуск

Для запуска нужен `tripgoctl`. Для генерации protobuf установите `protoc` с системным пакетом protobuf.

```bash
tripgoctl cluster start
tripgoctl environment start
tripgoctl connect
make migrate
make run
```

`tripgoctl environment start` готовит `.env`, а `tripgoctl connect` печатает адреса зависимостей, ссылку на Redpanda Console и команды `rpk`. Makefile сначала читает `.env.example`, затем `.env`.

## API

| Метод | Путь | Назначение |
|---|---|---|
| POST | `/api/v1/trips` | Создать поездку |
| GET | `/api/v1/trips/{tripId}` | Получить поездку |
| POST | `/api/v1/trips/{tripId}/finish` | Завершить поездку |
| POST | `/api/v1/trips/{tripId}/positions` | Сохранить координату активной поездки |
| GET | `/api/v1/trips/{tripId}/positions` | Получить маршрут поездки |
| GET | `/health` | Проверить процесс |
| GET | `/ready` | Проверить PostgreSQL |

Ошибки — `application/problem+json`. Контракт: [OpenAPI](contracts/openapi/trip-service.openapi.yaml).

`Idempotency-Key` — UUID, срок хранения 24 часа. Первый запрос возвращает 201, повтор с тем же телом — ту же поездку и 200, другое тело — 409.

## gRPC

Сервис `tripgo.trip.v1.TripService` слушает `GRPC_ADDR` (по умолчанию `:9091`). Доступны health check и reflection. [Proto-контракт](contracts/proto/trip/v1/trip_service.proto).

| Метод | Назначение |
|---|---|
| `CreateTrip` | Создать поездку |
| `GetTrip` | Получить поездку |
| `FinishTrip` | Завершить поездку |
| `AddPosition` | Сохранить координату активной поездки |
| `ListPositions` | Получить маршрут. `from` и `to` включительны, `limit=0` возвращает все точки в диапазоне |
| `WatchTripPositions` | Получать новые координаты активной поездки |

| Ошибка | gRPC | HTTP |
|---|---|---|
| Валидация | `INVALID_ARGUMENT` | 400 |
| `ErrTripNotFound` | `NOT_FOUND` | 404 |
| `ErrTripCompleted` | `FAILED_PRECONDITION` | 409 |
| `ErrDriverBusy` | `ALREADY_EXISTS` | 409 |
| Прочее | `INTERNAL` | 500 |

`WatchTripPositions` передаёт новые точки после коммита из обоих транспортов. История доступна через `ListPositions`. У каждого подписчика буфер на 32 точки. При переполнении поток завершается с `RESOURCE_EXHAUSTED`. Завершение поездки и остановка сервиса закрывают поток. Подписки живут в процессе, который принимает изменение поездки.

```bash
grpcurl -plaintext localhost:9091 list
grpcurl -plaintext -d "{\"trip_id\":\"$TRIP_ID\"}" localhost:9091 tripgo.trip.v1.TripService/GetTrip
grpcurl -plaintext -d "{\"trip_id\":\"$TRIP_ID\"}" localhost:9091 tripgo.trip.v1.TripService/WatchTripPositions
```

## Архитектура

```text
handlers/v1/trip ─┐
grpc/trip ────────┼→ service/trip → domain/models
consumer ─────────┘       ↑
                 repositories/postgres
```

- У каждого действия свой пакет и `contract.go`. Нужные интерфейсы объявляет потребитель: сервис — для репозиториев и транзакций, хендлер — для сервиса.
- `domain/models` содержит модель, `Trip.Finish` и цепочку валидации. `domainerrors` содержит обычные Go-ошибки и `ValidationError`; HTTP и pgx в домене отсутствуют.
- Репозитории возвращают исходные ошибки. Сервисы распознают ошибки БД через переданный классификатор и добавляют контекст внутренних операций через `%w`.
- `handlers/v1/domainerror` переводит доменные ошибки в Problem. Хендлеры передают ошибки в обёртку и `httpres.HandleDomainError`.
- `container.New` создаёт пул, репозитории, сервисы, хендлеры и серверы. `main` читает конфигурацию и управляет запуском и остановкой.
- `infra` содержит PostgreSQL, transaction manager, сервер и телеметрию.
- Транзакция хранится в контексте; вложенный `Do` её переиспользует. Создание пишет поездку и историю атомарно. Завершение блокирует строку через `SELECT FOR UPDATE`, вызывает `Trip.Finish` и пишет историю. Уникальный индекс запрещает две активные поездки водителя.

Сохранены названия `service` вместо `usecase`, `domain/models` и отдельный `domainerrors`: правила зависимостей те же, раскладку проверяет depguard.

## Опрос устаревших поездок

```text
PostgreSQL → сканер → приоритетная очередь → воркеры → Push Service
                          ↑
              сохранение координаты
```

Сканер ищет активные поездки по `COALESCE(last_position_at, started_at)`. Он читает их батчами от самых давно молчащих, продолжая по паре «время, ID». Поездка остаётся в наборе дедупликации до конца обработки.

Если очередь заполнена, более старая поездка вытесняет самую свежую. В остальных случаях отбрасывается новая задача. В обоих случаях сканер учитывает `dropped`, пишет WARN и завершает текущий обход. Следующий тик начинает выборку с первой страницы.

После коммита координаты задача удаляется из очереди. Воркер проверяет актуальность кандидата перед пушем. Маршрут сортируется по `recorded_at, id`, а `last_position_at` обновляется только более новым временем в одной транзакции с точкой.

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `POSITION_CHECK_INTERVAL` | `30s` | Период сканирования и повторного отбора |
| `POSITION_STALE_AFTER` | `60s` | Порог устаревания координаты |
| `POSITION_WORKERS` | `4` | Число воркеров |
| `POSITION_QUEUE_SIZE` | `100` | Вместимость очереди |
| `POSITION_SCAN_BATCH_SIZE` | `100` | Размер батча |
| `PUSH_GRPC_ADDR` | `localhost:9095` | Адрес gRPC Push Service из `.env` |
| `PUSH_REQUEST_TIMEOUT` | `1s` | Бюджет задачи запроса координаты |
| `SHUTDOWN_TIMEOUT` | `10s` | Общий бюджет остановки |

При остановке HTTP и gRPC завершают текущие запросы, а consumer перестаёт брать новые команды и заканчивает начатые. Сканер прекращает обход, воркеры разбирают очередь. Соединения закрываются после остановки компонентов в пределах общего бюджета `SHUTDOWN_TIMEOUT`.

## Kafka

Сообщения в JSON. [Схемы и пример команды](contracts/events/README.md).

| Топик | Ключ | Заголовки |
|---|---|---|
| `trip.events.v1` | `trip_id` | `event_type=trip.completed`, `event_id` из тела, `content-type=application/json` |
| `trip.commands.v1` | `driver_id` | `content-type=application/json` |
| `trip.commands.v1.dlq` | Исходный ключ | Исходные заголовки и `dlq.reason`, `dlq.error`, `dlq.original_topic`, `dlq.original_partition`, `dlq.original_offset`, `dlq.occurred_at` |

| Переменная | По умолчанию |
|---|---|
| `BROKER_BROKERS` | `localhost:19092`, список адресов через запятую |
| `BROKER_REQUEST_TIMEOUT` | `3s` |
| `TRIP_EVENTS_TOPIC` | `trip.events.v1` |
| `TRIP_COMMANDS_TOPIC` | `trip.commands.v1` |
| `TRIP_COMMANDS_DLQ_TOPIC` | `trip.commands.v1.dlq` |
| `CONSUMER_GROUP` | `trip-service` |

Событие публикуется после коммита завершённой поездки. При сбое записи в Kafka запрос завершения возвращает успех, ошибки видны в логе и счётчике. Событие может потеряться при падении процесса между коммитом и публикацией или при ошибке публикации.

Команды одного водителя идут в одну партицию. Consumer берёт ограниченный батч, обрабатывает партиции параллельно, а внутри каждой идёт по порядку. Он вставляет `command_id` в `processed_commands` и создаёт поездку с историей в одной транзакции. Отложенная проверка внешнего ключа позволяет зарезервировать команду перед созданием поездки. При повторе вставка пропускается и поездка уже существует.

| Результат | Действие |
|---|---|
| Поездка создана | Коммит оффсета, `result=ok` |
| Команда уже обработана | Коммит оффсета, `result=duplicate` |
| JSON, валидация или создание вернули ошибку | Запись исходного сообщения в DLQ и коммит оффсета, `result=dlq` |
| DLQ или коммит недоступны | Возврат к первому неподтверждённому оффсету и повторная доставка после восстановления брокера |

Отдельных ретраев ошибок команды нет. Например, ошибка БД уводит валидную команду в DLQ. Если запись в DLQ прошла, а коммит оффсета не подтвердился, возможна повторная запись в DLQ.

gRPC передаёт W3C TraceContext через метаданные. Спан Kafka publish пишет `traceparent` в заголовки, consume продолжает этот контекст. Для проверки создайте команду в Console с `traceparent` от исходного спана. В Jaeger по его trace ID виден consume и запись поездки в PostgreSQL.

Положите в Console валидную команду, её копию с тем же `command_id`, затем битый JSON и ещё одну валидную команду с другим водителем. Ключ задавайте как обычную строку с UUID водителя. В БД появятся две поездки, в DLQ будет битое сообщение. После обработки `rpk group describe trip-service` покажет нулевой лаг.

## Устойчивость

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `PUSH_RETRY_MAX_ATTEMPTS` | `3` | Максимум попыток, включая первую |
| `PUSH_BACKOFF_INITIAL` | `100ms` | Задержка перед первым повтором |
| `PUSH_BACKOFF_MAX` | `2s` | Потолок задержки |
| `PUSH_BACKOFF_MULTIPLIER` | `2.0` | Множитель задержки между повторами |
| `PUSH_BACKOFF_JITTER` | `0.2` | Случайное отклонение до 20% от рассчитанной задержки |
| `PUSH_RATE_LIMIT_RPS` | `20` | Скорость пополнения token bucket |
| `PUSH_RATE_LIMIT_BURST` | `40` | Вместимость token bucket |
| `PUSH_BREAKER_FAILURE_THRESHOLD` | `5` | Число последовательных временных ошибок для открытия |
| `PUSH_BREAKER_OPEN_TIMEOUT` | `5s` | Пауза до первой пробной попытки |
| `PUSH_BREAKER_SUCCESS_THRESHOLD` | `2` | Число успешных проб для закрытия |

Push и Kafka используют одну формулу backoff. Для Push повторяются `UNAVAILABLE`, `DEADLINE_EXCEEDED` и `RESOURCE_EXHAUSTED`. Ошибки запроса вроде `INVALID_ARGUMENT` требуют исправить входные данные. Если Push возвращает `retry-after` в gRPC metadata, для `RESOURCE_EXHAUSTED` берётся указанная задержка в секундах или HTTP-дата. Все попытки используют один `request_id`. Бюджет `PUSH_REQUEST_TIMEOUT` включает перепроверку поездки, RPC и паузы. Если на следующую паузу бюджета уже нет, задача завершается с последней ошибкой.

Kafka повторяет временные ошибки публикации через franz-go. Настройки backoff и числа попыток общие с Push, а общий дедлайн публикации задаёт `BROKER_REQUEST_TIMEOUT`. Идемпотентность продюсера действует в пределах отправки одной записи. При истечении дедлайна результат может быть неизвестен, если брокер успел принять запись.

Перед каждой попыткой Push воркер берёт токен из общего bucket. При пустом bucket вызов отклоняется сразу, чтобы воркер освободился для следующей задачи. Решения видны в `tripgo.ratelimit.decisions{result}` с `allowed` и `rejected`. Следующий проход сканера снова подбирает поездку, если она ещё требует координат.

В состоянии `open` circuit breaker отклоняет вызов до обращения к сети. После паузы он пропускает по одной пробе одновременно. Временная ошибка пробы открывает breaker заново. Переходы считаются в `tripgo.circuitbreaker.transitions{state}` с `open`, `half_open` и `closed`. Длительность реальных RPC и их статусы видны в `rpc.client.duration`, а итог задачи — в `tripgo.position_requests{result}`.

## Кеш поездок

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `CACHE_TTL` | `30s` | Срок жизни записи с момента загрузки |
| `CACHE_MAX_ENTRIES` | `10000` | Суммарная ёмкость кеша |
| `CACHE_SHARDS` | `16` | Количество шардов |

HTTP и gRPC используют один кеш для чтения поездок по ID. В каждом шарде свой мьютекс и список LRU, общая ёмкость поделена между шардами. При промахе один запрос читает PostgreSQL, остальные запросы этого ID ждут его результат. Просроченные записи удаляются при чтении и фоновым обходом раз в `CACHE_TTL`.

После коммита кеш инвалидируется при создании поездки, в том числе из Kafka, завершении и сохранении координаты. Запрос к БД, начатый до инвалидации, не может положить старый результат обратно в кеш. Кеш живёт в памяти процесса, поэтому инвалидация действует в пределах одной реплики, а на других репликах срок устаревания ограничен TTL.

Метрики кеша включают `tripgo.cache.requests{result}` с `hit` и `miss`, `tripgo.cache.size` и `tripgo.cache.evictions{reason}` с `expired`, `capacity` и `invalidated`.

## Проверки

```bash
make lint              # обязательные линтеры, depguard, gofumpt/gci
make test              # unit/httptest, -race, итоговое покрытие
make test-integration  # PostgreSQL и Redpanda из .env, build tag integration
make generate         # OpenAPI, protobuf и gomock
make generate-proto   # только protobuf, плагины закреплены в go.mod
make mutation          # gremlins, отчёты reports/mutation/after
make build
```

Для интеграционных тестов сначала выполнить `make migrate`. Каждый тест использует свои UUID и удаляет свои данные. Проверяются конкурентное завершение, rollback транзакции, доставка команды через брокер, повтор, DLQ и коммит оффсета. Тест Kafka использует временные топики и группу.

Покрытие domain + service в ЛР2: **97,5%**. Доменные правила и три сервиса: **100%**. [Мутации: 51 убито, 0 выжило; отчёты до/после](reports/mutation/README.md).

## Логи и телеметрия

Логгер передаётся зависимостью. stdout - JSON, уровень задаёт `LOG_LEVEL`; HTTP-записи содержат `service`, `trace_id`, `span_id`, метод, шаблон маршрута, статус и `duration_ms`. Для 2xx и 4xx используется Info, для 5xx — Error. Тела запросов и ответов не логируются.

Провайдеры OpenTelemetry передаются явно. Поддерживаются OTLP HTTP/gRPC и propagator Jaeger/W3C/B3/Baggage. SQL инструментируется на пуле через otelpgx, атрибуты включают операцию, таблицу и тип ошибки.

Порядок: Recover → Tracing → Logging → Metrics → маршруты. Recovery возвращает 500 Problem и пишет stack trace. Бизнес-логи и счётчики создаются после commit; повтор по ключу их не дублирует. HTTP-логи и бизнес-логи содержат `trace_id` и `span_id`.

Настройки: `OTEL_SERVICE_NAME`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_PROTOCOL` (`http/protobuf` или `grpc`), `OTEL_TRACES_SAMPLER`, `OTEL_RESOURCE_ATTRIBUTES`. Пустой endpoint отключает экспорт. Недоступный коллектор не блокирует HTTP.

Метрики кеша включают `http.server.request.duration`, `http.server.active_requests`, `db.client.operation.duration`, `tripgo.trips.created`, `tripgo.trips.completed`, `tripgo.trips.active`. Gauge активных поездок читает текущее состояние PostgreSQL и не сбрасывается при перезапуске. В `http.route` используется шаблон с `:tripId`, чтобы число временных рядов не росло с количеством поездок.

Метрики gRPC и Kafka

| Метрика | Метки |
|---|---|
| `rpc.server.duration`, `rpc.client.duration` | `rpc.method`, `rpc.grpc.status_code` |
| `messaging.publish.duration` | `messaging.destination.name` |
| `tripgo.events.published` | `event_type`, `result` |
| `tripgo.commands.consumed` | `result` |
| `tripgo.consumer.lag` | Суммарный лаг группы по топику команд |

Версия сервиса задаётся `SERVICE_VERSION`. `OTEL_RESOURCE_ATTRIBUTES` содержит namespace и окружение. Таймаут экспорта, интервал метрик и задержка отправки спанов задаются `OTEL_EXPORTER_OTLP_TIMEOUT`, `OTEL_METRIC_EXPORT_INTERVAL`, `OTEL_BSP_SCHEDULE_DELAY` в миллисекундах. Все параметры перечислены в `.env.example`.

Elastic необязателен: `ELASTIC_ENDPOINT`, `ELASTIC_LOGIN`, `ELASTIC_PASSWORD`, `ELASTIC_INDEX`, `ELASTIC_TIMEOUT`. Если endpoint пуст, отправка выключена.

[Скриншоты и проверка окружения](reports/observability/README.md). [Текст для PR ЛР4](reports/lab4/PR.md).

## Docker

```bash
docker build -t trip-service:lab4 .
docker run --rm --network host --env-file .env.example --env-file .env trip-service:lab4 /app/migrator up
docker run --rm --network host --env-file .env.example --env-file .env trip-service:lab4
```
