"""Control-group benchmark for airport search (docs/reports/perf-control-group.md).

Times GET /api/v1/airports?q=<term> on two APIs at once, the control and the
treatment, alternating request by request so machine noise hits both alike.
Before timing a term it checks that both return the same first page.

    python scripts/perf/airport_search.py results.json [control_port] [treatment_port]

Default ports: 18081 (control) and 18082 (treatment). The report explains
how to start the two APIs on copies of the database.
"""

import http.client
import json
import statistics
import sys
import time
import urllib.parse

TERMS = ["lhr", "kennedy", "london", "new", "tel", "king", "lon",
         "santa", "inter", "int", "port", "air", "a"]
N, WARM = 30, 5  # timed and warm-up requests per term and arm


def main():
    out_file = sys.argv[1]
    ports = {"control": int(sys.argv[2]) if len(sys.argv) > 2 else 18081,
             "treatment": int(sys.argv[3]) if len(sys.argv) > 3 else 18082}
    # One kept-alive connection per arm: the time is the request, not the TCP setup
    conns = {a: http.client.HTTPConnection("127.0.0.1", p, timeout=30) for a, p in ports.items()}

    def get(arm, term):
        c = conns[arm]
        start = time.perf_counter()
        c.request("GET", "/api/v1/airports?q=" + urllib.parse.quote(term))
        r = c.getresponse()
        body = r.read()
        ms = (time.perf_counter() - start) * 1000
        if r.status != 200:
            sys.exit(f"{arm} {term}: HTTP {r.status}")
        return ms, body

    def p95(xs):
        xs = sorted(xs)
        return xs[int(round(0.95 * (len(xs) - 1)))]

    results = {}
    for term in TERMS:
        # The change must not change the answer
        same = json.loads(get("control", term)[1])["items"] == json.loads(get("treatment", term)[1])["items"]
        for _ in range(WARM):
            get("control", term)
            get("treatment", term)
        times = {a: [] for a in ports}
        for i in range(N):
            order = ("control", "treatment") if i % 2 == 0 else ("treatment", "control")
            for a in order:
                times[a].append(get(a, term)[0])
        results[term] = {a: {"median": statistics.median(v), "p95": p95(v)} for a, v in times.items()}
        results[term]["same_results"] = same
        c, t = results[term]["control"], results[term]["treatment"]
        print(f"{term:8} control {c['median']:6.1f} / {c['p95']:6.1f}   "
              f"treatment {t['median']:6.1f} / {t['p95']:6.1f}   same={same}", flush=True)

    with open(out_file, "w") as f:
        json.dump(results, f, indent=1)


if __name__ == "__main__":
    main()
