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
expect(n.says("_sqldf.count()") == ("ok", "1"), "Python has SQL's result")

soon = lambda: time.sleep(5)
expect(n.stopped("while True: pass", soon) == "interrupted", "a loop can be stopped")
slow = "sum(id % 7) AS n FROM range(0, 100000000000000, 1, 2)"
expect(n.stopped(f"spark.sql('SELECT {slow}').collect()", soon) == "interrupted", "Python that waits for Spark can be stopped")
expect(n.stopped("SELECT " + slow, soon, "sql") == "interrupted", "SQL can be stopped")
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
expect(sleepers() == 0, "ending the notebook ends them, also while Python is too busy to listen")
