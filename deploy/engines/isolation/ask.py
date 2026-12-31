"""Plays the server's part: asks the runner for things over its socket file.

ask.py METHOD PATH [BODY]   sends one request, and prints the status and the answer
ask.py wait ID              waits until an environment is ready
ask.py spark ID             uses Spark in an environment, as a session would
"""

import http.client
import json
import socket
import sys
import threading
import time


def connect():
    s = socket.socket(socket.AF_UNIX)
    s.connect("/run/datawell/runner.sock")
    return s


def ask(method, path, body=None):
    c = http.client.HTTPConnection("runner")
    c.sock = connect()
    c.request(method, path, body)
    r = c.getresponse()
    return r.status, json.loads(r.read())


def carry(source, target):
    try:
        while data := source.recv(65536):
            target.sendall(data)
        target.shutdown(socket.SHUT_WR)
    except OSError:
        pass


def bridge(outside, identity):
    inside = connect()
    inside.sendall(f"POST /environments/{identity}/connection HTTP/1.1\r\nHost: runner\r\n\r\n".encode())
    head = b""
    while not head.endswith(b"\r\n\r\n"):
        more = inside.recv(1)
        assert more and len(head) < 65536, head
        head += more
    assert b" 101 " in head, head
    threading.Thread(target=carry, args=(outside, inside), daemon=True).start()
    carry(inside, outside)


command, *rest = sys.argv[1:]
if command == "wait":
    for _ in range(240):
        status, answer = ask("GET", "/environments/" + rest[0])
        if status != 200 or answer["state"] != "starting":
            break
        time.sleep(0.5)
    print(status, answer)
    sys.exit(answer.get("state") != "running")
if command == "spark":
    from pyspark.sql import SparkSession

    server = socket.create_server(("127.0.0.1", 15002))

    def accept():
        while True:
            threading.Thread(target=bridge, args=(server.accept()[0], rest[0]), daemon=True).start()

    threading.Thread(target=accept, daemon=True).start()
    session = (SparkSession.builder.remote("sc://127.0.0.1:15002")
               .config("spark.sql.catalog.main.token", "unused").config("spark.sql.defaultCatalog", "spark_catalog").create())
    assert session.range(100_000).count() == 100_000
    assert len(session.range(50_000).collect()) == 50_000
    from pyspark.sql.functions import pandas_udf, udf

    def python(_):
        import sys
        return "%d.%d in %s" % (*sys.version_info[:2], sys.executable)

    # Its Python has to be the same as here, or Spark can't pass functions along, and
    # the one that the image brings.
    here = "%d.%d in /opt/python/python3" % sys.version_info[:2]
    assert {r[0] for r in session.range(4).select(udf(python, "string")("id")).collect()} == {here}
    assert [r[0] for r in session.range(3).select(pandas_udf(lambda x: x / 2, "double")("id")).sort("id").collect()] == [0, 0.5, 1]
    print(f"ok    Spark in {rest[0]} answers through the runner")
else:
    status, answer = ask(command, *rest)
    print(status, json.dumps(answer))
