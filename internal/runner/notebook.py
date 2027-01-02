"""Runs the cells of one notebook for one person, inside that person's environment.

The runner starts it and joins its input and output to DataWell's server, one JSON
object in each line. People's code runs in here, so the server believes nothing that
comes out. Two processes: the first only passes on and ends things, because code can
keep the second too busy to listen.

In:   start, run, interrupt, settings,      Out: ready, text, table, picture, html,
      secret                                    error, exit, secret, done, ended"""

import ast, base64, collections, ctypes, json, linecache, os, queue, re, select, shutil, signal, sys, tempfile, threading, time, traceback, types

MOST_ROWS = 1000
MOST_TEXT = 64 << 10  # in one message, and in one value of a table
MOST_TABLE = 4 << 20

# ---- The first process


def below(parent):
    """All processes that this one started, also those that left their own parents."""
    parents = {}
    for name in os.listdir("/proc"):
        if name.isdigit():
            try:
                with open(f"/proc/{name}/stat") as f:
                    parents[int(name)] = int(f.read().rpartition(")")[2].split()[1])
            except (OSError, ValueError, IndexError):
                pass
    found, new = set(), {parent}
    while new:
        new = {p for p, of in parents.items() if of in new and p not in found}
        found |= new
    return found


def end_all():
    for _ in range(20):  # some may start others meanwhile
        left = below(os.getpid())
        for p in left:
            try:
                os.kill(p, signal.SIGKILL)
            except OSError:
                pass
        try:
            while os.waitpid(-1, os.WNOHANG)[0]:
                pass
        except ChildProcessError:
            return
        time.sleep(0.05)


def watch(child, to_child):
    """Passes on what the server says, and ends everything when it hangs up."""
    lines, hung_up = queue.Queue(), threading.Event()

    def read():
        for line in sys.stdin.buffer:
            lines.put(line)
        hung_up.set()
        try:
            os.kill(child, signal.SIGKILL)  # the rest happens below, in one place
        except OSError:
            pass

    def write():
        with os.fdopen(to_child, "wb", 0) as out:
            try:
                while True:
                    out.write(lines.get())
            except OSError:
                pass

    for do in (read, write):
        threading.Thread(target=do, daemon=True).start()
    while True:  # others can end up here too, and have to be collected
        pid, status = os.wait()
        if pid == child:
            break
    end_all()
    shutil.rmtree(own, ignore_errors=True)
    code = os.waitstatus_to_exitcode(status)
    if not hung_up.is_set():
        os.write(1, json.dumps({"kind": "ended", "code": code}).encode() + b"\n")
    os._exit(0)


# ---- The second process

sending = threading.Lock()
cell = None  # the one that runs
turn = threading.Lock()  # held while a cell begins or ends, and while one is stopped
interruptible = False
spark = None


class Whole:
    """Nothing in here is cut in two: stopping the cell waits until the end of it."""

    inside, missed = 0, False

    def __enter__(self):
        if threading.current_thread() is threading.main_thread():
            self.inside += 1

    def __exit__(self, *_):
        if threading.current_thread() is threading.main_thread():
            self.inside -= 1
            if not self.inside and self.missed:
                self.missed = False
                on_interrupt()


whole = Whole()


def send(**what):
    line = json.dumps({"id": cell, **what}).encode() + b"\n"
    with whole, sending:
        while line:
            line = line[os.write(answers, line) :]


class Output:
    """What is written to the ordinary output and error output, also by other programs."""

    def __init__(self):
        self.pipe, into = os.pipe()
        os.set_blocking(self.pipe, False)
        os.dup2(into, 1)
        os.dup2(into, 2)
        os.close(into)
        self.lock = threading.Lock()
        self.rest = b""
        threading.Thread(target=self.follow, daemon=True).start()

    def follow(self):
        while True:
            select.select([self.pipe], [], [])
            self.pass_on(1)
            time.sleep(0.05)  # many short lines become one message

    def pass_on(self, times, last=False):
        with whole, self.lock:
            for _ in range(times):
                try:
                    data = self.rest + os.read(self.pipe, MOST_TEXT)
                except BlockingIOError:
                    break
                # A letter can be cut in two.
                cut = len(data)
                for back in range(1, min(4, len(data)) + 1):
                    if data[-back] >= 0xC0:
                        if back < (2 if data[-back] < 0xE0 else 3 if data[-back] < 0xF0 else 4):
                            cut = len(data) - back
                        break
                    if data[-back] < 0x80:
                        break
                self.rest = data[cut:]
                if cut:
                    send(kind="text", text=data[:cut].decode("utf-8", "replace"))
            if last and self.rest:
                send(kind="text", text=self.rest.decode("utf-8", "replace"))
                self.rest = b""

    def finish(self):
        """Everything that was written so far goes before what comes next."""
        for f in (sys.stdout, sys.stderr):
            try:
                f.flush()
            except Exception:
                pass
        # Not until it is empty: a program in the background could write for ever.
        self.pass_on(16, last=True)


def as_text(value):
    if value is None:
        return None
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, (bytes, bytearray)):
        return bytes(value).hex()
    if hasattr(value, "asDict"):
        value = value.asDict(recursive=True)
    if isinstance(value, (dict, list, tuple)):
        return json.dumps(value, default=as_text, ensure_ascii=False)
    return str(value)


def table(columns, rows, more=False):
    """Sends rows until there are enough. rows is read only as far as needed."""
    kept, size = [], 0
    most = max(1, min(MOST_TEXT, MOST_TABLE // (12 * max(1, len(columns)))))  # JSON needs up to 12 bytes for one character
    for row in rows:
        row = [as_text(v) for v in row]
        row = [v if v is None or len(v) <= most else v[:most] + "…" for v in row]
        size += len(json.dumps(row))
        if len(kept) == MOST_ROWS or kept and size > MOST_TABLE:
            more = True
            break
        kept.append(row)
    send(kind="table", columns=columns, rows=kept, more=more)


def show_spark(frame):
    columns = [{"name": f.name, "type": f.dataType.simpleString()} for f in frame.schema.fields]
    if columns:
        # In parts, so that large values don't all have to fit in memory.
        table(columns, frame.limit(MOST_ROWS + 1).toLocalIterator())


def show_pandas(frame):
    import pandas

    part, index = frame.head(MOST_ROWS), frame.index
    # Only the usual numbers of the rows say nothing.
    if not (isinstance(index, pandas.RangeIndex) and index.name is None and index.start == 0 and index.step == 1):
        part = part.reset_index(allow_duplicates=True)
    missing = part.isna()
    table(
        [{"name": str(c), "type": str(k)} for c, k in zip(part.columns, part.dtypes)],
        ([None if m else v for v, m in zip(r, n)] for r, n in zip(part.itertuples(index=False, name=None), missing.itertuples(index=False, name=None))),
        len(frame) > MOST_ROWS,
    )


def picture(data, kind="image/png"):
    send(kind="picture", type=kind, data=base64.b64encode(data).decode())


def figure(one):
    import io

    out = io.BytesIO()
    one.savefig(out, format="png", bbox_inches="tight")
    picture(out.getvalue())


def is_a(value, module, name):
    return any(c.__name__ == name and c.__module__.split(".")[0] == module for c in type(value).__mro__)


def show(value, asked):
    if is_a(value, "pyspark", "DataFrame") and asked:
        return show_spark(value)
    if is_a(value, "pandas", "DataFrame"):
        return show_pandas(value)
    if is_a(value, "matplotlib", "Figure"):
        figure(value)
        plots = sys.modules.get("matplotlib.pyplot")
        if plots:
            plots.close(value)  # or it would come again after the cell
        return
    has = lambda name: None if isinstance(value, type) else getattr(value, name, None)
    for name, kind in (("_repr_png_", "image/png"), ("_repr_jpeg_", "image/jpeg")):
        if callable(has(name)) and (data := has(name)()):
            return picture(data if isinstance(data, bytes) else base64.b64decode(data), kind)
    if callable(has("_repr_html_")) and (html := has("_repr_html_")()):
        return send(kind="html", html=str(html), text=repr(value)[:MOST_TEXT])
    send(kind="text", text=(value if asked and isinstance(value, str) else repr(value))[: 16 * MOST_TEXT] + "\n")


def display(*values):
    output.finish()
    for value in values:
        show(value, True)


def display_html(html):
    output.finish()
    send(kind="html", html=str(html), text="")


def run_python(text, name):
    tree = ast.parse(text, name)
    linecache.cache[name] = (len(text), None, text.splitlines(True), name)
    last = tree.body.pop() if tree.body and isinstance(tree.body[-1], ast.Expr) else None
    # A semicolon at the end hides the result, as in other notebooks.
    quiet = text.rstrip().endswith(";")
    exec(compile(tree, name, "exec"), people.__dict__)
    if last:
        value = eval(compile(ast.Expression(last.value), name, "eval"), people.__dict__)
        if value is not None and not quiet:
            people.__dict__["_"] = value
            output.finish()
            show(value, False)


def run_sql(text):
    if spark is None:
        raise RuntimeError("Spark isn't there.")
    frame = spark.sql(text.strip().rstrip(";"))
    people._sqldf = frame
    show_spark(frame)


def figures():
    plots = sys.modules.get("matplotlib.pyplot")
    for number in plots.get_fignums() if plots else ():
        figure(plots.figure(number))


def close_figures():
    """Or those of a cell that failed would come with the next one."""
    plots = sys.modules.get("matplotlib.pyplot")
    try:
        if plots:
            plots.close("all")
    except BaseException:  # people's code can run in there, and the cell still has to end
        pass


def explain(error):
    """The error without the lines of this program, which help nobody."""
    if isinstance(error, SystemExit):
        if sys.stdin.closed:  # exit() does that
            sys.stdin = open(os.devnull)
        return send(kind="error", name="SystemExit", message="This only ends the cell. To begin again, restart the notebook.", trace="")
    about = traceback.TracebackException.from_exception(error)
    seen = about
    while seen:
        seen.stack = traceback.StackSummary.from_list([f for f in seen.stack if f.filename != run_python.__code__.co_filename and "/pyspark/" not in f.filename])
        seen = seen.__cause__ or seen.__context__
    # Spark adds pages about its own insides.
    short = lambda text: re.sub(r"\n+JVM stacktrace:\n.*(?:\n(?:\t.*|Caused by: .*))*", "", text).strip("\n")
    send(kind="error", name=type(error).__name__, message=short(str(error))[:MOST_TEXT], trace=short("".join(about.format()))[-16 * MOST_TEXT :])


def on_interrupt(*_):
    if interruptible and whole.inside:
        whole.missed = True
    elif interruptible:
        raise KeyboardInterrupt


def settings(new):
    """Sets them in Spark. A catalog keeps the key that it began with, so it gets the name
    of a file instead, and looks there each time. See deploy/engines/spark/KeyFile.java."""
    for name, value in (new or {}).items():
        catalog, dot, what = name.rpartition(".")
        if what != "token" or not catalog.startswith("spark.sql.catalog."):
            spark.conf.set(name, value)
            continue
        path = os.path.join(own, "key-" + catalog.encode().hex()[-200:])
        with changing:
            with open(path + ".new", "w", opener=lambda p, flags: os.open(p, flags, 0o600)) as f:
                f.write(value)
            os.replace(path + ".new", path)
        if catalog not in catalogs:
            spark.conf.set(catalog + ".auth.type", "org.datawell.KeyFile")
            spark.conf.set(catalog + ".auth.file", path)
            catalogs.add(catalog)


catalogs, changing = set(), threading.Lock()


class NotebookExit(BaseException):
    pass


class Helpers:
    def __getattr__(self, name):
        raise AttributeError("DataWell has only dbutils.widgets.get, dbutils.notebook.exit and dbutils.secrets")


class Widgets(Helpers):
    def __init__(self, values):
        self.values = values

    def get(self, name):
        if name not in self.values:
            raise KeyError(f"There is no such parameter: {name}")
        return self.values[name]


class Notebook(Helpers):
    def exit(self, value):
        raise NotebookExit(str(value))


replies, asking, asked = queue.Queue(), threading.Lock(), 0


def ask(what, scope="", key=""):
    """Asks the server, which knows whose Python this is and what they may use."""
    global asked
    with asking:
        if cell is None:
            raise RuntimeError("Secrets can only be read while a cell runs.")
        asked += 1
        send(kind="secret", ask=asked, what=what, scope=str(scope), key=str(key))
        end = time.monotonic() + 30
        while True:
            try:
                reply = replies.get(timeout=max(0, end - time.monotonic()))
            except queue.Empty:
                raise TimeoutError("DataWell didn't answer. Try again.") from None
            if reply["ask"] == asked:  # and not one that came too late
                break
    if "why" in reply:
        kinds = {"missing": LookupError, "refused": PermissionError}
        raise kinds.get(reply["why"], RuntimeError)(reply["problem"])
    return reply


SecretMetadata = collections.namedtuple("SecretMetadata", "key")
SecretScope = collections.namedtuple("SecretScope", "name")


class Secrets(Helpers):
    def getBytes(self, scope, key):
        return base64.b64decode(ask("get", scope, key)["value"])

    def get(self, scope, key):
        try:
            return self.getBytes(scope, key).decode()
        except UnicodeDecodeError:
            raise ValueError("This secret isn't text. Use dbutils.secrets.getBytes.") from None

    def list(self, scope):
        return [SecretMetadata(name) for name in ask("list", scope).get("names", [])]

    def listScopes(self):
        return [SecretScope(name) for name in ask("scopes").get("names", [])]


helpers = Helpers()
helpers.widgets, helpers.notebook, helpers.secrets = Widgets({}), Notebook(), Secrets()


def run(order):
    global cell, interruptible
    with turn:
        cell, state, whole.missed = order["id"], "failed", False
    try:
        try:
            if spark and order.get("settings"):
                settings(order["settings"])
            interruptible = True
            if order["id"] in interrupted:  # before it began
                raise KeyboardInterrupt
            helpers.widgets.values = order.get("parameters", {})
            if order.get("argv"):
                sys.argv = order["argv"]
                people.__file__ = sys.argv[0]
                try:
                    exec(compile(order["text"].removeprefix("\ufeff"), sys.argv[0], "exec"), people.__dict__)
                except SystemExit as error:
                    if error.code is not None and not (isinstance(error.code, int) and error.code == 0):
                        raise RuntimeError(f"Exit code {error.code}") from error
            elif order.get("language") == "sql":
                run_sql(order["text"])
            else:
                run_python(order["text"], f"<cell {order.get('number', cell)}>")
                figures()
            state = "ok"
        finally:
            interruptible = False
            # Stopping it may still go on in Spark, and must not reach the next cell.
            with turn:
                stopped = cell in interrupted
    except NotebookExit as result:
        raw = str(result).encode("utf-8", "replace")
        send(kind="exit", text=raw[:1048576].decode("utf-8", "ignore"), more=len(raw) > 1048576)
        state = "ok"
    except KeyboardInterrupt:
        state = "interrupted"
    except BaseException as error:  # exit() too: it would end the notebook
        if stopped:  # Spark says it in its own way
            state = "interrupted"
        else:
            output.finish()
            explain(error)
    interruptible = False  # also if it was stopped in its last moment
    close_figures()
    output.finish()
    with turn:
        send(kind="done", state=state)
        cell = None


interrupted = set()
orders = queue.Queue()


def listen(source):
    for line in source:
        order = json.loads(line)
        if order["do"] == "interrupt":
            with turn:
                interrupted.add(order["id"])
                if order["id"] == cell and interruptible:
                    signal.pthread_kill(threading.main_thread().ident, signal.SIGINT)
                    try:
                        if spark:
                            spark.interruptAll()
                    except Exception:
                        pass
        elif order["do"] == "secret":
            replies.put(order)
        elif order["do"] == "settings" and spark:
            try:
                settings(order["settings"])
            except Exception:
                pass
        else:
            orders.put(order)


def begin(order):
    """Makes the Spark session, with this notebook's packages also on Spark's side."""
    global spark
    if not order.get("spark"):
        return
    from pyspark.sql import SparkSession

    spark = SparkSession.builder.remote(order["spark"]).create()
    spark.conf.set("spark.sql.session.timeZone", "UTC")
    settings(order.get("settings"))
    if packages:
        starter = os.path.join(own, "python3")
        with open(starter, "w") as f:
            f.write(f'#!/bin/sh\nPYTHONPATH="{packages}:$PYTHONPATH" exec {sys.executable} "$@"\n')
        os.chmod(starter, 0o755)
        spark.conf.set("spark.sql.execution.pyspark.python", starter)
    people.spark = spark


if __name__ == "__main__":
    packages = f"/packages/{sys.argv[1]}" if len(sys.argv) > 1 and sys.argv[1] else ""
    from_first, to_child = os.pipe()
    # Whoever loses their parent comes to this process, so that it can end them.
    control = ctypes.CDLL(None).prctl
    if control(36, 1, 0, 0, 0):
        raise SystemExit("this system can't end what a notebook starts")
    first = os.getpid()
    own = tempfile.mkdtemp(prefix="notebook-")
    child = os.fork()
    if child:
        os.close(from_first)
        watch(child, to_child)
    os.close(to_child)
    control(1, signal.SIGKILL, 0, 0, 0)  # if the first is killed, this one ends too
    if os.getppid() != first:
        os._exit(1)
    os.setpgid(0, 0)
    signal.signal(signal.SIGINT, on_interrupt)
    answers = os.dup(1)
    nothing = os.open(os.devnull, os.O_RDONLY)
    os.dup2(nothing, 0)
    output = Output()
    # The same wherever it runs. What can't be written is shown, and never an error.
    sys.stdout.reconfigure(encoding="utf-8", errors="backslashreplace", line_buffering=True)
    os.environ.setdefault("MPLBACKEND", "Agg")
    sys.argv = [""]
    if packages:
        at = next((i for i, p in enumerate(sys.path) if p.endswith("-packages")), len(sys.path))
        sys.path.insert(at, packages)
    spark_folder = os.environ.get("SPARK_HOME", "/opt/spark") + "/python"
    if os.path.isdir(spark_folder):
        sys.path.append(spark_folder)
        sys.path += [os.path.join(spark_folder, "lib", n) for n in os.listdir(spark_folder + "/lib") if n.startswith("py4j")]
    people = types.ModuleType("__main__")
    people.display, people.displayHTML, people.dbutils = display, display_html, helpers
    itself, sys.modules["__main__"] = sys.modules["__main__"], people
    threading.Thread(target=listen, args=(os.fdopen(from_first, "rb"),), daemon=True).start()
    try:
        begin(orders.get())
        send(kind="ready")
    except BaseException as error:
        explain(error)
        os._exit(1)
    while True:
        try:
            run(orders.get())
        except KeyboardInterrupt:
            pass
