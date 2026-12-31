"""Plays the server's part for check.sh, from inside the package service."""

import base64
import http.client
import json
import os
import socket

PYPI = {"url": "https://pypi.org/simple", "hosts": ["files.pythonhosted.org:443"], "age": 7 * 24 * 3600 * 10**9}


def ask(path, **body):
    c = http.client.HTTPConnection("packages")
    c.sock = socket.socket(socket.AF_UNIX)
    c.sock.connect("/run/datawell-packages/packages.sock")
    c.request("POST", path, json.dumps(body))
    r = c.getresponse()
    return r.status, json.loads(r.read())


def ok(what, right, got=""):
    if not right:
        raise SystemExit(f"FAILED {what}: {got}")
    print("ok   ", what)


def through(host, allowed):
    """What the gateway answers to a request for host."""
    s = socket.create_connection(("packages-gateway", 3128), 5)
    s.settimeout(20)
    key = base64.b64encode(b"hosts:" + base64.urlsafe_b64encode(allowed.encode()).rstrip(b"=")).decode()
    s.sendall(f"CONNECT {host} HTTP/1.1\r\nHost: {host}\r\nProxy-Authorization: Basic {key}\r\n\r\n".encode())
    return s.recv(200).split(b"\r\n")[0].decode()


status, found = ask("/resolve", source=PYPI, asked=["humanize", "cryptography"])
ok("exact versions are found", status == 200 and {"humanize", "cryptography"} <= {p["name"] for p in found["packages"]}, found)
status, got = ask("/fetch", source=PYPI, packages=found["packages"])
ok("packages are fetched, with their licences", status == 200 and all(p["licence"] for p in got["licences"])
   and [(p["name"], p["version"]) for p in got["licences"]] == [(p["name"], p["version"]) for p in found["packages"]], got)
status, got = ask("/give", source=PYPI, packages=found["packages"], environment="ada")
ok("an environment gets them", status == 200 and len(got["folder"]) == 64, got)
status, got = ask("/give", source=PYPI, packages=found["packages"], environment="ben")
ok("one that doesn't exist gets nothing", status == 422, got)

for what, change in {"make": lambda: os.mkdir("/packages/env/x"), "exchange": lambda: os.rename("/packages/env/ada", "/packages/work/ada"),
                     "exchange all": lambda: os.rename("/packages/env", "/packages/old")}.items():
    try:
        change()
    except PermissionError:
        ok(f"the service can't {what} the folders of environments", True)
    else:
        ok(f"the service can't {what} the folders of environments", False)

ok("the gateway lets the source through", " 200 " in through("pypi.org:443", "pypi.org:443"))
for host, allowed in {"example.com:443": "example.com:443", "pypi.org:443": "files.pythonhosted.org:443", "pypi.org:80": "pypi.org:80", "127.0.0.1:3128": "127.0.0.1:3128", "169.254.169.254:80": "169.254.169.254:80", "packages:80": "packages:80"}.items():
    answer = through(host, allowed)
    ok(f"the gateway refuses {host}", " 403 " in answer, answer)
for host in ("1.1.1.1", "pypi.org"):
    try:
        socket.create_connection((host, 443), 5)
    except OSError:
        ok(f"the service itself doesn't reach {host}", True)
    else:
        ok(f"the service itself doesn't reach {host}", False)
