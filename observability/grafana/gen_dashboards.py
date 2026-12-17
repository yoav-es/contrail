"""Generate the Grafana dashboards in ./dashboards as JSON.

Dashboards as code: edit the panel lists below and run

    python observability/grafana/gen_dashboards.py

instead of clicking in Grafana and exporting. Grafana loads the JSON files
at startup (see provisioning/dashboards/dashboards.yml).
"""

import json
from pathlib import Path

OUT = Path(__file__).parent / "dashboards"
DS = {"type": "prometheus", "uid": "prometheus"}


def ts(title, targets, unit="short", w=12, h=8, stack=False, desc="", colours=None):
    """A time-series panel. targets: list of (PromQL, legend).
    colours: optional {series name: colour}, so a meaning keeps its colour."""
    return {
        "type": "timeseries",
        "title": title,
        "description": desc,
        "datasource": DS,
        "gridPos": {"w": w, "h": h},
        "fieldConfig": {
            "defaults": {
                "unit": unit,
                "custom": {
                    "lineWidth": 1,
                    "fillOpacity": 10,
                    "stacking": {"mode": "normal" if stack else "none"},
                },
            },
            "overrides": [
                {"matcher": {"id": "byName", "options": name},
                 "properties": [{"id": "color", "value": {"mode": "fixed", "fixedColor": c}}]}
                for name, c in (colours or {}).items()
            ],
        },
        "options": {
            "legend": {"displayMode": "table", "placement": "bottom", "calcs": ["mean", "max", "lastNotNull"]},
            "tooltip": {"mode": "multi", "sort": "desc"},
        },
        "targets": [
            {"refId": chr(65 + i), "datasource": DS, "expr": e, "legendFormat": lf}
            for i, (e, lf) in enumerate(targets)
        ],
    }


def stat(title, expr, unit="short", w=6, h=4, desc="", red_from=None):
    # Without explicit thresholds Grafana's default turns a value red from
    # 80, which marks any healthy count (6,000 aircraft) as an alarm. Green
    # unless red_from is given.
    steps = [{"color": "green", "value": None}]
    if red_from is not None:
        steps.append({"color": "red", "value": red_from})
    return {
        "type": "stat",
        "title": title,
        "description": desc,
        "datasource": DS,
        "gridPos": {"w": w, "h": h},
        "fieldConfig": {
            "defaults": {"unit": unit, "thresholds": {"mode": "absolute", "steps": steps}},
            "overrides": [],
        },
        "options": {"reduceOptions": {"calcs": ["lastNotNull"]}, "colorMode": "value", "graphMode": "area"},
        "targets": [{"refId": "A", "datasource": DS, "expr": expr, "instant": False}],
    }


def row(title):
    return {"type": "row", "title": title, "collapsed": False, "gridPos": {"w": 24, "h": 1}, "panels": []}


def quantiles(metric, by, scale=""):
    """p50/p95/p99 from a Prometheus histogram, one line per `by` value."""
    return [
        (f"histogram_quantile({q}, sum by (le, {by}) (rate({metric}_bucket[$__rate_interval]))){scale}", f"p{int(q * 100)} {{{{{by}}}}}")
        for q in (0.5, 0.95, 0.99)
    ]


def layout(panels):
    """Assign x/y positions left to right, wrapping at 24 columns."""
    x = y = rowh = 0
    for i, p in enumerate(panels):
        g = p["gridPos"]
        if x + g["w"] > 24 or p["type"] == "row":
            x, y, rowh = 0, y + rowh, 0
        g["x"], g["y"] = x, y
        p["id"] = i + 1
        x += g["w"]
        rowh = max(rowh, g["h"])
        if p["type"] == "row":
            x, y, rowh = 0, y + g["h"], 0
    return panels


def dashboard(uid, title, panels, desc, refresh="5s", time_from="now-15m"):
    return {
        "uid": uid,
        "title": title,
        "description": desc,
        "tags": ["contrail"],
        "timezone": "browser",
        "schemaVersion": 41,
        "version": 1,
        "editable": True,
        "refresh": refresh,
        "time": {"from": time_from, "to": "now"},
        "links": [{"type": "dashboards", "tags": ["contrail"], "asDropdown": True, "title": "Contrail dashboards"}],
        "panels": layout(panels),
    }


R = "$__rate_interval"

api_overview = dashboard(
    "contrail-api",
    "Contrail · API overview",
    [
        stat("Requests / s", f"sum(rate(contrail_http_requests_total[{R}]))", "reqps"),
        stat("p95 latency", f"histogram_quantile(0.95, sum by (le) (rate(contrail_http_request_duration_seconds_bucket[{R}])))", "s"),
        stat("5xx rate", f'sum(rate(contrail_http_requests_total{{code=~"5.."}}[{R}])) / clamp_min(sum(rate(contrail_http_requests_total[{R}])), 1e-9)', "percentunit", red_from=0.01),
        stat("In flight", "sum(contrail_http_requests_in_flight)"),
        ts("Requests / s by route", [(f"sum by (route) (rate(contrail_http_requests_total[{R}]))", "{{route}}")], "reqps", w=24, stack=True),
        ts("p95 latency by route", [(f"histogram_quantile(0.95, sum by (le, route) (rate(contrail_http_request_duration_seconds_bucket[{R}])))", "{{route}}")], "s"),
        ts("Latency percentiles (all routes)", [
            (f"histogram_quantile({q}, sum by (le) (rate(contrail_http_request_duration_seconds_bucket[{R}])))", f"p{int(q * 100)}") for q in (0.5, 0.95, 0.99)
        ], "s"),
        ts("Responses by status class", [(f'sum by (class) (label_replace(rate(contrail_http_requests_total[{R}]), "class", "${{1}}xx", "code", "(.).."))', "{{class}}")], "reqps", stack=True),
        ts("Share of 304 Not Modified (ETag hits)", [(f"sum(rate(contrail_http_not_modified_total[{R}])) / clamp_min(sum(rate(contrail_http_requests_total[{R}])), 1e-9)", "304 share")], "percentunit",
           desc="Requests answered from the client's own copy: no query, no body."),
    ],
    "Traffic, latency and errors of the Go API, from its /metrics endpoint.",
)

data_cache = dashboard(
    "contrail-cache",
    "Contrail · Data and cache",
    [
        stat("Data version", "max(contrail_cache_data_version)", desc="Latest successful import_runs id the snapshot was built from."),
        stat("Snapshot age", "max(contrail_cache_snapshot_age_seconds)", "s"),
        stat("Rebuild errors (1h)", 'sum(increase(contrail_cache_rebuilds_total{result="error"}[1h]))', red_from=1),
        stat("Last rebuild time", "histogram_quantile(0.5, sum by (le) (rate(contrail_cache_rebuild_duration_seconds_bucket[1h])))", "s"),
        ts("Rebuilds", [(f"sum by (result) (increase(contrail_cache_rebuilds_total[{R}]))", "{{result}}")]),
        ts("Connections search time by engine", quantiles("contrail_connections_search_duration_seconds", "engine"), "s",
           desc="Time inside the search only (memory graph vs SQL), not the whole request."),
    ],
    "The in-process data snapshot and the connection-search engines.",
)

db_pool = dashboard(
    "contrail-db",
    "Contrail · Database pool",
    [
        ts("Connections", [
            ("sum(contrail_db_pool_acquired_connections)", "acquired (in use)"),
            ("sum(contrail_db_pool_idle_connections)", "idle"),
            ("sum(contrail_db_pool_max_connections)", "max"),
        ], w=24),
        ts("Acquires / s", [(f"sum(rate(contrail_db_pool_acquires_total[{R}]))", "acquires")], "ops"),
        ts("Average wait for a connection", [(
            f"sum(rate(contrail_db_pool_acquire_wait_seconds_total[{R}])) / clamp_min(sum(rate(contrail_db_pool_acquires_total[{R}])), 1e-9)",
            "avg wait")], "s"),
        ts("Empty acquires / s (had to wait)", [(f"sum(rate(contrail_db_pool_empty_acquires_total[{R}]))", "empty acquires")], "ops", w=24,
           desc="Requests that found no idle connection. Rising under load means the pool is the bottleneck."),
    ],
    "pgxpool: how many PostgreSQL connections are busy, idle, and how long requests wait for one.",
)

go_runtime = dashboard(
    "contrail-go",
    "Contrail · Go runtime",
    [
        ts("Goroutines", [('sum(go_goroutines{job="api"})', "goroutines")]),
        ts("CPU (cores)", [(f'sum(rate(process_cpu_seconds_total{{job="api"}}[{R}]))', "cpu")]),
        ts("Heap in use", [('sum(go_memstats_heap_inuse_bytes{job="api"})', "heap in use"), ('sum(go_memstats_heap_alloc_bytes{job="api"})', "heap alloc")], "bytes"),
        ts("GC pause (max of quantiles)", [('max(go_gc_duration_seconds{job="api"})', "gc pause")], "s"),
    ],
    "Go runtime and process metrics of the API.",
)

k6 = dashboard(
    "contrail-k6",
    "Contrail · Load test (k6)",
    [
        stat("Virtual users", "sum(k6_vus)"),
        stat("Requests / s", f"sum(rate(k6_http_reqs_total[{R}]))", "reqps"),
        stat("Failed requests", f'sum(rate(k6_http_reqs_total{{expected_response="false"}}[{R}])) / clamp_min(sum(rate(k6_http_reqs_total[{R}])), 1e-9)', "percentunit", red_from=0.01),
        stat("p95 (client side)", f"histogram_quantile(0.95, sum by (le) (rate(k6_http_req_duration_milliseconds_bucket[{R}])))", "ms"),
        ts("Virtual users vs requests / s", [("sum(k6_vus)", "VUs"), (f"sum(rate(k6_http_reqs_total[{R}]))", "req/s")], w=24),
        ts("Client-side latency by endpoint (p95)", [(f"histogram_quantile(0.95, sum by (le, name) (rate(k6_http_req_duration_milliseconds_bucket[{R}])))", "{{name}}")], "ms"),
        ts("Client vs server p95", [
            (f"histogram_quantile(0.95, sum by (le) (rate(k6_http_req_duration_milliseconds_bucket[{R}])))", "k6 (client, incl. network)"),
            (f"histogram_quantile(0.95, sum by (le) (rate(contrail_http_request_duration_seconds_bucket[{R}]))) * 1000", "API (server)"),
        ], "ms", desc="The gap is time outside the handler: network, queuing, and k6 itself on the same laptop."),
        ts("Checks", [(f"sum by (check) (rate(k6_checks_total[{R}]))", "{{check}}")], "ops", w=24),
    ],
    "Live results pushed by k6 over OTLP, next to the API's own latency.",
)

live = dashboard(
    "contrail-live",
    "Contrail · Live ingestion",
    [
        stat("Staleness", "time() - max(contrail_poller_last_success_timestamp_seconds)", "s",
             desc="Seconds since the last successful poll. Over 180 s the API reports 'delayed'.", red_from=180),
        stat("Aircraft (last poll)", "sum(contrail_poller_aircraft)"),
        stat("Next delay", "max(contrail_poller_next_delay_seconds)", "s", desc="The wait pacing chose last: rises on errors and rate limits."),
        stat("Lock held", "max(contrail_poller_lock_held)", desc="1 = this poller holds the advisory lock (only one may poll)."),
        ts("Polls by outcome", [(f"sum by (status) (increase(contrail_poller_polls_total[{R}]))", "{{status}}")],
           colours={"ok": "green", "rate_limited": "orange", "error": "red"}),
        ts("Poll duration (fetch + write)", quantiles("contrail_poller_poll_duration_seconds", "source"), "s"),
        ts("Rows written / s", [(f"sum by (table) (rate(contrail_poller_rows_written_total[{R}]))", "{{table}}")], "rowsps"),
        ts("Dropped states / s", [(f"sum by (reason) (rate(contrail_poller_states_dropped_total[{R}]))", "{{reason}}")], "ops",
           desc="States not stored: invalid (bad address or coordinates) or no_partition (no partition for their day)."),
        ts("Aircraft per poll", [("sum by (source) (contrail_poller_aircraft)", "{{source}}")]),
        ts("Partitions", [("max(contrail_poller_partitions)", "positions partitions")],
           desc="Should stay at retention days + 2 (today and tomorrow are created ahead)."),
        ts("Credits remaining", [("sum by (source) (contrail_poller_credits_remaining)", "{{source}}")],
           desc="OpenSky: from its X-Rate-Limit-Remaining header. adsb.lol: our own count of today's requests. Pacing spreads these over the rest of the UTC day."),
        ts("Upstream requests by status", [(f"sum by (source, code) (increase(contrail_poller_upstream_requests_total[{R}]))", "{{source}} {{code}}")], stack=True,
           desc="Every HTTP call to OpenSky or adsb.lol. 429 = rate limited, error = network failure."),
        ts("Privacy drops / s", [(f"sum by (reason) (rate(contrail_poller_privacy_dropped_total[{R}]))", "{{reason}}")], "ops",
           desc="Aircraft not stored because their owners opted out: pia, ladd (FAA programmes) or optout (local file)."),
        stat("Privacy list age", "time() - max(contrail_poller_privacy_list_updated_timestamp_seconds)", "s",
             desc="Since the PIA/LADD lists were last refreshed from adsb.lol (OpenSky only). Empty when the lists aren't used."),
        stat("Privacy list entries", "sum(contrail_poller_privacy_list_size)",
             desc="Aircraft on the PIA and LADD lists."),
        stat("Stream clients", "sum(contrail_live_stream_clients)",
             desc="Browsers connected to /live/stream (SSE) right now."),
        ts("Stream events / s", [(f"sum by (event) (rate(contrail_live_stream_events_total[{R}]))", "{{event}}")], "ops",
           desc="Events pushed to all clients: one status and one snapshot per poll per client."),
        ts("Stream hub refreshes", [(f"sum by (trigger) (increase(contrail_live_stream_refresh_total[{R}]))", "{{trigger}}")], stack=True,
           desc="Database reads by the hub: notify (a poll committed), timer (safety refresh), reconnect, startup. One read serves every client."),
        ts("Stream drops and reconnects", [
               (f"sum(increase(contrail_live_stream_dropped_total[{R}]))", "slow clients dropped"),
               (f"sum(increase(contrail_live_stream_listen_reconnects_total[{R}]))", "LISTEN reconnects")],
           desc="Dropped: a client that couldn't keep up (it reconnects). Reconnects: the hub's LISTEN connection was lost."),
        ts("Recorder writes", [(f"sum by (result) (increase(contrail_poller_recorded_snapshots_total[{R}]))", "{{result}}")],
           desc="Snapshots saved for recorded replay (LIVE_RECORD=true)."),
    ],
    "The live-ingestion poller: health, pacing, write volume and retention.",
    time_from="now-1h",
)

OUT.mkdir(exist_ok=True)
for name, d in {
    "api-overview": api_overview,
    "data-cache": data_cache,
    "db-pool": db_pool,
    "go-runtime": go_runtime,
    "k6-load-test": k6,
    "live-ingestion": live,
}.items():
    (OUT / f"{name}.json").write_text(json.dumps(d, indent=2) + "\n", encoding="utf-8", newline="\n")
    print("wrote", name)
