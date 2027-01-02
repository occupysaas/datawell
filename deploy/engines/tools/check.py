"""Proves that the engines work together and that access rules hold.

Two made-up people: Ada makes tables, and Ben may only see what they are given.
Run it through check.sh. Every line that it prints is one thing that was tried.
"""

import hashlib
import http.client
import json
import os
import sys
import threading
import time
import traceback
import urllib.error
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, HTTPServer

import boto3
import jwt
from botocore.auth import SigV4Auth
from botocore.awsrequest import AWSRequest
from botocore.config import Config
from botocore.credentials import Credentials
from botocore.exceptions import ClientError
from cryptography.hazmat.primitives.asymmetric import rsa
from pyspark.sql import SparkSession

CATALOG = "http://catalog:8080"
STORAGE = "http://files:9000"
ISSUER = "http://check:8000"
ADMIN = os.environ["ADMIN_TOKEN"]
ADA, BEN = "ada@example.com", "ben@example.com"

passed = 0


def ok(what):
    global passed
    passed += 1
    print(f"ok    {what}")


def expect(condition, what, detail=""):
    if not condition:
        raise SystemExit(f"FAILED {what}\n{detail}")
    ok(what)


# --- Signing people in, as DataWell will ---

key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
key_id = os.urandom(8).hex()  # The catalog remembers keys by this, so a new key needs a new one.


class Issuer(BaseHTTPRequestHandler):
    def do_GET(self):
        public = json.loads(jwt.algorithms.RSAAlgorithm.to_jwk(key.public_key()))
        body = {
            "/.well-known/openid-configuration": {"issuer": ISSUER, "jwks_uri": ISSUER + "/keys"},
            "/keys": {"keys": [{**public, "kid": key_id, "alg": "RS256", "use": "sig"}]},
        }.get(self.path)
        self.send_response(200 if body else 404)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(body or {}).encode())

    def log_message(self, *_):
        pass


def call(method, path, token=None, body=None, form=None):
    """Returns the status and the answer of the catalog."""
    data, headers = None, {}
    if token:
        headers["Authorization"] = "Bearer " + token
    if body is not None:
        data, headers["Content-Type"] = json.dumps(body).encode(), "application/json"
    if form is not None:
        data = urllib.parse.urlencode(form).encode()
    request = urllib.request.Request(CATALOG + path, data, headers, method=method)
    try:
        with urllib.request.urlopen(request, timeout=30) as answer:
            status, text = answer.status, answer.read()
    except urllib.error.HTTPError as error:
        status, text = error.code, error.read()
    try:
        return status, json.loads(text or b"{}")
    except ValueError:
        return status, {"text": text.decode(errors="replace")}


def sign_in(email, **changes):
    """Exchanges an identity token for one of the catalog's own."""
    now = int(time.time())
    signer = changes.pop("signer", key)
    claims = {"iss": ISSUER, "aud": "datawell-catalog", "sub": email, "email": email, "iat": now, "exp": now + 300}
    identity = jwt.encode({**claims, **changes}, signer, algorithm="RS256", headers={"kid": key_id})
    return call("POST", "/api/1.0/unity-control/auth/tokens", form={
        "grant_type": "urn:ietf:params:oauth:grant-type:token-exchange",
        "requested_token_type": "urn:ietf:params:oauth:token-type:access_token",
        "subject_token_type": "urn:ietf:params:oauth:token-type:id_token",
        "subject_token": identity,
    })


def token_of(email):
    status, answer = sign_in(email)
    if status != 200:
        raise SystemExit(f"FAILED signing in {email}: {status} {answer}")
    return answer["access_token"]


UC = "/api/2.1/unity-catalog"


def change(kind, name, person, add=(), remove=()):
    status, answer = call("PATCH", f"{UC}/permissions/{kind}/{name}", ADMIN,
                          {"changes": [{"principal": person, "add": list(add), "remove": list(remove)}]})
    if status != 200:
        raise SystemExit(f"FAILED changing permissions on {name}: {status} {answer}")


# --- Using tables ---


def spark_of(host, token):
    """A new session, as that person."""
    return (SparkSession.builder.remote(f"sc://{host}:15002")
            .config("spark.sql.catalog.main.token", token).create())


def give_key(spark, token):
    """Replaces the key that a session's catalog reads, as a notebook's program does."""
    from pyspark.sql.functions import lit, udf

    def write(key):
        import os
        with open("/tmp/key-of-later.new", "w") as f:
            f.write(key)
        os.replace("/tmp/key-of-later.new", "/tmp/key-of-later")

    spark.range(1).select(udf(write, "string")(lit(token))).collect()


def refused(run, what):
    try:
        result = run()
    except Exception as error:  # Spark has many kinds.
        text = str(error)
        if not any(word in text for word in ("PERMISSION_DENIED", "Access denied", "403", "AccessDenied")):
            raise SystemExit(f"FAILED {what}: it was refused for another reason:\n{text[:1500]}")
        return ok(what)
    raise SystemExit(f"FAILED {what}: it was allowed and gave {result}")


def keys_for(token, table, operation="READ"):
    status, found = call("GET", f"{UC}/tables/{table}", ADMIN)
    if status != 200:
        raise SystemExit(f"FAILED looking up {table}: {status} {found}")
    status, answer = call("POST", f"{UC}/temporary-table-credentials", token,
                          {"table_id": found["table_id"], "operation": operation})
    return status, answer, found["storage_location"].removeprefix("s3://").partition("/")[2]


def storage_with(answer, service="s3"):
    given = answer["aws_temp_credentials"]
    return boto3.client(service, endpoint_url=STORAGE, region_name="us-east-1",
                        aws_access_key_id=given["access_key_id"], aws_secret_access_key=given["secret_access_key"],
                        aws_session_token=given["session_token"],
                        config=Config(s3={"addressing_style": "path"}, retries={"max_attempts": 1}))


def signed(answer, method, path, body=b""):
    """Sends a request signed with a key, its path exactly as given. Returns the status."""
    given = answer["aws_temp_credentials"]
    request = AWSRequest(method, (path if path.startswith("http") else STORAGE + path), data=body,
                         headers={"X-Amz-Content-SHA256": hashlib.sha256(body).hexdigest()})
    SigV4Auth(Credentials(given["access_key_id"], given["secret_access_key"], given["session_token"]),
              "s3", "us-east-1").add_auth(request)
    connection = http.client.HTTPConnection("files", 9000, timeout=10)
    connection.request(method, path, body or None, dict(request.headers))
    status = connection.getresponse().status
    connection.close()
    return status


def storage_refuses(run, what):
    try:
        result = run()
    except ClientError as error:
        code = error.response["ResponseMetadata"]["HTTPStatusCode"]
        return expect(code == 403, what, f"The storage answered {error}")
    raise SystemExit(f"FAILED {what}: it was allowed and gave {str(result)[:500]}")


def after_restart():
    rows = spark_of("spark", token_of(ADA)).sql("SELECT sum(amount) FROM main.sales.orders").collect()
    expect(rows[0][0] == 40, "Ada's table is still there", rows)
    refused(lambda: spark_of("spark", token_of(BEN)).sql("SELECT * FROM main.sales.orders").collect(), "Ben is still refused")


def main():

    print("Signing in")
    for person in (ADA, BEN):
        status, answer = call("POST", "/api/1.0/unity-control/scim2/Users", ADMIN,
                              {"displayName": person, "emails": [{"value": person, "primary": True}]})
        expect(status in (200, 201), f"{person} is added", answer)
    ada, ben = token_of(ADA), token_of(BEN)
    ok("each gets a token of their own")
    other = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    for what, reason, (status, answer) in (
        ("nobody gets in without a token", "No authorization found", call("GET", f"{UC}/catalogs")),
        ("someone without an account gets no token", "User not allowed", sign_in("eve@example.com")),
        ("a token that someone else signed is refused", "Signature resulted invalid", sign_in(ADA, signer=other)),
        ("a token from another address is refused", "Invalid issuer", sign_in(ADA, iss="http://elsewhere:8000")),
        ("a token for another program is refused", "Invalid audience", sign_in(ADA, aud="another-program")),
        ("a token that has ended is refused", "has expired", sign_in(ADA, exp=int(time.time()) - 600)),
    ):
        expect(status in (400, 401) and reason in str(answer), what, (status, answer))

    print("Making tables")
    change("catalog", "main", ADA, ["USE CATALOG", "CREATE SCHEMA"])
    spark = spark_of("spark", ada)
    spark.sql("CREATE SCHEMA main.sales")
    for table in ("orders", "salaries"):
        spark.sql(f"CREATE TABLE main.sales.{table} (id INT, amount INT) USING delta "
                  "TBLPROPERTIES ('delta.feature.catalogManaged' = 'supported')")
        spark.sql(f"INSERT INTO main.sales.{table} VALUES (1, 10), (2, 20)")
    spark.sql("UPDATE main.sales.orders SET amount = 30 WHERE id = 2")
    rows = [tuple(r) for r in spark.sql("SELECT * FROM main.sales.orders ORDER BY id").collect()]
    expect(rows == [(1, 10), (2, 30)], "Ada makes a Delta table, changes it and reads it back", rows)

    print("Permissions through Spark")
    read = "SELECT sum(amount) FROM main.sales.orders"
    refused(lambda: spark_of("spark-ben", ben).sql(read).collect(), "Ben can't read it before being allowed to")
    # A notebook's session outlives the token that it began with.
    later = spark_of("spark-ben", ben)
    later.conf.unset("spark.sql.catalog.main.token")
    later.conf.set("spark.sql.catalog.main.auth.type", "org.datawell.KeyFile")
    later.conf.set("spark.sql.catalog.main.auth.file", "/tmp/key-of-later")
    give_key(later, ben)
    later.range(5).createOrReplaceTempView("mine")
    refused(lambda: later.sql(read).collect(), "a session with Ben's token can't read it either")
    give_key(later, ada)
    rows = later.sql(f"SELECT (SELECT count(*) FROM mine), ({read})").collect()
    expect(tuple(rows[0]) == (5, 40), "with Ada's token the same session can, and keeps its views", rows)
    # This can't show that a query which runs for over an hour goes on with the new key.
    # The query waits for a file, so that it can't end before the key has changed.
    from pyspark.sql.functions import sum as total, udf

    def hold(amount):
        import os
        import time
        for _ in range(2000):
            if os.path.exists("/tmp/go-on"):
                return amount
            time.sleep(0.1)
        raise TimeoutError("nobody let the query go on")

    def let_go():
        open("/tmp/go-on", "w").close()

    came, began = [], threading.Event()
    later.registerProgressHandler(lambda stages, inflight_tasks, operation_id, done: inflight_tasks and began.set())
    held = later.table("main.sales.orders").coalesce(1).select(udf(hold, "int")("amount").alias("amount")).agg(total("amount"))
    query = threading.Thread(target=lambda: came.append(held.collect()[0][0]), daemon=True)
    query.start()
    expect(began.wait(60), "a query of the table begins")
    later.clearProgressHandlers()
    give_key(later, token_of(ADA))
    expect(query.is_alive(), "the key changes while a query runs")
    later.range(1).select(udf(let_go, "string")()).collect()
    query.join(240)
    expect(came == [40] and later.table("mine").count() == 5, "and that doesn't disturb the query", came)
    give_key(later, ben)
    refused(lambda: later.sql(read).collect(), "with Ben's again it can't")
    change("catalog", "main", BEN, ["USE CATALOG"])
    change("schema", "main.sales", BEN, ["USE SCHEMA"])
    refused(lambda: spark_of("spark-ben", ben).sql(read).collect(), "seeing the schema isn't enough")
    change("table", "main.sales.orders", BEN, ["SELECT"])
    bens = spark_of("spark-ben", ben)
    expect(bens.sql(read).collect()[0][0] == 40, "Ben can read it once allowed to")
    refused(lambda: bens.sql("SELECT * FROM main.sales.salaries").collect(), "Ben can't read the table beside it")
    refused(lambda: bens.sql("INSERT INTO main.sales.orders VALUES (3, 1)").collect(), "Ben can't change what they may only read")

    print("A key for one table")
    status, given, orders = keys_for(ben, "main.sales.orders")
    expect(status == 200, "Ben gets a key for the table that they may read", given)
    status, answer, salaries = keys_for(ben, "main.sales.salaries")
    expect(status == 403, "Ben gets no key for the other table", (status, answer))
    status, answer, _ = keys_for(ben, "main.sales.orders", "READ_WRITE")
    expect(status == 403, "Ben gets no key for writing", (status, answer))
    minutes = (given["expiration_time"] / 1000 - time.time()) / 60
    expect(0 < minutes <= 61, f"the key ends in {minutes:.0f} minutes")

    ada_all = keys_for(ada, "main.sales.salaries")[1]
    target = storage_with(ada_all).list_objects_v2(Bucket="datawell", Prefix=salaries + "/")["Contents"][0]["Key"]
    storage = storage_with(given)
    files = storage.list_objects_v2(Bucket="datawell", Prefix=orders + "/").get("Contents", [])
    expect(files and storage.get_object(Bucket="datawell", Key=files[0]["Key"])["Body"].read(), "the key opens the table's files")
    storage_refuses(lambda: storage.get_object(Bucket="datawell", Key=target), "the key doesn't open the other table's files")
    storage_refuses(lambda: storage.list_objects_v2(Bucket="datawell", Prefix=salaries + "/"), "the key doesn't list the other table's files")
    storage_refuses(lambda: storage.list_objects_v2(Bucket="datawell"), "the key doesn't list the whole bucket")
    storage_refuses(lambda: storage.put_object(Bucket="datawell", Key=orders + "/x", Body=b"x"), "the key can't write")
    storage_refuses(lambda: storage.delete_object(Bucket="datawell", Key=files[0]["Key"]), "the key can't delete")
    storage_refuses(lambda: storage.copy_object(Bucket="datawell", Key=orders + "/x", CopySource={"Bucket": "datawell", "Key": target}),
                    "the key can't copy the other table's files")

    print("Turning that key into a stronger one")
    anything = json.dumps({"Version": "2012-10-17", "Statement": [
        {"Effect": "Allow", "Action": ["s3:*"], "Resource": ["arn:aws:s3:::*"]}]})
    everyone = json.dumps({"Version": "2012-10-17", "Statement": [
        {"Effect": "Allow", "Principal": "*", "Action": ["s3:GetObject"], "Resource": ["arn:aws:s3:::datawell/*"]}]})
    storage_refuses(lambda: storage_with(given, "sts").assume_role(
        RoleArn="arn:aws:iam::000000000000:role/datawell", RoleSessionName="more", Policy=anything), "it can't ask for another key")
    storage_refuses(lambda: storage.put_bucket_policy(Bucket="datawell", Policy=everyone), "it can't open the bucket to everyone")
    # RustFS itself would answer several of these to any key, so the gateway has to refuse them.
    account = json.dumps({"accessKey": "madeupkey", "secretKey": "madeupsecret", "name": "more"}).encode()
    for method, path, body in (
        ("GET", "/rustfs/admin/v3/accountinfo", b""),
        ("GET", "/rustfs/admin/v3/is-admin", b""),
        ("GET", "/rustfs/admin/v3/list-service-accounts", b""),
        ("GET", "/rustfs/admin/v3/list-access-keys-bulk?listType=all", b""),
        ("GET", "/rustfs/admin/v3/list-users", b""),
        ("DELETE", "/rustfs/admin/v3/delete-service-accounts?accessKey=madeupkey", b""),
        ("PUT", "/rustfs/admin/v3/add-service-accounts", account),
        ("GET", "/minio/admin/v3/accountinfo", b""),
        ("GET", "//rustfs/admin/v3/accountinfo", b""),
        ("GET", "/%72ustfs/admin/v3/accountinfo", b""),
        ("GET", "/datawell/../rustfs/admin/v3/accountinfo", b""),
        ("GET", "/datawell/%2e%2e/rustfs/admin/v3/accountinfo", b""),
        ("GET", "/datawell/..%2frustfs/admin/v3/accountinfo", b""),
        ("GET", STORAGE + "/rustfs/admin/v3/accountinfo", b""),
        ("GET", "/", b""),
        ("GET", "/datawell-other/x", b""),
        ("POST", "/", b"Action=AssumeRole&Version=2011-06-15"),
    ):
        status = signed(given, method, path, body)
        expect(status == 403, f"it can't {method} {path}", status)
    status = signed(given, "GET", "/datawell/" + files[0]["Key"])
    expect(status == 200, "signed the same way, it still opens the table's files", status)

    print("Going around the table's name")
    folder = "s3://datawell/" + salaries
    refused(lambda: bens.sql(f"SELECT * FROM delta.`{folder}`").collect(), "Ben can't read the other table by its folder")
    for url in ("s3://datawell", folder):
        status, answer = call("POST", f"{UC}/temporary-path-credentials", ben, {"url": url, "operation": "PATH_READ"})
        expect(status == 403, f"Ben gets no key for {'the bucket' if url != folder else 'that folder'}", (status, answer))
    status, answer = call("GET", f"{UC}/permissions/table/main.sales.salaries", ben)
    expect(status == 403 or not answer.get("privilege_assignments"), "Ben doesn't see who may use the other table", (status, answer))
    status, answer = call("PATCH", f"{UC}/permissions/table/main.sales.salaries", ben,
                          {"changes": [{"principal": BEN, "add": ["SELECT"], "remove": []}]})
    expect(status == 403, "Ben can't give themself access", (status, answer))

    print("Taking access away")
    change("table", "main.sales.orders", BEN, remove=["SELECT"])
    status, answer, _ = keys_for(ben, "main.sales.orders")
    expect(status == 403, "Ben gets no new key", (status, answer))
    refused(lambda: spark_of("spark-ben", ben).sql(read).collect(), "a new session of Ben's is refused")
    refused(lambda: bens.sql(read).collect(), "Ben's session from before is refused too")
    try:
        storage.get_object(Bucket="datawell", Key=files[0]["Key"])["Body"].read()
        print(f"note  the key from before still opens the table's files, until it ends in {minutes:.0f} minutes")
    except ClientError:
        print("note  the key from before no longer works")



threading.Thread(target=HTTPServer(("0.0.0.0", 8000), Issuer).serve_forever, daemon=True).start()
try:
    after_restart() if sys.argv[1:] == ["again"] else main()
except BaseException as error:  # a query that still runs would hold up the end
    traceback.print_exception(error)
    sys.stdout.flush(), sys.stderr.flush()
    os._exit(1)
print(f"{passed} checks passed")
