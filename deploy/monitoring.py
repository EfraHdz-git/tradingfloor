"""Create TradingBud's Cloud Monitoring setup: log metrics, email channel, uptime check, alerts, dashboard.

Run once with an access token in GTOKEN (it skips channels, policies and dashboards that exist):
    GTOKEN=$(gcloud auth print-access-token) python deploy/monitoring.py
"""
import json, os, sys, urllib.request, urllib.error
P = "codetrend-personal-tradelab"
TOK = os.environ["GTOKEN"]
EMAIL = "efraim.hernandez@codetrend.com"
SVC = 'resource.type="cloud_run_revision" AND resource.labels.service_name="tradingbud"'

def call(method, url, body=None):
    req = urllib.request.Request(url, method=method, data=None if body is None else json.dumps(body).encode(),
                                 headers={"Authorization": "Bearer " + TOK, "Content-Type": "application/json",
                                          "x-goog-user-project": P})
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read() or b"{}")

# 1. Log-based metrics.
metrics = {
 "tb_monitor_passes": ("Monitor passes", 'jsonPayload.message="monitor pass"', None),
 "tb_monitor_errors": ("Monitor passes with errors", 'jsonPayload.message="monitor pass" AND jsonPayload.errors>0', None),
 "tb_monitor_duration": ("Monitor pass duration (ms)", 'jsonPayload.message="monitor pass"', "EXTRACT(jsonPayload.duration_ms)"),
 "tb_capital_failures": ("Capital.com failed calls", 'jsonPayload.message="capital call" AND jsonPayload.failed=true', None),
 "tb_event_failures": ("Update deliveries that failed", 'jsonPayload.message=("event refused" OR "event delivery gave up")', None),
 "tb_approval_failures": ("Approved actions that failed", 'jsonPayload.message="approval failed"', None),
}
for name, (desc, flt, extractor) in metrics.items():
    body = {"name": name, "description": "TradingBud: " + desc, "filter": SVC + " AND " + flt}
    if extractor:
        body["valueExtractor"] = extractor
        body["metricDescriptor"] = {"metricKind": "DELTA", "valueType": "DISTRIBUTION", "unit": "ms"}
        body["bucketOptions"] = {"exponentialBuckets": {"numFiniteBuckets": 20, "growthFactor": 1.6, "scale": 50}}
    st, r = call("POST", f"https://logging.googleapis.com/v2/projects/{P}/metrics", body)
    print("metric", name, st, r.get("error", {}).get("message", "") if st >= 300 else "ok")

# 2. Email channel.
st, r = call("GET", f"https://monitoring.googleapis.com/v3/projects/{P}/notificationChannels")
chan = next((c["name"] for c in r.get("notificationChannels", []) if c.get("labels", {}).get("email_address") == EMAIL), None)
if not chan:
    st, r = call("POST", f"https://monitoring.googleapis.com/v3/projects/{P}/notificationChannels",
                 {"type": "email", "displayName": "TradingBud owner", "labels": {"email_address": EMAIL}})
    chan = r.get("name"); print("channel", st, chan or r)
else:
    print("channel exists", chan)

# 3. Uptime check on /readyz.
st, r = call("GET", f"https://monitoring.googleapis.com/v3/projects/{P}/uptimeCheckConfigs")
up = next((c for c in r.get("uptimeCheckConfigs", []) if c.get("displayName") == "TradingBud readyz"), None)
if not up:
    st, up = call("POST", f"https://monitoring.googleapis.com/v3/projects/{P}/uptimeCheckConfigs", {
        "displayName": "TradingBud readyz", "period": "300s", "timeout": "10s",
        "monitoredResource": {"type": "uptime_url", "labels": {"project_id": P, "host": "tradingbud.codetrend.com"}},
        "httpCheck": {"path": "/readyz", "port": 443, "useSsl": True, "validateSsl": True,
                      "acceptedResponseStatusCodes": [{"statusClass": "STATUS_CLASS_2XX"}]},
        "contentMatchers": [{"content": '"db":"ok"', "matcher": "CONTAINS_STRING"}],
        "selectedRegions": ["USA_OREGON", "USA_VIRGINIA", "USA_IOWA"]})
    print("uptime", st, up.get("name") or up)
else:
    print("uptime exists", up["name"])
check_id = up["name"].split("/")[-1] if up and "name" in up else None

# 4. Alert policies.
def lm(metric):
    return f'metric.type="logging.googleapis.com/user/{metric}" AND resource.type="cloud_run_revision"'
def threshold(name, flt, window, count, aligner="ALIGN_SUM", absent=False):
    agg = {"alignmentPeriod": window, "perSeriesAligner": aligner, "crossSeriesReducer": "REDUCE_SUM"}
    if absent:
        return {"displayName": name, "conditionAbsent": {"filter": flt, "duration": window, "aggregations": [agg]}}
    return {"displayName": name, "conditionThreshold": {"filter": flt, "comparison": "COMPARISON_GT",
            "thresholdValue": count, "duration": "0s", "aggregations": [agg]}}
policies = [
 ("TradingBud is down", threshold("readyz failing from 2+ regions",
    f'metric.type="monitoring.googleapis.com/uptime_check/check_passed" AND resource.type="uptime_url" AND metric.label.check_id="{check_id}"',
    "600s", 1, "ALIGN_NEXT_OLDER") , "The site or its database is not answering from at least two regions. Trading tools, alerts, take-profit placement and watches are down. Positions' broker-side stops and take-profits still work at Capital.com."),
 ("TradingBud monitor stopped", threshold("no monitor pass for 10 minutes", lm("tb_monitor_passes"), "600s", 0, absent=True),
  "No every-minute monitor pass in 10 minutes: alerts, automatic take-profit, breakeven rules and watches are paused. Check the Cloud Scheduler job tradingbud-monitor and the service logs."),
 ("TradingBud monitor errors", threshold("monitor errors in 3+ passes in 15 min", lm("tb_monitor_errors"), "900s", 2),
  "The monitor keeps reporting errors (often Capital.com or a user's broker connection). See logs: jsonPayload.message=\"monitor pass\" with errors>0."),
 ("Capital.com errors", threshold("5+ failed Capital.com calls in 10 min", lm("tb_capital_failures"), "600s", 4),
  "Capital.com is failing or rate-limiting TradingBud's requests. See logs: jsonPayload.message=\"capital call\"."),
 ("TradingBud updates not delivered", threshold("2+ failed deliveries in 30 min", lm("tb_event_failures"), "1800s", 1),
  "Updates to ChatGPT/Claude are failing; the user may miss take-profit, closed-position or watch messages (they remain in get_updates)."),
 ("TradingBud approved action failed", threshold("any approved action failed", lm("tb_approval_failures"), "300s", 0),
  "A trade, close or stop change approved with the passkey failed at execution. Check the position at Capital.com."),
 ("TradingBud server errors", threshold("5+ server errors in 10 min",
    'metric.type="run.googleapis.com/request_count" AND resource.type="cloud_run_revision" AND resource.label.service_name="tradingbud" AND metric.label.response_code_class="5xx"',
    "600s", 4), "Cloud Run is returning 5xx errors. See the service logs."),
]
st, r = call("GET", f"https://monitoring.googleapis.com/v3/projects/{P}/alertPolicies")
have = {p["displayName"] for p in r.get("alertPolicies", [])}
for name, cond, doc in policies:
    if name in have:
        print("policy exists", name); continue
    if name == "TradingBud is down":
        c = cond["conditionThreshold"]
        c["comparison"] = "COMPARISON_LT"; c["thresholdValue"] = 2
        c["aggregations"] = [{"alignmentPeriod": "600s", "perSeriesAligner": "ALIGN_NEXT_OLDER",
                              "crossSeriesReducer": "REDUCE_COUNT_TRUE", "groupByFields": ["resource.label.project_id"]}]
        c["duration"] = "0s"
    body = {"displayName": name, "combiner": "OR", "conditions": [cond], "notificationChannels": [chan],
            "documentation": {"content": doc, "mimeType": "text/markdown"},
            "alertStrategy": {"autoClose": "86400s"}}
    st, r2 = call("POST", f"https://monitoring.googleapis.com/v3/projects/{P}/alertPolicies", body)
    print("policy", name, st, r2.get("error", {}).get("message", "") if st >= 300 else "ok")

# 5. Dashboard.
def chart(title, flt, aligner="ALIGN_SUM", reducer="REDUCE_SUM", period="300s", kind="LINE"):
    return {"title": title, "xyChart": {"dataSets": [{"plotType": kind, "timeSeriesQuery": {"timeSeriesFilter": {
        "filter": flt, "aggregation": {"alignmentPeriod": period, "perSeriesAligner": aligner, "crossSeriesReducer": reducer}}}}]}}
run = 'resource.type="cloud_run_revision" AND resource.label.service_name="tradingbud"'
tiles = [
 chart("Monitor passes (per 5 min)", lm("tb_monitor_passes")),
 chart("Monitor pass duration p95 (ms)", lm("tb_monitor_duration"), "ALIGN_PERCENTILE_95", "REDUCE_MAX"),
 chart("Monitor passes with errors", lm("tb_monitor_errors"), kind="STACKED_BAR"),
 chart("Capital.com failed calls", lm("tb_capital_failures"), kind="STACKED_BAR"),
 chart("Update deliveries failed", lm("tb_event_failures"), kind="STACKED_BAR"),
 chart("Approved actions failed", lm("tb_approval_failures"), kind="STACKED_BAR"),
 chart("Requests by status", f'metric.type="run.googleapis.com/request_count" AND {run}', "ALIGN_RATE", "REDUCE_SUM", "60s"),
 chart("Request latency p95 (ms)", f'metric.type="run.googleapis.com/request_latencies" AND {run}', "ALIGN_PERCENTILE_95", "REDUCE_MAX", "60s"),
 chart("Memory utilization p99", f'metric.type="run.googleapis.com/container/memory/utilizations" AND {run}', "ALIGN_PERCENTILE_99", "REDUCE_MAX", "60s"),
 chart("CPU utilization p99", f'metric.type="run.googleapis.com/container/cpu/utilizations" AND {run}', "ALIGN_PERCENTILE_99", "REDUCE_MAX", "60s"),
]
st, r = call("GET", f"https://monitoring.googleapis.com/v1/projects/{P}/dashboards")
if any(d.get("displayName") == "TradingBud" for d in r.get("dashboards", [])):
    print("dashboard exists")
else:
    st, r = call("POST", f"https://monitoring.googleapis.com/v1/projects/{P}/dashboards",
                 {"displayName": "TradingBud", "gridLayout": {"columns": "2", "widgets": tiles}})
    print("dashboard", st, r.get("name") or r.get("error", {}).get("message"))
