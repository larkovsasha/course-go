# ЛР3. План запроса следующей порции устаревших поездок

В тестовом наборе было 5000 поездок. Из 20 активных поездок у восьми координаты не обновлялись дольше 60 секунд. У всех восьми совпадало время последнего обновления. Курсор указывал на первую поездку в порядке сортировки по `id`.

PostgreSQL использовал индекс `trips_active_last_position_idx` и вернул оставшиеся семь поездок за 0,095 мс. В строке `Index Cond` видны оба условия поиска по индексу — порог времени и положение курсора по паре «время, ID».

## SQL-запрос

Проверку проводили во временной схеме. Перед запуском запроса обновили статистику таблицы командой `ANALYZE trips`.

```sql
PREPARE stale_trips_next(bigint, timestamptz, timestamptz, uuid) AS
SELECT id, driver_id, COALESCE(last_position_at, started_at) AS freshness_at,
       $2::timestamptz AS cutoff
FROM trips
WHERE status = 'active'
  AND COALESCE(last_position_at, started_at) < $2::timestamptz
  AND (COALESCE(last_position_at, started_at), id) > ($3::timestamptz, $4::uuid)
ORDER BY freshness_at ASC, id ASC
LIMIT $1;

EXPLAIN (ANALYZE, BUFFERS) EXECUTE stale_trips_next(
  100, '2026-11-26 20:35:25.817877+00', '2026-11-26 19:36:25.625333+00',
  '10a93c12-e628-95ab-fee8-e7a19a3f6892'
);
```

## План выполнения

```text
Limit  (cost=0.14..9.93 rows=2 width=48) (actual time=0.018..0.022 rows=7 loops=1)
  Buffers: shared hit=2
  ->  Index Scan using trips_active_last_position_idx on trips  (cost=0.14..9.93 rows=2 width=48) (actual time=0.018..0.021 rows=7 loops=1)
        Index Cond: ((COALESCE(last_position_at, started_at) < '2026-11-26 20:35:25.817877+00'::timestamp with time zone) AND (ROW(COALESCE(last_position_at, started_at), id) > ROW('2026-11-26 19:36:25.625333+00'::timestamp with time zone, '10a93c12-e628-95ab-fee8-e7a19a3f6892'::uuid)))
        Buffers: shared hit=2
Planning:
  Buffers: shared hit=3
Planning Time: 0.269 ms
Execution Time: 0.095 ms
```
