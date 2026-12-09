# trip-service

Сервис TripGo создаёт и завершает поездки, принимает координаты и отдаёт маршрут. Если от водителя давно нет координат, сервис запрашивает их через Push Service.

## Локальный запуск

Нужны Go 1.25.4+, Docker, protoc и [tripgoctl](https://github.com/course-go-autumn-2026/course-infra). Для линтера нужен golangci-lint v2. На Windows команды запускаются из WSL2.

```bash
tripgoctl cluster start
tripgoctl environment start
tripgoctl connect
make migrate
make run
```

`tripgoctl environment start` поднимает PostgreSQL, коллектор телеметрии, Push Service и Redpanda и создаёт `.env`. `make migrate` и `make run` читают настройки из этого файла. `tripgoctl connect` показывает адреса сервисов, Grafana, Jaeger и Redpanda Console.

Проверить запуск можно через `GET /health` и `GET /ready`. Логи Push Service доступны через `tripgoctl environment logs push-service`.

## Проверки

```bash
make test
make test-integration
make lint
```

`make test` запускает unit-тесты с `-race` и печатает покрытие домена и usecase. Для `make test-integration` нужны PostgreSQL и брокер из окружения. `make generate` обновляет OpenAPI, protobuf и моки, `make migrate-down` откатывает последнюю миграцию.

## Архитектура

Хендлеры вызывают usecase, а правила и ошибки поездки лежат в домене. Интерфейсы объявлены в `contract.go` у пакетов, которые ими пользуются. Реализации собираются в `internal/container`.

| Где | Что лежит |
|---|---|
| `cmd/trip-service`, `internal/container` | запуск, остановка и сборка зависимостей |
| `internal/domain/trip`, `internal/model`, `internal/usecase` | правила поездок, модели и сценарии |
| `internal/http`, `api` | ручки, middleware и сгенерированный HTTP-контракт |
| `internal/grpc/trip`, `internal/generated` | gRPC-методы, interceptor’ы и сгенерированный protobuf-код |
| `internal/consumer/tripcommands`, `internal/infra/kafka` | разбор команд, DLQ, чтение и публикация в Kafka |
| `internal/repository`, `internal/infra`, `migrations` | запросы к PostgreSQL, транзакции, телеметрия и схема базы |
| `internal/worker/positions`, `internal/gateway/push` | опрос поездок и клиент Push Service |

Пакеты `router`, `probe`, `respond` и `present` содержат общий код HTTP-ручек. Доменные ошибки переводятся в HTTP-ответы в `domainerror`. При 500 подробности попадают в лог. Создание поездки и запись в историю статусов идут в одной транзакции. Индекс `trips_one_active_driver_idx` разрешает одну активную поездку на водителя.

## Опрос устаревших поездок

`POST /api/v1/trips/{tripId}/positions` сохраняет координату активной поездки. Точка и `last_position_at` записываются в одной транзакции через `TxManager`. Если старая точка пришла позже новой, `GREATEST` сохраняет более позднее время. `GET /api/v1/trips/{tripId}/positions` отдаёт все точки по `recorded_at`, при одинаковом времени — по `id`.

```text
сканер → приоритетная очередь → воркеры → Push Service
```

На каждом тике сканер выбирает активные поездки, по которым давно нет координат. Если точек ещё не было, отсчёт идёт от `started_at`. Поездки читаются порциями от самых старых к свежим. Для следующей порции используется ключ `(время, id)` последней строки. Запрос использует индекс `trips_active_quiet_cursor_idx`.

Воркер берёт самую старую задачу из очереди и один раз отправляет `REQUEST_POSITION` по gRPC. У поездки может быть только одна задача в очереди или в работе. Если приходит координата, ожидающая задача удаляется и учитывается как `cancelled`. Если координата так и не пришла, поездку можно снова выбрать на следующем тике.

При полной очереди более старая задача вытесняет самую свежую. Если новая задача не старше неё, отбрасывается новая. В обоих случаях пишется `Warn` и растёт `tripgo.stale_checks{result="dropped"}`. На первом дропе сканер заканчивает текущий обход, а на следующем тике начинает выборку с начала.

При остановке сервис сначала заканчивает HTTP- и gRPC-запросы. Затем consumer дорабатывает текущее сообщение в каждой занятой партиции, а воркеры координат разбирают очередь. Весь shutdown ограничен `SHUTDOWN_TIMEOUT`. После фоновых задач закрываются соединения с Push Service, брокером и базой.

### Настройки опроса

| Переменная | Значение по умолчанию | Назначение |
|---|---|---|
| `POSITION_CHECK_INTERVAL` | `30s` | период сканера |
| `POSITION_STALE_AFTER` | `60s` | через сколько без координат поездка попадает в выборку |
| `POSITION_SCAN_BATCH_SIZE` | `100` | размер одной порции из базы |
| `POSITION_WORKERS` | `4` | число воркеров |
| `POSITION_QUEUE_SIZE` | `100` | сколько задач может ждать в очереди |
| `PUSH_GRPC_ADDR` | из `.env` | адрес gRPC-сервера Push Service |
| `PUSH_REQUEST_TIMEOUT` | `1s` | таймаут запроса в Push Service |
| `SHUTDOWN_TIMEOUT` | `10s` в `.env.example` | общий бюджет остановки |

Число прочитанных за тик строк видно в `tripgo.stale_checks.rows_read`. В Grafana можно посмотреть размер очереди, число занятых воркеров и результаты запросов. В трассировке есть отдельный спан Push Service, а спан задачи связан с тиком сканера через span link.

### Остальные настройки

Полный пример есть в [`.env.example`](.env.example).

- Сервер — `HTTP_ADDR`, `LOG_LEVEL`, `HTTP_READ_TIMEOUT`, `HTTP_READ_HEADER_TIMEOUT`, `HTTP_WRITE_TIMEOUT`, `HTTP_IDLE_TIMEOUT`.
- База — `DATABASE_URL`, `DATABASE_MAX_CONNS`, `DATABASE_MIN_CONNS`, `DATABASE_MAX_CONN_LIFETIME`, `DATABASE_CONNECT_TIMEOUT`, `DATABASE_QUERY_TIMEOUT`.
- Телеметрия — `OTEL_SERVICE_NAME`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_PROTOCOL`, `OTEL_RESOURCE_ATTRIBUTES`, `OTEL_TRACES_SAMPLER`.

## gRPC и Kafka

HTTP и gRPC используют одни сценарии. Проверьте gRPC через reflection и health check:

```bash
grpcurl -plaintext localhost:9091 list
grpcurl -plaintext -d '{"service":"tripgo.trip.v1.TripService"}' localhost:9091 grpc.health.v1.Health/Check
```

| Метод `tripgo.trip.v1.TripService` | Что делает |
|---|---|
| `CreateTrip` | Создаёт поездку |
| `GetTrip` | Отдаёт поездку по ID |
| `FinishTrip` | Завершает поездку и отправляет событие |
| `AddPosition` | Добавляет координату |
| `ListPositions` | Отдаёт точки маршрута по времени записи и ID. Границы `from` и `to` включаются в результат, `limit=0` возвращает все подходящие точки |
| `WatchTripPositions` | Стримит новые координаты поездки. У каждого клиента свой буфер, медленный отключается и не держит остальных. Поток закрывается после завершения поездки, отключения клиента и остановки сервиса |

| Ошибка | Код gRPC | HTTP |
|---|---|---|
| Валидация | `INVALID_ARGUMENT` | 400 |
| Поездка не найдена | `NOT_FOUND` | 404 |
| Поездка завершена | `FAILED_PRECONDITION` | 409 |
| У водителя есть активная поездка | `ALREADY_EXISTS` | 409 |
| Внутренняя ошибка | `INTERNAL` | 500 |

Push Service вызывается по одному gRPC-соединению с таймаутом `PUSH_REQUEST_TIMEOUT`. В логах и `rpc.client.duration` видны коды `UNAVAILABLE`, `DEADLINE_EXCEEDED` и `RESOURCE_EXHAUSTED`.

HTTP-гейтвей Push Service заменён gRPC-гейтвеем. Интерфейс и воркеры не менялись. Изменения в `internal/usecase` нужны для команд Kafka и публикации события, а не для смены транспорта Push Service.

### Топики

| Топик | Ключ | Сообщение и заголовки |
|---|---|---|
| `trip.events.v1` | `trip_id` | JSON-событие `TripCompletedEvent`. Заголовки `event_type=trip.completed`, `event_id`, `content-type=application/json` |
| `trip.commands.v1` | `driver_id` | JSON-команда `CreateTripCommand`. Заголовок `content-type=application/json`. Читает группа `trip-service` |
| `trip.commands.v1.dlq` | Ключ исходной команды | Тело и исходные заголовки команды плюс `dlq.reason`, `dlq.error`, `dlq.original_topic`, `dlq.original_partition`, `dlq.original_offset`, `dlq.occurred_at` |

Примеры сообщений есть в [контрактах событий](contracts/events/README.md). Опубликуйте в Redpanda Console валидную команду, затем её копию с тем же `command_id`. В БД останется одна поездка. Опубликуйте битый JSON и откройте `trip.commands.v1.dlq`, чтобы проверить тело и заголовки. После обработки `rpk group describe trip-service --brokers "$BROKER_BROKERS"` покажет нулевой лаг. [Пример сообщения в Redpanda Console](docs/screenshots/lab-04/dlq.png).

Consumer обрабатывает партиции параллельно, а записи внутри партиции по порядку. Создание поездки и вставка в `processed_commands` идут в одной транзакции. Consumer фиксирует оффсет после коммита этой транзакции, распознанного дубля или успешной отправки в DLQ. Если запись в DLQ или коммит оффсета сорвались, consumer возобновляет чтение с последнего сохранённого оффсета. Поэтому запись в DLQ может повториться. Команда с ошибкой обработки сразу идёт в DLQ.

Сервис отправляет событие после коммита завершённой поездки. Событие может потеряться при остановке процесса между коммитом и отправкой, при отмене запроса или при ошибке публикации. Поездка остаётся завершённой, клиент получает успешный ответ при доступном соединении, а ошибка публикации видна в логе и `tripgo.events.published{result="error"}`.

Для сквозного трейса передайте W3C `traceparent` в gRPC metadata или Kafka-заголовке. Спан `publish` записывает свой контекст в заголовок сообщения, а `consume` продолжает входящий трейс. В Jaeger по его идентификатору можно найти публикацию команды, обработку и запросы к PostgreSQL.

При повторной публикации, в том числе в DLQ, W3C-заголовки обновляются контекстом нового спана `publish`. Тело, ключ и остальные заголовки команды сохраняются.

### Настройки gRPC и Kafka

| Переменная | Значение |
|---|---|
| `GRPC_ADDR` | Адрес сервера, в `.env.example` задан `:9091` |
| `PUSH_GRPC_ADDR` | Адрес Push Service из `.env` |
| `BROKER_BROKERS` | Адреса брокеров через запятую из `.env` |
| `BROKER_REQUEST_TIMEOUT` | Таймаут публикации, коммита оффсетов и запроса лага, по умолчанию `3s` |
| `TRIP_EVENTS_TOPIC` | `trip.events.v1` |
| `TRIP_COMMANDS_TOPIC` | `trip.commands.v1` |
| `TRIP_COMMANDS_DLQ_TOPIC` | `trip.commands.v1.dlq` |
| `CONSUMER_GROUP` | `trip-service` |

## Мутационное тестирование (ЛР2)

Гонял `gremlins` v0.6.0 по `internal/domain` и `internal/usecase` со всеми видами мутантов. Он не убирает строки и не подменяет значения, поэтому ещё 17 мутантов сделал руками.

| | Всего | Убито | Выжило | Не покрыто |
|---|---|---|---|---|
| `gremlins`, до | 39 | 37 | 0 | 2 |
| `gremlins`, после | 39 | 39 | 0 | 0 |
| Ручные, до | 17 | 11 | 6 | 0 |
| Ручные, после | 17 | 17 | 0 | 0 |

Что нашлось:

| Проблема | Мутанты | Что сделал |
|---|---|---|
| не покрыт `FieldError.Error` | 2 не покрыто | `TestFieldErrorText` |
| `New`: не проверялись координаты | 4 выжило | проверка в `TestNew` |
| `New`: не проверялся `UpdatedAt` | 1 выжил | проверка в `TestNew` |
| `create`: не проверялись координаты | 1 выжил | проверка в `TestCreate` |
