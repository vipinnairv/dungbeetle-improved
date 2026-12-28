# API reference

Send the key as `Authorization: Bearer <key>` or `X-API-Key: <key>`. Send the name of the person in `X-Requested-By` if you want it in the audit log.

| Call | What it does |
|---|---|
| `GET /health` | Tells you the server is up. Needs no key. |
| `GET /tasks` | Lists the reports. `?sql=true` adds the SQL, `?sql=false` gives only the names. |
| `POST /tasks/{task}/jobs` | Queues a report |
| `GET /jobs/{id}` | Status of a job |
| `GET /jobs/{id}/results` | The output, as JSON or CSV |
| `DELETE /jobs/{id}` | Cancels a waiting or running job. `?purge=true` also deletes its results. |
| `GET /jobs/queue/{queue}` | Jobs waiting in a queue |
| `POST /groups` | Queues several reports together |
| `GET /groups/{id}` | Status of a group and its jobs |
| `DELETE /groups/{id}` | Cancels a group. `?purge=true` also deletes the results. |
| `GET /metrics` | Metrics for Prometheus |

## Queue a report

```json
{"job_id": "ledger_nov", "args": ["2026-11-01", "2026-11-30"], "ttl": 3600}
```

| Field | Meaning |
|---|---|
| `job_id` | Letters, digits, `-`, `_` and `:`. Made up for you if left out. Running the same ID again replaces the earlier results. With PostgreSQL, the table name including `results_` can have up to 63 characters. |
| `args` | Values for the placeholders in the SQL, in order, as strings |
| `ttl` | Seconds to keep the results, if cleanup is on |
| `queue` | Send it to a queue other than the usual one |
| `db` | Name of the source database, if the report can run on several |
| `retries` | How many times to try again after a failure |
| `eta` | When to run it, as `yyyy-mm-dd hh:mm:ss` in UTC. For 9:00 PM in India, send 15:30:00. |

## Job status

```json
{"status": "success", "data": {"job_id": "ledger_nov", "state": "SUCCESS", "count": 84, "error": ""}}
```

`state` is `PENDING`, `STARTED`, `RETRY`, `SUCCESS` or `FAILURE`. `count` is the number of rows. (Zerodha's README shows `status` and `results` here, but the program has always returned `state` and `count`.)

## Results

| Parameter | Meaning |
|---|---|
| `format` | `json` (default) or `csv` |
| `limit` | Rows to return. For JSON it's 1,000 by default and 10,000 at most. A CSV has all rows by default. |
| `offset` | Rows to skip |

Amounts are sent with all their digits. In Python, use `json.loads(text, parse_float=Decimal)` to keep them exact.

Text is sent as it is. If a report has text typed in by outsiders, be careful about opening the CSV in Excel, since a cell that starts with `=` is treated as a formula.

## Tags in SQL files

| Tag | Meaning |
|---|---|
| `-- name: x` | Name of the report. Needed for every query. |
| `-- db: a, b` | Source databases it can run on |
| `-- results: r` | Where to save the output |
| `-- queue: q` | Its queue |
| `-- concurrency: 5` | How many jobs of that queue run at a time. `conc` also works. |
| `-- timeout: 2m` | Time limit |
| `-- raw: 1` | Don't check the query at startup |

## Checking a callback in Python

```python
import hashlib, hmac

def is_genuine(body: bytes, header: str, secret: bytes) -> bool:
    expected = "sha256=" + hmac.new(secret, body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, header or "")
```

`body` has to be the raw request, before any JSON parsing.
