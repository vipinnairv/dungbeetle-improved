# What's new

Everything here was compared with Zerodha's master branch as downloaded in December 2026. Each bug was first reproduced on the original program and then checked again after the fix, on PostgreSQL 16 and MariaDB 10.11.

## At a glance

| Situation | Original | Improved |
|---|---|---|
| Saving 2,00,000 rows, PostgreSQL | 21.2 sec | 0.7 sec |
| Saving 2,00,000 rows, MariaDB | 19.5 sec | 1.3 sec |
| 1234.56 in a `DOUBLE` column, saved to MySQL | 1235 | 1234.56 |
| Cancel a job that's waiting | It still runs | It never runs |
| Send the same job ID again while it waits | Queued twice | Refused with a 409 |
| Old results | Stay forever | Deleted after the time you set |
| Reading a report | Your app connects to the results database | JSON or CSV from the API |
| Who can use the API | Anyone who can reach it | Apps with a key |

## Speed

The original sends rows to the results database one at a time. This version streams them with `COPY` on PostgreSQL and sends up to 500 rows at a time on MySQL.

![Time by report size](docs/charts/save_time_by_size.png)

| Rows | PostgreSQL before | after | MariaDB before | after |
|---:|---:|---:|---:|---:|
| 1,000 | 0.13 sec | 0.01 sec | 0.13 sec | 0.02 sec |
| 10,000 | 1.1 sec | 0.04 sec | 1.1 sec | 0.09 sec |
| 50,000 | 5.3 sec | 0.2 sec | 5.1 sec | 0.3 sec |
| 1,00,000 | 10.8 sec | 0.4 sec | 10.9 sec | 0.6 sec |
| 2,00,000 | 21.2 sec | 0.7 sec | 19.5 sec | 1.3 sec |

These are medians of three runs of a simple ten column query, with everything on one small two core machine. Your figures will differ. If the query itself takes a minute, that minute stays. Debit and credit totals of the 2,00,000 rows matched the source to the last paisa on both databases.

## Bugs fixed

### 1. Amounts were rounded off in MySQL

A plain `DECIMAL` column in MySQL has no decimal places. The original created one for every `DOUBLE` or `FLOAT` column, and for PostgreSQL `NUMERIC` amounts without a fixed scale.

```
Source amount     Original saved     Improved saves
1234.56           1235               1234.56
```

Fixed `DECIMAL(12,2)` type columns were always fine.

### 2. Canceled jobs still ran

If you canceled a job before its turn came, the API said it was canceled, but the query ran anyway and its results were saved. Now it's skipped.

### 3. The same job could be queued twice

The original only checked for jobs that were running. A user who clicked "Generate" three times while the queue was busy got three jobs, all writing to the same table. Now the second click gets this:

```json
{"status": "error", "message": "a job with this ID is already waiting or running: 'ledger_nov'", "data": null}
```

### 4. A changed table broke the report till a restart

The columns of a report were remembered from its first run. Add a column to the source table, and a `SELECT *` report failed with "got 6 parameters but the statement requires 5". The columns are now read on every run.

### 5. A failed run wiped out the last good report

Running a job ID again deleted the earlier results first. If the new run then failed, you were left with an empty table. The new results now replace the old ones only when they're complete.

### 6. Failure to start looked like success

When the program couldn't reach a database it closed with exit code 0, which means "all fine". Tools like systemd or Docker, if told to restart only on failure, left it stopped. It now closes with 1.

### 7. Wrong results lifetime

The TTL was converted to seconds twice, and the result was too large to store. It did no harm earlier because nothing used the TTL.

### 8. Yes/no and time zone columns became text

PostgreSQL `BOOLEAN` and `TIMESTAMPTZ` columns, and unsigned numbers from MySQL, were saved as text. They now keep a proper type, so you can filter and sort on them.

### 9. The `concurrency` tag was ignored

Zerodha's sample files use `-- concurrency: 5`, but the program only read `-- conc: 5`. Both work now, and setting it on one query is enough for the whole queue. Two different values for one queue give a clear error.

### 10. The Dockerfile couldn't build

It used Go 1.21, while the code needs 1.26. It also put the SQL files in the wrong place, and the server listened on an address that can't be reached from outside the container. All three are corrected, though we had no Docker to test it with.

## Features added

### API keys

One key for each app. Requests without a valid key get a 401.

```toml
[app.api_keys]
bva = "a-long-random-key"
payroll = "another-long-random-key"
```

`/health` needs no key, so monitoring tools can use it. If you don't set any keys, the API stays open like before and the log has a warning.

### Reports as JSON or CSV

Your app no longer needs a login to the results database.

```shell
curl "localhost:6060/jobs/ledger_nov/results?limit=2" -H "Authorization: Bearer $KEY"
```

```json
{
  "status": "success",
  "data": {
    "columns": ["account", "debit", "credit"],
    "rows": [
      {"account": "Rent", "debit": 150000.00, "credit": 0.00},
      {"account": "Travel", "debit": 42500.50, "credit": 3750.75}
    ],
    "limit": 2, "offset": 0, "has_more": true
  }
}
```

Add `?format=csv` to get the whole report as a CSV file.

### Old results get deleted

```toml
[app]
default_job_ttl = "24h"
cleanup_interval = "10m"
```

![Tables left in the results database](docs/charts/leftover_tables.png)

It deletes only the tables it has recorded in `dungbeetle_results`. Any other table in that database is left alone.

### Time limit on queries

Set `query_timeout` for all reports, or a tag for one of them.

```sql
-- name: big_report
-- timeout: 5m
```

After that the job fails with "the query took longer than the time limit of 5m0s".

### A message when the report is ready

Set `callback_url` and DungBeetle calls your app when a job finishes, so you don't have to keep asking.

```json
{"job_id": "ledger_nov", "task": "ledger_summary", "state": "SUCCESS", "count": 84, "error": ""}
```

It tries three times. With a `callback_secret`, the `X-DungBeetle-Signature` header lets your app confirm who sent it.

### Audit log

One line for every report queued, canceled or downloaded, and for every wrong key. This is an actual line from the Budget Vs Actual example, without the port and the extra digits of the time:

```json
{"time":"2026-12-28T12:54:24+05:30","action":"queue","app":"bva","user":"vipin","remote":"127.0.0.1","job_id":"bva_demo-company_2026-04-01_2026-05-31","task":"bva_actuals","args":["Demo Company","2026-04-01","2026-05-31"],"ok":true}
```

`app` comes from the key. `user` is whatever your backend sends in the `X-Requested-By` header, so it's as reliable as your backend.

### Cancel through any server

With several servers sharing a queue, a running report could be stopped only through the server that was running it. Now any of them will do, within about a second.

### Purge deletes the data

`DELETE /jobs/{id}?purge=true` used to leave the results table behind. It now removes the table and the status.

### SQL is hidden by default

`GET /tasks` listed the full SQL of every report. Now you have to ask for it with `?sql=true`.

### Clearer error codes

An unknown report or job gives 404 and a duplicate gives 409. Most of these were 500 earlier.

## Before you upgrade

1. Let the queue empty out first. Jobs queued by the old version carry a wrong TTL.
2. The results database login needs permission to create, alter and drop tables.
3. If anything reads the SQL from `/tasks`, add `?sql=true`.
4. Check `default_job_ttl` before you set `cleanup_interval`. The old sample had 60 seconds, which would delete reports after a minute.
5. Increase `expiry` under `[job_queue.state]`. The old sample had 30 seconds, after which a job's status disappears. The new one has 24 hours.
6. Results saved by the old version aren't in the new list, so the API can't show them and cleanup won't delete them. Remove those tables yourself.
