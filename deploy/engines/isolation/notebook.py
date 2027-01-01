"""Runs cells in an environment with the program for notebooks, as the runner will.

notebook.py CONTAINER PROGRAM   prints one line for each thing that it tried"""

import json
import os
import queue
import subprocess
import sys
import threading
import time

container, program = sys.argv[1], open(sys.argv[2]).read()
docker = os.environ.get("DOCKER", "docker")


def expect(good, what, detail=""):
    if not good:
        raise SystemExit(f"FAILED {what}\n{detail}")
    print("ok    " + what, flush=True)


class Notebook:
    def __init__(self, spark="sc://127.0.0.1:15002", settings={}):
        self.process = subprocess.Popen([docker, "exec", "-i", container, "/opt/python/python3", "-I", "-c", program],
                                        stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        self.came, self.number = queue.Queue(), 0
        threading.Thread(target=self.read, daemon=True).start()
        self.send(do="start", spark=spark, settings=settings)
        first = self.came.get(timeout=120)[1]
        expect(first["kind"] == "ready", "the notebook's Python starts", first)

    def read(self):
        for line in self.process.stdout:
            self.came.put((time.monotonic(), json.loads(line)))

    def send(self, **order):
        self.process.stdin.write(json.dumps(order).encode() + b"\n")
        self.process.stdin.flush()

    def begin(self, text, language="python"):
        self.number += 1
        self.send(do="run", id=self.number, language=language, text=text)

    def end(self):
        """What the cell gave, with when it came, and how it ended."""
        all = []
        while True:
            at, one = self.came.get(timeout=120)
            if one["kind"] in ("done", "ended"):
                return all, one.get("state")
            all.append((at, one))

    def run(self, text, language="python"):
        self.begin(text, language)
        return self.end()

    def says(self, text, language="python"):
        all, state = self.run(text, language)
        return state, "".join(o.get("text", o.get("message", "")) for _, o in all).strip()

    def stopped(self, text, started, language="python"):
        """Stops a cell once it has started something, and says how it ended."""
        self.begin(text, language)
        started()
        self.send(do="interrupt", id=self.number)
        return self.end()[1]


def inside(code):
    return subprocess.run([docker, "exec", "-i", container, "/opt/python/python3", "-I", "-c", code], capture_output=True, text=True, check=True).stdout.strip()


def sleepers():
    return int(inside("""
import os
n = 0
for p in filter(str.isdigit, os.listdir("/proc")):
    try: n += open(f"/proc/{p}/cmdline", "rb").read().startswith((b"sleep", b"/usr/bin/sleep")) and b"777" in open(f"/proc/{p}/cmdline", "rb").read()
    except OSError: pass
print(n)"""))


def busy():
    """How many processors Spark keeps busy, measured over a second."""
    return float(inside("""
import os, time
def used():
    for p in filter(str.isdigit, os.listdir("/proc")):
        try:
            if os.path.basename(open(f"/proc/{p}/cmdline").read().split("\\0")[0]) == "java":
                return sum(map(int, open(f"/proc/{p}/stat").read().rpartition(")")[2].split()[11:13]))
        except OSError: pass
    raise SystemExit("there is no Spark")
before = used(); time.sleep(1); print((used() - before) / os.sysconf("SC_CLK_TCK"))"""))


def until(good, what):
    for _ in range(30):
        last = busy()
        if good(last):
            return
    raise SystemExit(f"FAILED {what}: it keeps {last} processors busy")


# No table is read, so this needs no key for the catalog.
own = {"spark.sql.defaultCatalog": "spark_catalog"}
n = Notebook(settings=own)
# A catalog without a key spoils every query. People's sessions have keys.
n.run("spark.conf.unset('spark.sql.catalog.main')")
expect(n.says("x = 41\nx + 1") == ("ok", "42") and n.says("x") == ("ok", "41"), "a cell shows its last line, and the next one has its variables")

all, state = n.run("import subprocess, time\nprint('first', flush=True)\ntime.sleep(3)\nsubprocess.run(['echo', 'second'])\nNone")
texts = [o["text"] for _, o in all]
expect(texts == ["first\n", "second\n"] and all[1][0] - all[0][0] > 1, "output comes while the cell runs, also from other programs", all)
state, said = n.says("def f(): return 1 / 0\nf()")
expect(state == "failed" and "division by zero" in said, "an error says what is wrong", said)

all, state = n.run("SELECT id, NULL AS nothing FROM range(2) ORDER BY id", "sql")
expect(state == "ok" and all[0][1]["rows"] == [["0", None], ["1", None]], "SQL gives rows", all)
n.run("spark.range(5).createOrReplaceTempView('mine')")
all, state = n.run("SELECT count(*) AS n FROM mine", "sql")
expect(state == "ok" and all[0][1]["rows"] == [["5"]], "SQL sees what Python made", all)
n.begin("""import time
print("go", flush=True)
for _ in range(300):
    if spark.conf.get("spark.datawell.trial", None) == "new": break
    time.sleep(0.1)
else: raise SystemError("it never came")
print("changed")""")
n.came.get(timeout=30)
n.send(do="settings", settings={"spark.datawell.trial": "new"})
all, state = n.end()
expect(state == "ok" and "changed" in str(all), "a setting, as a new key is one, changes while a cell runs", all)
# A catalog that refuses everyone, and notes with which key they came.
n.run("""import http.server, threading
keys = []
class Catalog(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        keys.append(self.headers["Authorization"])
        self.send_response(403); self.end_headers()
    do_POST = do_GET
    def log_message(self, *_): pass
server = http.server.ThreadingHTTPServer(("127.0.0.1", 8765), Catalog)
threading.Thread(target=server.serve_forever, daemon=True).start()""")
trial = "spark.sql.catalog.trial"
given = {trial: "io.unitycatalog.spark.UCSingleCatalog", trial + ".uri": "http://127.0.0.1:8765", trial + ".token": "first"}
n.send(do="settings", settings=given)
for key in ("first", "second"):
    n.send(do="settings", settings={trial + ".token": key})
    state, said = n.says("keys.clear()\ntry: spark.sql('SELECT * FROM trial.a.b').collect()\nexcept Exception: pass\nset(keys)")
    expect(said == str({"Bearer " + key}), f"the catalog gets the {key} key", said)
n.run("import pandas as pd\nbig = 'x' * 3_000_000")
for text, rows, more in (
    ("pd.DataFrame({'a': [1.5, None], 'b': ['x', None]})", [["1.5", "x"], [None, None]], False),
    ("pd.DataFrame([[1, 2]], columns=['a', 'a'])", [["1", "2"]], False),
    ("pd.DataFrame({'a': [1]}, index=pd.RangeIndex(100, 101, name='customer'))", [["100", "1"]], False),
    ("pd.DataFrame({'a': [1]}, index=pd.MultiIndex.from_tuples([('p', 'q')]))", [["p", "q", "1"]], False),
    ("pd.DataFrame({'a': range(1001)})", [[str(i)] for i in range(1000)], True),
    ("display(spark.range(1001))", [[str(i)] for i in range(1000)], True),
):
    all, state = n.run(text)
    got = all[0][1]
    expect(state == "ok" and sorted(map(str, got["rows"])) == sorted(map(str, rows)) and got["more"] == more, "a table: " + text[:60], str(all)[:600])
for text in ("pd.DataFrame({'a': [big] * 1000})", "pd.DataFrame([['\U0001f4a1' * 100000] * 300])", "display(spark.range(1000).selectExpr(\"repeat('x', 300000) AS a\"))"):
    all, state = n.run(text)
    expect(state == "ok" and (all[0][1]["more"] or "300])" in text) and len(json.dumps(all)) < 6_000_000, "large values are cut: " + text[:40], state)
expect(n.says("_sqldf.count()") == ("ok", "1"), "Python has SQL's result")

expect(n.stopped("print('go', flush=True)\nwhile True: pass", lambda: n.came.get(timeout=30)) == "interrupted", "a loop can be stopped")
slow = "sum(id % 7) AS n FROM range(0, 100000000000000, 1, 2)"
works = lambda: until(lambda n: n > 0.7, "Spark never began, so this would prove nothing")
for what, text, language in (("Python that waits for Spark", f"spark.sql('SELECT {slow}').collect()", "python"), ("SQL", "SELECT " + slow, "sql")):
    until(lambda n: n < 0.3, "Spark isn't quiet before the test")
    expect(n.stopped(text, works, language) == "interrupted", what + " can be stopped")
    until(lambda n: n < 0.3, "Spark goes on after it was stopped")
    print("ok    and Spark stops working on it", flush=True)
expect(n.says("x, spark.table('mine').count()") == ("ok", "(41, 5)"), "variables and views are still there")

n.run("""import subprocess
subprocess.Popen(["sleep", "7771"])
subprocess.Popen(["sleep", "7772"], start_new_session=True)
subprocess.run("setsid sleep 7773 & disown", shell=True, executable="/bin/bash")""")
expect(sleepers() == 3, "programs that a cell started go on after it")
n.begin("import re\nre.match('(a+)+$', 'a' * 60 + 'b')")  # Python can't listen meanwhile
time.sleep(1)
n.process.stdin.close()
n.process.wait(timeout=30)
left = inside("import glob; print(glob.glob('/tmp/notebook-*'))")
expect(left == "[]", "its key is deleted", left)
expect(sleepers() == 0, "ending the notebook ends them, also while Python is too busy to listen")
