"""Draws the charts in this folder from the measurements in docs/data. Needs matplotlib."""
import csv
import os

import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt

HERE = os.path.dirname(os.path.abspath(__file__))
DATA = os.path.join(HERE, "..", "data")
OLD, NEW, INK, MUTED, GRID = "#f47230", "#257de0", "#191919", "#666666", "#e6e6e6"
plt.rcParams.update({"font.family": "sans-serif", "font.size": 12, "text.color": INK, "axes.edgecolor": GRID,
                     "xtick.color": MUTED, "ytick.color": MUTED, "axes.labelcolor": MUTED})


def read(name):
    with open(os.path.join(DATA, name), newline="") as f:
        return list(csv.DictReader(f))


def clean(ax, grid):
    for s in ("top", "right", "left"):
        ax.spines[s].set_visible(False)
    ax.tick_params(length=0)
    ax.grid(axis=grid, color=GRID, linewidth=1)
    ax.set_axisbelow(True)


def save(fig, name):
    fig.savefig(os.path.join(HERE, name), dpi=160, facecolor="white", bbox_inches="tight", pad_inches=0.25)


bench = read("save_time.csv")
sec = {(r["database"], r["version"], int(r["rows"])): float(r["seconds"]) for r in bench}

# 1. Bars for the largest report.
fig, ax = plt.subplots(figsize=(8.5, 3.6))
pos = {("PostgreSQL", "original"): 3.42, ("PostgreSQL", "improved"): 3.0,
       ("MariaDB", "original"): 1.92, ("MariaDB", "improved"): 1.5}
for (db, ver), y in pos.items():
    v = sec[db, ver, 200000]
    ax.barh(y, v, height=0.38, color=OLD if ver == "original" else NEW)
    ax.text(v + 0.3, y, f"{v:.1f} sec  {'Original' if ver == 'original' else 'Improved'}", va="center")
ax.set_yticks([3.21, 1.71], ["PostgreSQL", "MariaDB"], color=INK)
ax.set_xlim(0, 26)
ax.set_xlabel("Seconds (lower is better)")
ax.set_title("Time to run and save a report of 2,00,000 rows", loc="left", fontweight="bold", pad=14)
clean(ax, "x")
save(fig, "save_time_200k.png")

# 2. Time against report size.
fig, ax = plt.subplots(figsize=(8.5, 4.4))
for ver, color, label in (("original", OLD, "Original"), ("improved", NEW, "Improved")):
    xs = sorted(n for d, v, n in sec if d == "PostgreSQL" and v == ver)
    ys = [sec["PostgreSQL", ver, n] for n in xs]
    ax.plot(xs, ys, color=color, linewidth=2, marker="o", markersize=8, markeredgecolor="white", markeredgewidth=2)
    ax.annotate(f"{label}, {ys[-1]:.1f} sec", (xs[-1], ys[-1]), xytext=(12, 0), textcoords="offset points", va="center")
ax.set_xticks([10000, 50000, 100000, 200000], ["10,000", "50,000", "1,00,000", "2,00,000"])
ax.set_xlim(0, 255000)
ax.set_ylim(0, 24)
ax.set_xlabel("Rows in the report")
ax.set_ylabel("Seconds")
ax.set_title("Bigger reports gain the most time (PostgreSQL)", loc="left", fontweight="bold", pad=14)
clean(ax, "y")
save(fig, "save_time_by_size.png")

# 3. Results tables left in the database.
rows = read("leftover_tables.csv")
fig, ax = plt.subplots(figsize=(8.5, 4.2))
for ver, color, label in (("original", OLD, "Original"), ("improved", NEW, "Improved")):
    pts = [(int(r["reports_run"]), int(r["tables"])) for r in rows if r["version"] == ver]
    ax.plot(*zip(*pts), color=color, linewidth=2)
    ax.annotate(f"{label}, {pts[-1][1]} tables", pts[-1], xytext=(10, 0), textcoords="offset points", va="center")
ax.set_xlim(0, 52)
ax.set_xticks([0, 10, 20, 30, 40])
ax.set_ylim(0, 44)
ax.set_xlabel("Reports run, one every second, each kept for 8 seconds")
ax.set_ylabel("Tables in the results database")
ax.set_title("Old results no longer pile up", loc="left", fontweight="bold", pad=14)
clean(ax, "y")
save(fig, "leftover_tables.png")
