"""Usage: sql.py <address>
Two people run SQL through DataWell, the runner and the real catalog. Ada is an
administrator. Both have the password that check.sh gave them.
"""
import http.cookiejar
import json
import sys
import time
import urllib.error
import urllib.request

SITE = sys.argv[1]


class Person:
    def __init__(self, email):
        self.email = email
        self.open = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())).open
        self.ask("POST", "/datawell/1/session", {"email": email, "password": "correct horse battery"})
        self.warehouse = self.ask("GET", "/api/2.0/sql/warehouses")["warehouses"][0]["id"]

    def ask(self, method, path, body=None, want=200):
        data = None if body is None else json.dumps(body).encode()
        request = urllib.request.Request(SITE + path, data=data, method=method, headers={"Content-Type": "application/json"})
        try:
            with self.open(request, timeout=90) as answer:
                status, text = answer.status, answer.read()
        except urllib.error.HTTPError as refused:
            status, text = refused.code, refused.read()
        if status != want:
            raise SystemExit(f"FAILED {method} {path} gives {status}: {text[:500]}")
        return json.loads(text)

    def send(self, statement, **more):
        return self.ask("POST", "/api/2.0/sql/statements", {"statement": statement, "warehouse_id": self.warehouse, **more})

    def wait(self, answer, seconds=240):
        until = time.monotonic() + seconds
        while answer["status"]["state"] in ("PENDING", "RUNNING"):
            if time.monotonic() > until:
                raise SystemExit(f"FAILED still {answer['status']} after {seconds} s")
            time.sleep(1)
            answer = self.ask("GET", "/api/2.0/sql/statements/" + answer["statement_id"])
        return answer

    def rows(self, statement, **more):
        answer = self.wait(self.send(statement, **more))
        if answer["status"]["state"] != "SUCCEEDED":
            raise SystemExit(f"FAILED {self.email}, {statement}: {answer['status']}")
        return answer["result"]["data_array"]

    def refused(self, statement, *words):
        status = self.wait(self.send(statement))["status"]
        message = status.get("error", {}).get("message", "")
        if status["state"] != "FAILED" or not any(w in message for w in words):
            raise SystemExit(f"FAILED {self.email} should not get {statement}: {status}")


def ok(what, right=True, got=""):
    if not right:
        raise SystemExit(f"FAILED {what}: {got}")
    print("ok   ", what)


ada, ben = Person("ada@example.com"), Person("ben@example.com")
got = ada.rows("SELECT 1 AS a, 'x' AS b, NULL AS c")
ok("a statement runs through the runner", got == [["1", "x", None]], got)
ada.rows("CREATE SCHEMA main.shop")
ada.rows("CREATE TABLE main.shop.orders (id INT, note STRING) USING delta TBLPROPERTIES ('delta.feature.catalogManaged' = 'supported')")
ada.rows("INSERT INTO main.shop.orders VALUES (1, :note), (2, NULL)", parameters=[{"name": "note", "value": "it's; DROP TABLE a --"}])
got = ada.rows("SELECT * FROM orders WHERE id < :most ORDER BY id", catalog="main", schema="shop", parameters=[{"name": "most", "type": "INT", "value": "3"}])
ok("a table is made, filled and read, and parameters stay values", got == [["1", "it's; DROP TABLE a --"], ["2", None]], got)


def columns(person, statement):
    answer = person.wait(person.send(statement))
    if answer["status"]["state"] != "SUCCEEDED":
        raise SystemExit(f"FAILED {statement}: {answer['status']}")
    names = [c["name"] for c in answer["manifest"]["schema"]["columns"]]
    return [dict(zip(names, row)) for row in answer["result"]["data_array"]]


# The page for the catalog shows these (web/src/catalog/TableDialog.vue).
detail = columns(ada, "DESCRIBE DETAIL `main`.`shop`.`orders`")[0]
history = columns(ada, "DESCRIBE HISTORY `main`.`shop`.`orders` LIMIT 100")
ok("a table tells its size and history", int(detail["sizeInBytes"]) > 0 and int(detail["numFiles"]) > 0 and detail["lastModified"][:2] == "20"
   and [h["version"] for h in history] == ["1", "0"] and history[0]["operation"] == "WRITE" and history[0]["timestamp"][:2] == "20", (detail, history))

no = ("PERMISSION_DENIED", "Access denied", "TABLE_OR_VIEW_NOT_FOUND", "403", "cannot be found")
ben.refused("SELECT * FROM main.shop.orders", *no)
ok("someone else doesn't get it from the same warehouse")


def share(on, right, change="add"):
    ada.ask("PATCH", "/api/2.1/unity-catalog/permissions/" + on, {"changes": [{"principal": "ben@example.com", change: [right]}]})


share("schema/main.shop", "USE_SCHEMA")
share("table/main.shop.orders", "SELECT")
got = ben.rows("SELECT count(*) FROM main.shop.orders")
ok("after it is shared, they do", got == [["2"]], got)
# The storage refuses this one, because his key for the table's files only reads.
ben.refused("INSERT INTO main.shop.orders VALUES (3, 'no')", *no, "TASK_WRITE_FAILED")
ok("someone who may only read changes nothing", ada.rows("SELECT count(*) FROM main.shop.orders") == [["2"]])
ok("but they can't change it")
share("table/main.shop.orders", "SELECT", "remove")
ben.refused("SELECT * FROM main.shop.orders", *no)
ok("what is taken away counts from the next statement")

# Without cancelling, these would keep every core busy, and the last one would wait for it.
for after in (0, 0.5, 2):
    slow = ada.send("SELECT count(*) FROM range(0, 1000000000000000, 1, 200) WHERE hash(id) = 1", wait_timeout="0s")
    time.sleep(after)
    ada.ask("POST", f"/api/2.0/sql/statements/{slow['statement_id']}/cancel", {})
    state = ada.ask("GET", "/api/2.0/sql/statements/" + slow["statement_id"])["status"]["state"]
    ok(f"cancelled after {after} s", state == "CANCELED", state)
got = ada.wait(ada.send("SELECT count(*) FROM range(0, 1000, 1, 50)"), 90)
ok("the next statement gets the cores", got["status"]["state"] == "SUCCEEDED" and got["result"]["data_array"] == [["1000"]], got)

ada.ask("POST", f"/api/2.0/sql/warehouses/{ada.warehouse}/stop", {})
state = ben.ask("GET", "/api/2.0/sql/warehouses/" + ben.warehouse)["state"]
ok("an administrator stops the warehouse for everyone", state == "STOPPED", state)
