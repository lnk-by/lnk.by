-- month A (Jan 2026): DELETE the rows; month B (Feb 2026): DETACH + DROP the partition
\timing on
SELECT count(*) AS jan_rows, pg_size_pretty(pg_total_relation_size('click_event_202601')) jan_size_before FROM click_event_202601;
DELETE FROM click_event WHERE ts >= '2026-01-01' AND ts < '2026-02-01';
SELECT pg_size_pretty(pg_total_relation_size('click_event_202601')) AS jan_size_after_delete;
VACUUM click_event_202601;
SELECT pg_size_pretty(pg_total_relation_size('click_event_202601')) AS jan_size_after_vacuum;
SELECT pg_size_pretty(pg_total_relation_size('click_event_202602')) AS feb_size_before;
ALTER TABLE click_event DETACH PARTITION click_event_202602;
DROP TABLE click_event_202602;
\timing off
SELECT pg_size_pretty(sum(pg_total_relation_size(inhrelid))) AS click_event_total_after FROM pg_inherits WHERE inhparent = 'click_event'::regclass;
