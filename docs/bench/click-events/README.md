# Click-event benchmark scripts

Reproduce the numbers in [docs/CLICK_EVENTS.md](../../CLICK_EVENTS.md). Everything runs against a throwaway
Postgres instance in this directory (never your dev database). `pgdata/`, `results/` and `pg.log` are git-ignored.

```sh
cd docs/bench/click-events
$(pg_config --bindir)/initdb -D pgdata -U bench --locale=C
cat >> pgdata/postgresql.conf <<CONF
port = 55432
listen_addresses = ''
unix_socket_directories = '$PWD'
timezone = 'UTC'
shared_buffers = 256MB
effective_cache_size = 512MB
work_mem = 4MB
maintenance_work_mem = 64MB
max_parallel_workers_per_gather = 1
max_parallel_workers = 2
max_worker_processes = 4
wal_buffers = 8MB
max_wal_size = 2GB
CONF
./pg.sh start
createdb -h "$PWD" -p 55432 -U bench bench
P="psql -h $PWD -p 55432 -U bench -d bench"
$P -f schema.sql && $P -v per_day=25316 -f load.sql   # 395 days × 25,316 ≈ 10M rows; 126580 ≈ 50M
$P -f counters_schema.sql                   # the current counter tables, for the write comparison
./write_bench.sh w_raw raw_10m              # also: w_raw_total, w_counters
python3 queries.py read_10m                 # read path, cold + warm, EXPLAIN (ANALYZE, BUFFERS)
$P -f rollup.sql && $P -f rollup2.sql && python3 queries.py rollup_10m rollup
$P -f retention.sql
./pg.sh stop && rm -rf pgdata results pg.log
```

`pg.sh` pins the server to CPUs 0–1 and `write_bench.sh` runs pgbench on CPUs 4–7 (needs `taskset`);
adjust for your machine.
