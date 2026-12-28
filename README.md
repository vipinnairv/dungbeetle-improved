# Zerodha DungBeetle, Improved

This is an unofficial, modified copy of [DungBeetle](https://github.com/zerodha/dungbeetle) by Zerodha Technology. Zerodha made the original and has no part in the changes here. Both are under the MIT license.

DungBeetle runs heavy SQL reports in the background. Your app asks for a report and gets a job ID straight away. The query waits its turn in a queue, runs, and its output is saved as a table in a separate results database. People can then open, filter and download the report without touching the main database again.

This copy fixes ten bugs and adds ten features. Saving a report of 2,00,000 rows came down from 21.2 seconds to 0.7 in our tests.

![Time to save a report of 2,00,000 rows, before and after](docs/charts/save_time_200k.png)

Read [WHATS_NEW.md](WHATS_NEW.md) for every change with before and after examples.

## Why use it

Suppose 50 people open a ledger report at 10 in the morning. If the app runs all 50 queries at once, the main database slows down for everyone, including the people passing entries. With DungBeetle in between, you decide that only 5 run at a time. The other 45 wait in the queue, and the database stays usable.

```mermaid
flowchart LR
    A[Your app] -->|asks for a report| B[Your backend]
    B -->|queues a job| C[DungBeetle]
    C <-->|queue and status| D[(Redis)]
    C -->|runs the query, read only| E[(Main database)]
    C -->|saves the output| F[(Results database)]
    B -->|JSON or CSV| A
    C -.->|report is ready| B
```

It suits an app with a large SQL database and reports that take more than a few seconds. For a handful of users and small tables, a scheduled script is simpler and cheaper to run.

It works only with SQL databases: MySQL, MariaDB, PostgreSQL and ClickHouse as sources, and MySQL, MariaDB or PostgreSQL for results. It can't read Excel files, and it can't query Firestore.

## Quick start

You need Go 1.26 or later, Redis, a source database and a results database.

```shell
go build -o dungbeetle ./cmd
./dungbeetle --new-config
```

That creates `config.toml`. Fill in the database logins and add an API key:

```toml
[app.api_keys]
my_app = "paste-a-long-random-key-here"
```

Write a report in `sql/reports.sql`. The placeholder is `?` for MySQL and `$1`, `$2` for PostgreSQL.

```sql
-- name: ledger_summary
-- db: my_db
-- queue: reports
-- concurrency: 5
-- timeout: 2m
SELECT account, SUM(debit) AS debit, SUM(credit) AS credit
FROM ledger
WHERE posting_date BETWEEN ? AND ?
GROUP BY account;
```

Start the server and run the report.

```shell
./dungbeetle --config config.toml --sql-directory ./sql

export KEY=paste-a-long-random-key-here

curl -X POST localhost:6060/tasks/ledger_summary/jobs \
  -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{"job_id": "ledger_nov", "args": ["2026-11-01", "2026-11-30"]}'

curl localhost:6060/jobs/ledger_nov -H "Authorization: Bearer $KEY"

curl "localhost:6060/jobs/ledger_nov/results?format=csv" \
  -H "Authorization: Bearer $KEY" -o ledger_nov.csv
```

## What happens to a job

```mermaid
stateDiagram-v2
    [*] --> PENDING: queued
    PENDING --> STARTED: a worker picks it up
    STARTED --> SUCCESS: results saved
    STARTED --> FAILURE: error, time limit or canceled
    PENDING --> FAILURE: canceled
    STARTED --> RETRY: failed, retries left
    RETRY --> STARTED
    SUCCESS --> [*]: results deleted after the TTL
```

## A complete example

[examples/budget-vs-actual](examples/budget-vs-actual) has a small Budget Vs Actual report. It reads a ledger in the layout of ERPNext's GL Entry table, compares it with a budget CSV, and prints this:

```
Project     Account               Budget        Actual       Balance    Used
Project A   Consultants       350,000.00    375,000.00    -25,000.00    107%
Project A   Travel            120,000.00    100,000.00     20,000.00     83%
Project B   Events            150,000.00    101,399.99     48,600.01     68%
Project B   Travel             25,000.00          0.00     25,000.00      0%
```

The data is made up. Its [README](examples/budget-vs-actual/README.md) has the steps.

## Keeping it safe

- Set API keys, and don't open the port to the internet even then. Keep the key in your backend. A key inside a web page can be read by anyone who opens the page.
- Any valid key can read any job. If your app has several clients, your backend has to check which client a job belongs to.
- Give DungBeetle a database login that can only read, preferably on a replica.
- Use HTTPS (through nginx or similar) if the backend is on another machine.
- The audit log and the results tables hold real financial data. Restrict who can open them.

## Tests

```shell
go test ./...                       # needs no databases
python3 tests/e2e.py ./dungbeetle   # needs PostgreSQL, MySQL or MariaDB, and Redis
```

The second one starts the real program and checks 20 things, from rounding to canceling. The top of [tests/e2e.py](tests/e2e.py) lists the settings it needs. Use test databases for it.

## Known limits

- The duplicate check is within one server. If two servers get the same job ID at the same instant, both may accept it.
- If a server crashes while running a report, that job ID stays locked till its status expires. Cancel it with `purge=true` to free it.
- MySQL carries on with a query for a while after DungBeetle gives up on it. Set `max_execution_time` (`max_statement_time` in MariaDB) for that login as well.
- When PostgreSQL amounts without a fixed number of decimals go into MySQL, they're kept to 9 decimals.
- ClickHouse and the Dockerfile haven't been tested with these changes.

## Files

| Path | What's in it |
|---|---|
| [WHATS_NEW.md](WHATS_NEW.md) | Every change, with examples and charts |
| [docs/API.md](docs/API.md) | All the API calls and SQL tags |
| [docs/ORIGINAL_README.md](docs/ORIGINAL_README.md) | Zerodha's own README, unchanged |
| [examples/budget-vs-actual](examples/budget-vs-actual) | The working example |
| [docs/data](docs/data) | Measurements behind the charts |

The first commit is Zerodha's code exactly as it was, so `git diff` against it shows everything that was changed.

## License

MIT. Copyright of the original is with Zerodha Technology Pvt. Ltd. Keep the [LICENSE](LICENSE) file with any copy you share.
