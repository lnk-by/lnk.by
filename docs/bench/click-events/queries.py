#!/usr/bin/env python3
"""Run the read-path queries with EXPLAIN (ANALYZE, BUFFERS) cold (after restart) and warm.
usage: queries.py <label> [rollup]"""
import json, os, subprocess, sys
B = os.environ.get('BENCH_DIR') or os.path.dirname(os.path.abspath(__file__))
PSQL = ['psql', '-h', B, '-p', '55432', '-U', 'bench', '-d', 'bench', '-At', '-q']
label = sys.argv[1]
only_rollup = len(sys.argv) > 2 and sys.argv[2] == 'rollup'

L = "md5('l50')::uuid"      # a mid-popularity link (rank 50)
H = "md5('l1')::uuid"       # the hottest link (rank 1, ~11% of all clicks)
O = "md5('o1')::uuid"       # the big org (~30% of all clicks)
Q = {
 'link_30d_by_day':   f"SELECT date_trunc('day', ts) d, count(*) FROM click_event WHERE short_url_id={L} AND ts >= now()-interval '30 days' GROUP BY 1 ORDER BY 1",
 'link_30d_by_hour':  f"SELECT date_trunc('hour', ts) h, count(*) FROM click_event WHERE short_url_id={L} AND ts >= now()-interval '30 days' GROUP BY 1 ORDER BY 1",
 'link_365d_by_day':  f"SELECT date_trunc('day', ts) d, count(*) FROM click_event WHERE short_url_id={L} AND ts >= now()-interval '365 days' GROUP BY 1 ORDER BY 1",
 'hot_30d_by_day':    f"SELECT date_trunc('day', ts) d, count(*) FROM click_event WHERE short_url_id={H} AND ts >= now()-interval '30 days' GROUP BY 1 ORDER BY 1",
 'hot_365d_by_day':   f"SELECT date_trunc('day', ts) d, count(*) FROM click_event WHERE short_url_id={H} AND ts >= now()-interval '365 days' GROUP BY 1 ORDER BY 1",
 'org_30d_by_day':    f"SELECT date_trunc('day', ts) d, count(*) FROM click_event WHERE org_id={O} AND ts >= now()-interval '30 days' GROUP BY 1 ORDER BY 1",
 'org_365d_by_day':   f"SELECT date_trunc('day', ts) d, count(*) FROM click_event WHERE org_id={O} AND ts >= now()-interval '365 days' GROUP BY 1 ORDER BY 1",
 'org_30d_country':   f"SELECT country, count(*) FROM click_event WHERE org_id={O} AND ts >= now()-interval '30 days' GROUP BY 1 ORDER BY 2 DESC",
 'link_30d_uniques':  f"SELECT count(DISTINCT visitor_id) FROM click_event WHERE short_url_id={L} AND ts >= now()-interval '30 days'",
 'hot_30d_uniques':   f"SELECT count(DISTINCT visitor_id) FROM click_event WHERE short_url_id={H} AND ts >= now()-interval '30 days'",
 'hot_today_limit':   f"SELECT count(*) FROM click_event WHERE short_url_id={H} AND ts >= date_trunc('day', now())",
 'hot_alltime_total': f"SELECT count(*) FROM click_event WHERE short_url_id={H}",
}
R = {
 'rollup_org_365d_by_day': f"SELECT date_trunc('day', r.hour) d, sum(r.clicks) FROM click_hourly r WHERE r.org_id={O} AND r.hour >= now()-interval '365 days' GROUP BY 1 ORDER BY 1",
 'rollup_hot_365d_by_day': f"SELECT date_trunc('day', r.hour) d, sum(r.clicks) FROM click_hourly r WHERE r.short_url_id={H} AND r.hour >= now()-interval '365 days' GROUP BY 1 ORDER BY 1",
 'daily_org_365d':  f"SELECT day, sum(clicks) FROM click_daily WHERE org_id={O} AND day >= current_date-365 GROUP BY 1 ORDER BY 1",
 'daily_hot_365d':  f"SELECT day, sum(clicks) FROM click_daily WHERE short_url_id={H} AND day >= current_date-365 GROUP BY 1 ORDER BY 1",
 'daily_link_365d': f"SELECT day, sum(clicks) FROM click_daily WHERE short_url_id={L} AND day >= current_date-365 GROUP BY 1 ORDER BY 1",
 'rollup_link_365d_by_day': f"SELECT date_trunc('day', r.hour) d, sum(r.clicks) FROM click_hourly r WHERE r.short_url_id={L} AND r.hour >= now()-interval '365 days' GROUP BY 1 ORDER BY 1",
}
qs = R if only_rollup else Q

def explain(sql):
    out = subprocess.run(PSQL + ['-c', 'SET track_io_timing=on', '-c', 'EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) ' + sql],
                         capture_output=True, text=True, check=True).stdout
    p = json.loads(out)[0]
    plan = p['Plan']
    node = plan
    nodes = []
    def walk(n):
        nodes.append(n['Node Type'] + (' on ' + n['Relation Name'] if 'Relation Name' in n and not n['Relation Name'].startswith('click_event_') else ''))
        for c in n.get('Plans', []): walk(c)
    walk(plan)
    scans = sorted({n for n in nodes if 'Scan' in n})
    return dict(ms=p['Execution Time'], hit=plan.get('Shared Hit Blocks', 0), read=plan.get('Shared Read Blocks', 0),
                io_ms=plan.get('I/O Read Time', 0), rows=plan.get('Actual Rows'), scans=','.join(scans)[:70],
                temp=plan.get('Temp Read Blocks', 0) + plan.get('Temp Written Blocks', 0))

res = {}
for name, sql in qs.items():
    subprocess.run([B + '/pg.sh', 'restart'], capture_output=True, check=True)   # empties shared_buffers
    cold = explain(sql)
    explain(sql)
    warm = explain(sql)
    res[name] = (cold, warm)
    print(f"{name:24s} cold {cold['ms']:9.1f} ms read={cold['read']:7d} hit={cold['hit']:7d} | warm {warm['ms']:9.1f} ms hit={warm['hit']:7d} read={warm['read']:6d} temp={warm['temp']} rows={warm['rows']} gp2_est={cold['read']/100:.1f}s  [{warm['scans']}]", flush=True)
json.dump(res, open(f"{B}/results/reads_{label}.json", 'w'), indent=1)
