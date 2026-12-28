#!/bin/bash
# start|stop|restart the throwaway bench instance pinned to CPUs 0,1
B=${BENCH_DIR:-$(cd "$(dirname "$0")" && pwd)}; BIN=${PG_BIN:-$(pg_config --bindir)}
case $1 in
 start) taskset -c 0,1 $BIN/pg_ctl -D $B/pgdata -l $B/pg.log -w start ;;
 stop) $BIN/pg_ctl -D $B/pgdata -w -m fast stop ;;
 restart) $BIN/pg_ctl -D $B/pgdata -w -m fast stop; taskset -c 0,1 $BIN/pg_ctl -D $B/pgdata -l $B/pg.log -w start ;;
esac
