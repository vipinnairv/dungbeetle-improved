#!/usr/bin/env python3
"""End to end tests. They start the real DungBeetle binary against a real
PostgreSQL, MySQL / MariaDB and Redis. Only the Python standard library is used.

    python3 tests/e2e.py ./dungbeetle

The databases are taken from these variables. They should be test databases,
as the tests create and drop tables in them.

    PG_SRC, PG_RES      e.g. postgres://user:pass@127.0.0.1:5432/db?sslmode=disable
    MY_SRC, MY_RES      e.g. user:pass@tcp(127.0.0.1:3306)/db?parseTime=true
    REDIS               e.g. 127.0.0.1:6379 (database 9 is used)
"""
import hashlib, hmac, http.server, json, os, re, signal, socket, subprocess, sys, tempfile, threading, time
import urllib.error, urllib.request

BIN = os.path.abspath(sys.argv[1])
PG_SRC, PG_RES = os.environ["PG_SRC"], os.environ["PG_RES"]
MY_SRC, MY_RES = os.environ["MY_SRC"], os.environ["MY_RES"]
REDIS = os.environ.get("REDIS", "127.0.0.1:6379")
KEY = "e2e-test-key-0123456789"
DIR = tempfile.mkdtemp(prefix="dungbeetle-e2e-")
RUN = str(int(time.time()))

PG_SQL = """
-- name: money
SELECT 1234.56::numeric AS amt, 1234.56::float8 AS dbl, true AS ok, now() AS ts;

-- name: slow
-- queue: slow
-- concurrency: 1
SELECT pg_sleep($1::text::float8)::text AS done;

-- name: quick
-- queue: slow
SELECT 1 AS a;

-- name: limited
-- timeout: 1s
SELECT pg_sleep(20)::text AS done;

-- name: many
SELECT i AS id, 'Voucher ' || i AS remarks FROM generate_series(1, 2500) i ORDER BY i;

-- name: maybe_fails
SELECT i, 10 / ($1::text::int - i) AS x FROM generate_series(1, 3) i;

-- name: changing
-- raw: 1
SELECT * FROM e2e_changing;
"""
MY_SQL = """
-- name: money
SELECT CAST(1234.56 AS DOUBLE) AS dbl, CAST(18446744073709551615 AS UNSIGNED) AS big, 'x' AS txt;

-- name: many
SELECT seq AS id, CONCAT('Voucher ', seq) AS remarks FROM seq_1_to_2500;
"""


def config(name, res, src, extra=""):
    q = "".join(f'''
[job_queue.{s}]
type = "redis"
addresses = ["{REDIS}"]
password = ""
db = 9
max_idle = 5
dial_timeout = "1s"
read_timeout = "3s"
write_timeout = "3s"
expiry = "600s"
meta_expiry = "3600s"
''' for s in ("broker", "state"))
    path = f"{DIR}/{name}.toml"
    with open(path, "w") as f:
        f.write(f'''[app]
log_level = "ERROR"
default_job_ttl = "1h"
{extra}
{q}
[results.res]
type = "{res[0]}"
dsn = "{res[1]}"
max_idle = 5
max_active = 20
connect_timeout = "10s"
results_table = "results_%s"
[db.src]
type = "{src[0]}"
dsn = "{src[1]}"
max_idle = 5
max_active = 20
connect_timeout = "10s"
''')
    return path


class Server:
    def __init__(self, conf, sql, queue="default"):
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            self.port = s.getsockname()[1]
        d = tempfile.mkdtemp(dir=DIR)
        with open(d + "/q.sql", "w") as f:
            f.write(sql)
        self.p = subprocess.Popen([BIN, "--config", conf, "--sql-directory", d, "--server", f"127.0.0.1:{self.port}",
                                   "--queue", queue], stdout=open(d + "/log", "w"), stderr=subprocess.STDOUT)
        for _ in range(100):
            try:
                socket.create_connection(("127.0.0.1", self.port), 1).close()
                return
            except OSError:
                time.sleep(0.1)
        raise SystemExit("server didn't start: " + open(d + "/log").read())

    def req(self, method, path, body=None, headers=None, raw=False):
        h = {"Authorization": "Bearer " + KEY, "Content-Type": "application/json", **(headers or {})}
        r = urllib.request.Request(f"http://127.0.0.1:{self.port}{path}", method=method, headers=h,
                                   data=json.dumps(body).encode() if body is not None else None)
        try:
            with urllib.request.urlopen(r, timeout=30) as resp:
                b = resp.read().decode()
                return resp.status, (b if raw else json.loads(b).get("data"))
        except urllib.error.HTTPError as e:
            return e.code, e.read().decode()

    def post(self, task, job, *args, **kw):
        return self.req("POST", f"/tasks/{task}/jobs", {"job_id": job, "args": list(args), **kw})

    def wait(self, job, secs=30):
        end = time.time() + secs
        while time.time() < end:
            code, d = self.req("GET", f"/jobs/{job}")
            if code == 200 and d["state"] in ("SUCCESS", "FAILURE"):
                return d
            time.sleep(0.1)
        return {"state": "TIMEOUT"}

    def rows(self, job, q=""):
        code, d = self.req("GET", f"/jobs/{job}/results{q}")
        return d["rows"] if code == 200 else None

    def stop(self):
        self.p.send_signal(signal.SIGTERM)
        self.p.wait()


results = []


def check(name, ok, info=""):
    results.append(bool(ok))
    print(("PASS  " if ok else "FAIL  ") + name + ("" if ok else f"   ({info})"), flush=True)


def attempt(name, fn):
    try:
        r = fn()
        ok, info = r if isinstance(r, tuple) else (r, "")
    except Exception as e:
        ok, info = False, repr(e)
    check(name, ok, str(info)[:200])


def j(name):
    return f"e2e_{name}_{RUN}"


hooks = []


class Hook(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        b = self.rfile.read(int(self.headers["Content-Length"]))
        good = "sha256=" + hmac.new(b"hook-secret", b, hashlib.sha256).hexdigest() == self.headers["X-DungBeetle-Signature"]
        hooks.append((json.loads(b), good))
        self.send_response(204)
        self.end_headers()

    def log_message(self, *a):
        pass


hook = http.server.HTTPServer(("127.0.0.1", 0), Hook)
threading.Thread(target=hook.serve_forever, daemon=True).start()

extra = f'''cleanup_interval = "1s"
callback_url = "http://127.0.0.1:{hook.server_port}/done"
callback_secret = "hook-secret"
audit_log = "{DIR}/audit.log"
[app.api_keys]
bva = "{KEY}"
'''
pg, my = ("postgres", PG_RES), ("mysql", MY_RES)


def psql(q):
    return subprocess.run(["psql", PG_SRC, "-qtAc", q], check=True, capture_output=True, text=True).stdout.strip()


psql("DROP TABLE IF EXISTS e2e_changing; CREATE TABLE e2e_changing AS SELECT 1 AS a")

# --- PostgreSQL results -----------------------------------------------------
conf = config("pg", pg, ("postgres", PG_SRC), extra)
s, s2 = Server(conf, PG_SQL), Server(conf, PG_SQL)


def t():
    code, _ = s.req("GET", "/tasks", headers={"Authorization": "Bearer wrong"})
    return code == 401 and s.req("GET", "/health", headers={"Authorization": ""})[0] == 200, code
attempt("API key is needed, except for /health", t)


def t():
    d, full = s.req("GET", "/tasks")[1], s.req("GET", "/tasks?sql=true")[1]
    return "raw" not in d["money"] and "SELECT" in full["money"]["raw"], d
attempt("/tasks hides the SQL unless asked for", t)


def t():
    s.post("money", j("pg"))
    s.wait(j("pg"))
    r = s.rows(j("pg"))[0]
    return r["amt"] == 1234.56 and r["dbl"] == 1234.56 and r["ok"] is True, r
attempt("PostgreSQL: amounts and booleans keep their type", t)


def t():
    s.post("many", j("many"))
    s.wait(j("many"))
    code, d = s.req("GET", f"/jobs/{j('many')}/results?limit=100&offset=2450")
    csv = s.req("GET", f"/jobs/{j('many')}/results?format=csv", raw=True)[1].splitlines()
    return (d["rows"][0]["id"] == 2451 and len(d["rows"]) == 50 and not d["has_more"]
            and len(csv) == 2501 and csv[-1] == "2500,Voucher 2500"), (len(csv), csv[-1])
attempt("PostgreSQL: results as JSON pages and as CSV", t)


def t():
    s.post("slow", j("blk"), "2")
    time.sleep(0.5)
    a, b = s.post("quick", j("dup"))[0], s.post("quick", j("dup"))[0]
    return a == 200 and b == 409, (a, b)
attempt("A job ID that's still waiting can't be queued again", t)


def t():
    s.post("quick", j("cx"))
    s.req("DELETE", f"/jobs/{j('cx')}")
    now = s.wait(j("cx"), 1)
    s.wait(j("dup"))
    time.sleep(1.5)
    return "canceled" in now.get("error", "") and s.rows(j("cx")) is None and s.wait(j("cx"))["state"] == "FAILURE", now
attempt("A job canceled while waiting never runs", t)


def t():
    s.post("slow", j("far"), "15")
    time.sleep(1)
    t0, other = time.time(), None
    # Two servers share the queue. Ask both, so that one of them isn't the one running the job.
    n = int(psql("SELECT count(*) FROM pg_stat_activity WHERE query LIKE 'SELECT pg_sleep%' AND state = 'active'"))
    pids = {x.port: x for x in (s, s2)}
    owner = [p for p, x in pids.items() if 'dbtl_jobs_running{task_name="slow"} 1' in x.req("GET", "/metrics", raw=True)[1]]
    other = [x for p, x in pids.items() if p not in owner][0]
    other.req("DELETE", f"/jobs/{j('far')}")
    d = other.wait(j("far"), 6)
    left = int(psql("SELECT count(*) FROM pg_stat_activity WHERE query LIKE 'SELECT pg_sleep%' AND state = 'active'"))
    return n == 1 and len(owner) == 1 and d["state"] == "FAILURE" and left == 0 and time.time() - t0 < 6, (n, owner, d, left)
attempt("A running job can be canceled through another server", t)


def t():
    t0 = time.time()
    s.post("limited", j("lim"))
    d = s.wait(j("lim"), 8)
    return "time limit of 1s" in d.get("error", "") and time.time() - t0 < 5, d
attempt("A query is stopped at its time limit", t)


def t():
    s.post("maybe_fails", j("keep"), "9")
    s.wait(j("keep"))
    before = s.rows(j("keep"))
    s.post("maybe_fails", j("keep"), "2")
    time.sleep(1)
    return s.wait(j("keep"))["state"] == "FAILURE" and before and s.rows(j("keep")) == before, before
attempt("PostgreSQL: a failed run keeps the last good results", t)


def t():
    s.post("changing", j("c1"))
    a = s.wait(j("c1"))["state"]
    psql("ALTER TABLE e2e_changing ADD COLUMN b text DEFAULT 'new'")
    for i in range(2, 5):       # Any of the two servers may run it.
        s.post("changing", j(f"c{i}"))
        d = s.wait(j(f"c{i}"))
        if d["state"] != "SUCCESS" or s.rows(j(f"c{i}")) != [{"a": 1, "b": "new"}]:
            return False, d
    return a == "SUCCESS", a
attempt("A new column in the source table needs no restart", t)


def t():
    s.post("quick", j("ttl"), ttl=2)
    s.wait(j("ttl"))
    a = s.rows(j("ttl"))
    time.sleep(4.5)
    return a == [{"a": 1}] and s.rows(j("ttl")) is None and s.rows(j("pg")) is not None, a
attempt("Expired results are deleted, others stay", t)


def t():
    code, _ = s.req("DELETE", f"/jobs/{j('pg')}?purge=true")
    return code == 200 and s.rows(j("pg")) is None and s.req("GET", f"/jobs/{j('pg')}")[0] == 404, code
attempt("purge=true deletes the results and the status", t)


def t():
    time.sleep(0.5)
    h = {b["job_id"]: (b, good) for b, good in hooks}
    ok, bad = h[j("many")], h[j("lim")]
    return ok[1] and bad[1] and ok[0]["state"] == "SUCCESS" and ok[0]["count"] == 2500 and bad[0]["state"] == "FAILURE", (ok, bad)
attempt("Signed callback on success and on failure", t)


def t():
    s.req("POST", "/tasks/quick/jobs", {"job_id": j("aud"), "args": []}, {"X-Requested-By": "vipin"})
    log = [json.loads(x) for x in open(DIR + "/audit.log")]
    e = [x for x in log if x.get("job_id") == j("aud")][0]
    return (e["action"], e["app"], e["user"], e["task"]) == ("queue", "bva", "vipin", "quick") and KEY not in open(DIR + "/audit.log").read(), e
attempt("Audit log has the app, user, report and time", t)
s2.stop()


def t():
    global s
    s.post("slow", j("crash"), "30")
    time.sleep(1)
    s.p.kill()
    s.p.wait()
    s = Server(conf, PG_SQL)
    blocked = s.post("quick", j("crash"))[0]
    s.req("DELETE", f"/jobs/{j('crash')}?purge=true")
    freed = s.post("quick", j("crash"))[0]
    return (blocked, freed) == (409, 200) and s.wait(j("crash"))["state"] == "SUCCESS", (blocked, freed)
attempt("After a crash, purge=true frees the job ID", t)
s.stop()

# --- MySQL / MariaDB results ------------------------------------------------
s = Server(config("my", my, ("mysql", MY_SRC), extra), MY_SQL, "my")


def t():
    s.post("money", j("my"))
    s.wait(j("my"))
    r = s.rows(j("my"))[0]
    return r["dbl"] == 1234.56 and r["big"] == 18446744073709551615 and r["txt"] == "x", r
attempt("MySQL: 1234.56 isn't rounded to 1235", t)


def t():
    s.post("many", j("mymany"))
    s.wait(j("mymany"))
    d = s.req("GET", f"/jobs/{j('mymany')}/results?limit=10&offset=2495")[1]
    return [r["id"] for r in d["rows"]] == [2496, 2497, 2498, 2499, 2500], d
attempt("MySQL: batches write every row, in order", t)
s.stop()

s = Server(config("mix", my, ("postgres", PG_SRC), extra), PG_SQL, "mix")


def t():
    s.post("money", j("mix"))
    s.wait(j("mix"))
    r = s.rows(j("mix"))[0]
    return r["amt"] == 1234.56 and r["dbl"] == 1234.56, r
attempt("PostgreSQL to MySQL: amounts keep their paise", t)


def t():
    s.post("maybe_fails", j("keepmy"), "9")
    s.wait(j("keepmy"))
    before = s.rows(j("keepmy"))
    s.post("maybe_fails", j("keepmy"), "2")
    time.sleep(1)
    return s.wait(j("keepmy"))["state"] == "FAILURE" and before and s.rows(j("keepmy")) == before, before
attempt("MySQL: a failed run keeps the last good results", t)
s.stop()

# --- Startup ----------------------------------------------------------------
bad = config("bad", ("postgres", "postgres://x:x@127.0.0.1:1/x?sslmode=disable"), ("postgres", PG_SRC))
code = subprocess.run([BIN, "--config", bad, "--sql-directory", DIR], capture_output=True).returncode
check("A failed start exits with an error code", code != 0, code)

psql("DROP TABLE e2e_changing")
print(f"\n{sum(results)} of {len(results)} passed")
sys.exit(0 if all(results) else 1)
