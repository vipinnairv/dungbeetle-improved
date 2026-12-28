# Budget Vs Actual example

A small report that reads actuals from a ledger and compares them with `budget.csv`. All the data is made up.

| File | Purpose |
|---|---|
| `sample_data.sql` | A tiny ledger in the layout of ERPNext's GL Entry table |
| `sql/bva.sql` | The report query |
| `budget.csv` | The budget |
| `config.toml` | Settings for DungBeetle |
| `bva.py` | Queues the report, waits, and compares it with the budget |

## Try it

Use a test database. `sample_data.sql` deletes any table named `tabGL Entry` before creating its own, so **never run it on a real ERPNext database**.

1. Load the sample ledger: `mysql test_db < sample_data.sql`
2. Put your logins and a long random key in `config.toml`. `[db.erpnext]` should point to the test database.
3. From this folder, start the server: `../../dungbeetle --config config.toml --sql-directory ./sql`
4. In another window:

```shell
export DUNGBEETLE_KEY=the-key-from-config
python3 bva.py "Demo Company" 2026-04-01 2026-05-31
```

Project A's consultants come to 107% of the budget. The cancelled entry GL-008 and the one of another company are left out.

## With a real ERPNext

Skip step 1. Ask your IT team for a login that can only read, preferably on a replica, and change the company, dates and `budget.csv`. The query uses standard ERPNext fields, but test the figures against your own General Ledger report before relying on them.
