#!/bin/bash
# usage: write_bench.sh <script-basename> <label> [seconds]   — 20 clients, pgbench pinned off the DB CPUs
B=${BENCH_DIR:-$(cd "$(dirname "$0")" && pwd)}; S=$1; L=$2; T=${3:-120}
P="psql -h $B -p 55432 -U bench -d bench -q"
OUT=$B/results/write_${L}.txt; mkdir -p $B/results/pgblog_$L; rm -f $B/results/pgblog_$L/*
STAT="SELECT relname, n_live_tup, n_dead_tup, n_tup_upd, n_tup_hot_upd, n_tup_ins, autovacuum_count, pg_size_pretty(pg_total_relation_size(relid)) size FROM pg_stat_user_tables WHERE relname IN ('total_count','daily_count','hourly_count','useragent_count','country_count','click_dim_daily','click_dim_hourly') OR relname = 'click_event_'||to_char(now(),'YYYYMM') ORDER BY 1"
{
echo "== $S $L ${T}s  $(date -u)"
$P -c "CHECKPOINT" -c "SELECT pg_stat_reset()" ; $P -c "$STAT"
$P -At -c "SELECT pg_current_wal_lsn()" > $B/results/.lsn0
cd $B/results/pgblog_$L && taskset -c 4-7 pgbench -h $B -p 55432 -U bench -n -M prepared -c 20 -j 4 -T $T -l -f $B/$S.pgb bench 2>&1 | grep -E "tps|latency|failed|transactions"
$P -At -c "SELECT pg_size_pretty(pg_current_wal_lsn() - '$(cat $B/results/.lsn0)'::pg_lsn) AS wal" | sed 's/^/WAL generated: /'
sleep 2; $P -c "$STAT"
cat $B/results/pgblog_$L/* | awk '{print $3}' | sort -n | awk '{a[NR]=$1} END {printf "latency us: p50=%d p95=%d p99=%d max=%d n=%d\n", a[int(NR*.5)], a[int(NR*.95)], a[int(NR*.99)], a[NR], NR}'
} 2>&1 | tee $OUT
rm -rf $B/results/pgblog_$L
