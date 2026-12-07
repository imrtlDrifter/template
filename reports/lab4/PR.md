# Лабораторная работа 4. gRPC и события

- Добавил gRPC для поездок и координат, health, reflection и `WatchTripPositions`. HTTP и gRPC вызывают общие сервисы.
- Перевёл Push Service на gRPC с переиспользованием соединения и таймаутом вызова. Push-интерфейс и пул воркеров остались прежними.
- Добавил `trip.completed`, inbox для Kafka-команд и DLQ с исходным сообщением и метаданными.
- Добавил метрики gRPC, публикации, результатов и лага consumer-группы. W3C TraceContext проходит через метаданные gRPC и Kafka-заголовки.

## Проверки

`make generate`, `make check`. Интеграционный тест отправляет команды в Redpanda и проверяет PostgreSQL, повторную доставку, DLQ, rollback inbox при конфликте, коммит оффсета и лаг. Отдельно проверил равенство HTTP и gRPC, завершение стрима, работу HTTP при отключённом Redpanda и обработку команд после восстановления. В Jaeger один trace ID связал gRPC, publish, consume и SQL INSERT.

## DLQ в Redpanda Console

![Битая команда с заголовками в DLQ](dlq.png)
