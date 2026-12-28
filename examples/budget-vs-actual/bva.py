"""Budget Vs Actual with DungBeetle. Uses only the Python standard library.

    export DUNGBEETLE_KEY=...
    python3 bva.py "Demo Company" 2026-04-01 2026-05-31
"""
import csv
import json
import os
import sys
import time
import urllib.error
import urllib.request
from decimal import Decimal

URL = os.environ.get("DUNGBEETLE_URL", "http://127.0.0.1:6060")
KEY = os.environ["DUNGBEETLE_KEY"]


def call(method, path, body=None):
    req = urllib.request.Request(URL + path, method=method)
    req.add_header("Authorization", "Bearer " + KEY)
    req.add_header("X-Requested-By", os.environ.get("USER", "unknown"))
    if body is not None:
        req.add_header("Content-Type", "application/json")
        body = json.dumps(body).encode()
    try:
        with urllib.request.urlopen(req, body, timeout=30) as resp:
            # Decimal keeps the paise exact.
            return json.loads(resp.read(), parse_float=Decimal)["data"]
    except urllib.error.HTTPError as e:
        sys.exit(f"{e.code}: {json.loads(e.read())['message']}")


def run_report(task, job_id, args):
    call("POST", f"/tasks/{task}/jobs", {"job_id": job_id, "args": args})
    while True:
        job = call("GET", f"/jobs/{job_id}")
        if job["state"] == "FAILURE":
            sys.exit("Report failed: " + job["error"])
        if job["state"] == "SUCCESS":
            break
        time.sleep(1)

    rows, offset = [], 0
    while True:
        page = call("GET", f"/jobs/{job_id}/results?limit=5000&offset={offset}")
        rows += page["rows"]
        if not page["has_more"]:
            return rows
        offset += 5000


company, start, end = sys.argv[1:4]
job_id = f"bva_{company}_{start}_{end}".replace(" ", "-").lower()
actuals = {(r["project"], r["account"]): Decimal(r["actual"])
           for r in run_report("bva_actuals", job_id, [company, start, end])}

here = os.path.dirname(os.path.abspath(__file__))
with open(os.path.join(here, "budget.csv"), newline="") as f:
    budget = {(r["project"], r["account"]): Decimal(r["budget"]) for r in csv.DictReader(f)}

print(f"{'Project':<12}{'Account':<14}{'Budget':>14}{'Actual':>14}{'Balance':>14}{'Used':>8}")
for key in sorted(budget.keys() | actuals.keys()):
    b, a = budget.get(key, Decimal(0)), actuals.get(key, Decimal(0))
    used = f"{a / b:.0%}" if b else "n/a"
    print(f"{key[0]:<12}{key[1]:<14}{b:>14,.2f}{a:>14,.2f}{b - a:>14,.2f}{used:>8}")
