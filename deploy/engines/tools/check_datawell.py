"""End-to-end C1 check for DataWell + Unity Catalog (provider=opa) + Spark + RustFS.

Covers C1 Steps 2, 5 and 6 against the real compiled DataWell server, Unity Catalog
0.8.0 (provider=opa), Spark Connect 4.3.0, and RustFS. Never prints keys or tokens.
"""

import io
import json
import os
import sys
import time
import traceback
import urllib.error
import urllib.parse
import urllib.request

import boto3
import jwt
import pyarrow as pa
import pyarrow.parquet as pq
from botocore.config import Config
from botocore.exceptions import ClientError
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from pyspark.sql import SparkSession

DATAWELL = os.environ.get("DATAWELL_URL", "http://datawell:8080")
CATALOG = os.environ.get("CATALOG_URL", "http://catalog:8080")
STORAGE = os.environ.get("STORAGE_URL", "http://files:9000")
SPARK_HOST = os.environ.get("SPARK_HOST", "spark")
KEY_FILE = os.environ.get("SIGNING_KEY_FILE", "/keys/signing-key.pem")
UC = "/api/2.1/unity-catalog"

passed = 0


def ok(msg):
    global passed
    passed += 1
    print(f"ok    {msg}")


def expect(cond, msg, detail=""):
    if not cond:
        raise SystemExit(f"FAILED {msg}\n{detail}")
    ok(msg)


def http_call(base, method, path, token=None, body=None, form=None, cookie=None):
    data, headers = None, {}
    if token:
        headers["Authorization"] = "Bearer " + token
    if cookie:
        headers["Cookie"] = cookie
    if body is not None:
        data, headers["Content-Type"] = json.dumps(body).encode(), "application/json"
    if form is not None:
        data = urllib.parse.urlencode(form).encode()
        headers["Content-Type"] = "application/x-www-form-urlencoded"
    req = urllib.request.Request(base + path, data, headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            raw = resp.read()
            try:
                return resp.status, json.loads(raw or b"{}"), resp.headers.get_all("Set-Cookie") or []
            except ValueError:
                return resp.status, {"text": raw.decode(errors="replace")}, resp.headers.get_all("Set-Cookie") or []
    except urllib.error.HTTPError as err:
        raw = err.read()
        try:
            return err.code, json.loads(raw or b"{}"), []
        except ValueError:
            return err.code, {"text": raw.decode(errors="replace")}, []


def sign_in_datawell(email, password="correct horse battery"):
    st, ans, cookies = http_call(DATAWELL, "POST", "/datawell/1/session", body={"email": email, "password": password})
    expect(st == 200 and cookies, f"sign in to DataWell as {email}", (st, ans))
    cookie = cookies[0].split(";", 1)[0]
    st, tok_ans, _ = http_call(DATAWELL, "POST", "/api/2.0/token/create", body={"comment": "c1-check"}, cookie=cookie)
    expect(st == 200 and tok_ans.get("token_value"), f"create DataWell token for {email}", (st, tok_ans))
    return tok_ans["token_value"], cookie


def uc_token_for(email, priv_key, kid):
    now = int(time.time())
    ident = jwt.encode(
        {"iss": DATAWELL, "aud": "datawell-catalog", "sub": email, "email": email, "iat": now, "exp": now + 300},
        priv_key, algorithm="RS256", headers={"kid": kid},
    )
    st, ans, _ = http_call(CATALOG, "POST", "/api/1.0/unity-control/auth/tokens", form={
        "grant_type": "urn:ietf:params:oauth:grant-type:token-exchange",
        "requested_token_type": "urn:ietf:params:oauth:token-type:access_token",
        "subject_token_type": "urn:ietf:params:oauth:token-type:id_token",
        "subject_token": ident,
    })
    expect(st == 200 and ans.get("access_token"), f"exchange DataWell-signed ID token for UC token ({email})", (st, ans))
    return ans["access_token"]


def spark_of(uc_token, *catalogs):
    session = SparkSession.builder.remote(f"sc://{SPARK_HOST}:15002").config("spark.sql.catalog.main.token", uc_token)
    for name in catalogs:
        catalog = f"spark.sql.catalog.{name}"
        session = session.config(catalog, "io.unitycatalog.spark.UCSingleCatalog").config(f"{catalog}.uri", CATALOG).config(f"{catalog}.token", uc_token)
    return session.create()


def spark_refused(fn, what):
    try:
        res = fn()
    except Exception as exc:
        text = str(exc)
        if any(w in text for w in ("PERMISSION_DENIED", "Access denied", "403", "AccessDenied")):
            return ok(what)
        raise SystemExit(f"FAILED {what}: unexpected error:\n{text[:1000]}")
    raise SystemExit(f"FAILED {what}: succeeded with {res}")


def share(tok, on, who, add=(), remove=(), want=200):
    st, ans, _ = http_call(DATAWELL, "PATCH", f"{UC}/permissions/{on}", token=tok, body={
        "changes": [{"principal": who, "add": list(add), "remove": list(remove)}],
    })
    expect(st == want, f"{on}, {who}: +{list(add)} -{list(remove)} gives {want}", (st, ans))


def s3_client(creds):
    aws = creds["aws_temp_credentials"]
    return boto3.client(
        "s3",
        endpoint_url=STORAGE,
        region_name="us-east-1",
        aws_access_key_id=aws["access_key_id"],
        aws_secret_access_key=aws["secret_access_key"],
        aws_session_token=aws["session_token"],
        config=Config(s3={"addressing_style": "path"}, retries={"max_attempts": 1}),
    )


def main():
    mode = sys.argv[1] if len(sys.argv) > 1 else "phase1"

    if mode == "down":
        # While DataWell is down, catalog must fail closed (503 UNAVAILABLE).
        with open("/tmp/saved-uc-token") as f:
            tok = f.read().strip()
        st, ans, _ = http_call(CATALOG, "GET", f"{UC}/catalogs", token=tok)
        expect(st == 503, "catalog refuses everything (503) while DataWell is down", (st, ans))
        return

    if mode == "recovered":
        adm_tok, _ = sign_in_datawell("admin@example.com")
        # After a container stop/start, the catalog's JVM may cache datawell's old IP
        # for up to its default 30s DNS TTL; wait for recovery without restarting catalog.
        deadline = time.time() + 40
        st, ans = 503, {}
        while time.time() < deadline:
            st, ans, _ = http_call(DATAWELL, "GET", f"{UC}/tables/main.sales.managed_orders", token=adm_tok)
            if st == 200:
                break
            if st != 503:
                break
            time.sleep(2)
        expect(st == 200 and ans.get("name") == "managed_orders", "catalog answers again once DataWell returns without catalog restart", (st, ans))
        return

    if mode == "phase2":
        with open("/tmp/state.json") as f:
            state = json.load(f)
        ben_tok = state["ben_tok"]
        ben_uc = state["ben_uc"]
        managed_id = state["managed_id"]
        ada_tok = state["ada_tok"]
        schema, table = "schema/main.sales", "table/main.sales.managed_orders"
        orders = "SELECT * FROM main.sales.managed_orders ORDER BY id"

        # C2: Ada owns the schema, so Ada shares. First with everyone, through their group.
        share(ben_tok, table, "ben@example.com", ["SELECT"], want=404)
        share(ada_tok, schema, "account users", ["USE_SCHEMA", "SELECT"])
        sp_ben = spark_of(ben_uc)
        rows = [tuple(r) for r in sp_ben.sql(orders).collect()]
        expect(rows == [(1, 10), (2, 20)], "Ben reads through a group, with a right on the schema", rows)
        share(ada_tok, schema, "account users", remove=["USE_SCHEMA", "SELECT"])
        spark_refused(lambda: sp_ben.sql(orders).collect(), "without the right, Ben's running session is refused")

        # A team that looks after a schema together makes tables there from Spark.
        share(ada_tok, schema, "ben@example.com", ["CREATE_TABLE"], want=400)
        share(ada_tok, schema, "ben@example.com", ["ALL_PRIVILEGES", "MANAGE"])
        sp_ben.sql("CREATE TABLE main.sales.bens (id INT) USING delta TBLPROPERTIES ('delta.feature.catalogManaged' = 'supported')")
        sp_ben.sql("INSERT INTO main.sales.bens VALUES (5)")
        rows = [tuple(r) for r in sp_ben.sql("SELECT * FROM main.sales.bens").collect()]
        expect(rows == [(5,)], "Ben makes a table in a schema that they manage", rows)
        st, made, _ = http_call(DATAWELL, "GET", f"{UC}/tables/main.sales.bens", token=ada_tok)
        expect(st == 200 and made.get("table_id"), "Ada sees Ben's table", (st, made))
        maker_key = f"{UC}/delta/v1/staging-tables/{made['table_id']}/credentials"
        st, _, _ = http_call(CATALOG, "GET", maker_key, token=ben_uc)
        expect(st == 200, "the maker of a table gets a key for it", st)
        share(ada_tok, schema, "ben@example.com", remove=["ALL_PRIVILEGES", "MANAGE"])
        st, _, _ = http_call(CATALOG, "GET", maker_key, token=ben_uc)
        expect(st == 403, "without the use of the schema, its maker gets no key", st)
        spark_refused(lambda: sp_ben.sql(orders).collect(), "without MANAGE and the rest, Ben reads nothing of Ada's")

        # Now this one table only, for reading.
        share(ada_tok, schema, "ben@example.com", ["USE_SCHEMA"])
        share(ada_tok, table, "ben@example.com", ["SELECT"])
        share(ben_tok, table, "ben@example.com", ["MODIFY"], want=403)
        st, tbl, _ = http_call(DATAWELL, "GET", f"{UC}/tables/main.sales.managed_orders", token=ben_tok)
        expect(st == 200, "Ben sees main.sales.managed_orders after being given access", (st, tbl))
        st, creds, _ = http_call(DATAWELL, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", token=ben_tok, body={
            "table_id": managed_id, "operation": "READ",
        })
        expect(st == 200 and creds.get("aws_temp_credentials"), "Ben gets READ key after grant", (st, creds))
        st, _, _ = http_call(DATAWELL, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", token=ben_tok, body={
            "table_id": managed_id, "operation": "READ_WRITE",
        })
        expect(st == 403, "Ben still refused READ_WRITE key on read-only table", st)
        rows = [tuple(r) for r in spark_of(ben_uc).sql(orders).collect()]
        expect(rows == [(1, 10), (2, 20)], "Ben reads Ada's managed table from Spark after grant", rows)
        spark_refused(lambda: sp_ben.sql("INSERT INTO main.sales.managed_orders VALUES (3, 30)"), "Ben may read and not write")
        spark_refused(lambda: sp_ben.sql("SELECT * FROM main.sales.ext_orders").collect(), "another table in the same schema stays closed")
        # The key for one table opens that one and no other.
        s3 = s3_client(creds)
        own = state["managed_loc"].removeprefix("s3://datawell/") + "/"
        first = s3.list_objects_v2(Bucket="datawell", Prefix=own)["Contents"][0]["Key"]
        expect(s3.get_object(Bucket="datawell", Key=first)["Body"].read(), "the key reads a file of its own table")
        for what, fn in (
            ("list", lambda: s3.list_objects_v2(Bucket="datawell", Prefix="ext/orders/")),
            ("read", lambda: s3.get_object(Bucket="datawell", Key="ext/orders/part-0.parquet")),
        ):
            try:
                fn()
            except ClientError as exc:
                expect(exc.response["ResponseMetadata"]["HTTPStatusCode"] == 403, f"the key for one table doesn't {what} another", str(exc))
            else:
                raise SystemExit(f"FAILED the key for one table can {what} another")
        # Spark asks the catalog for a key by a table's name. By its folder there is none, also
        # for people who may read the table.
        folder = "SELECT * FROM delta.`" + state["managed_loc"] + "`"
        for who, uc_token in (("Ada", state["ada_uc"]), ("Ben", ben_uc)):
            try:
                got = spark_of(uc_token).sql(folder).collect()
            except Exception as exc:
                expect("No AWS Credentials provided" in str(exc), f"{who} has no key to read a table by its folder", str(exc)[:1000])
            else:
                raise SystemExit(f"FAILED {who} read a table by its folder: {got}")

        # Deactivate Ben -> immediate refusal on DataWell API AND on UC/Spark!
        adm_cookie = state["adm_cookie"]
        ben_id = state["ben_id"]
        st, _, _ = http_call(DATAWELL, "PUT", f"/datawell/1/people/{ben_id}", cookie=adm_cookie, body={"active": False})
        expect(st == 204, "admin deactivates Ben", st)
        st, _, _ = http_call(DATAWELL, "GET", f"{UC}/tables/main.sales.managed_orders", token=ben_tok)
        expect(st == 401, "deactivated Ben gets 401 through DataWell", st)
        spark_refused(lambda: spark_of(ben_uc).sql("SELECT * FROM main.sales.managed_orders").collect(), "deactivated Ben gets nothing from Spark")
        print(f"phase2: {passed} checks passed")
        return

    # --- phase1: Steps 2, 5, and 6 ---
    st, disc, _ = http_call(DATAWELL, "GET", "/.well-known/openid-configuration")
    expect(st == 200 and disc.get("issuer") == DATAWELL, "DataWell publishes OpenID discovery", (st, disc))
    st, jwks, _ = http_call(DATAWELL, "GET", "/.well-known/jwks.json")
    expect(st == 200 and len(jwks.get("keys") or []) >= 1, "DataWell publishes public JWKS", (st, jwks))
    kid = jwks["keys"][0]["kid"]
    with open(KEY_FILE, "rb") as f:
        priv_key = serialization.load_pem_private_key(f.read(), password=None)

    adm_tok, adm_cookie = sign_in_datawell("admin@example.com")
    ada_tok, _ = sign_in_datawell("ada@example.com")
    ben_tok, _ = sign_in_datawell("ben@example.com")
    demote_tok, _ = sign_in_datawell("demote@example.com")

    # Trigger lazy SCIM creation with externalId via DataWell API.
    for label, tok in (("admin", adm_tok), ("ada", ada_tok), ("ben", ben_tok), ("demote", demote_tok)):
        st, ms, _ = http_call(DATAWELL, "GET", f"{UC}/current-metastore-assignment", token=tok)
        expect(st == 200 and ms.get("workspace_id") == 1, f"{label} reads current-metastore-assignment", (st, ms))

    # Forged key is rejected by Unity Catalog.
    other_key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    now = int(time.time())
    forged = jwt.encode(
        {"iss": DATAWELL, "aud": "datawell-catalog", "sub": "ada@example.com", "email": "ada@example.com", "iat": now, "exp": now + 300},
        other_key, algorithm="RS256", headers={"kid": kid},
    )
    st, ans, _ = http_call(CATALOG, "POST", "/api/1.0/unity-control/auth/tokens", form={
        "grant_type": "urn:ietf:params:oauth:grant-type:token-exchange",
        "requested_token_type": "urn:ietf:params:oauth:token-type:access_token",
        "subject_token_type": "urn:ietf:params:oauth:token-type:id_token",
        "subject_token": forged,
    })
    expect(st in (400, 401), "Unity Catalog refuses token signed by another key", (st, ans))

    ada_uc = uc_token_for("ada@example.com", priv_key, kid)
    ben_uc = uc_token_for("ben@example.com", priv_key, kid)
    demote_uc = uc_token_for("demote@example.com", priv_key, kid)
    with open("/tmp/saved-uc-token", "w") as f:
        f.write(ada_uc)

    # Admin creates schema main.sales and transfers ownership to Ada.
    st, sch, _ = http_call(DATAWELL, "POST", f"{UC}/schemas", token=adm_tok, body={"catalog_name": "main", "name": "sales"})
    expect(st == 200, "admin creates schema main.sales", (st, sch))
    sales_id = sch["schema_id"]
    st, sch_upd, _ = http_call(DATAWELL, "PATCH", f"{UC}/schemas/main.sales", token=adm_tok, body={"owner": "ada@example.com"})
    expect(st == 200 and sch_upd.get("owner") == "ada@example.com", "admin transfers main.sales to Ada", (st, sch_upd))

    # Admin creates an EXTERNAL Delta table through DataWell; verify place guards.
    st, _, _ = http_call(DATAWELL, "POST", f"{UC}/tables", token=adm_tok, body={
        "catalog_name": "main", "schema_name": "sales", "name": "bad_file",
        "table_type": "EXTERNAL", "data_source_format": "DELTA", "storage_location": "file:///secrets",
    })
    expect(st == 400, "DataWell refuses file:///secrets table location", st)
    st, _, _ = http_call(DATAWELL, "POST", f"{UC}/tables", token=ada_tok, body={
        "catalog_name": "main", "schema_name": "sales", "name": "ada_ext",
        "table_type": "EXTERNAL", "data_source_format": "DELTA", "storage_location": "s3://datawell/ext/ada_ext",
    })
    expect(st == 403, "DataWell refuses non-admin choosing storage_location", st)
    st, ext_tbl, _ = http_call(DATAWELL, "POST", f"{UC}/tables", token=adm_tok, body={
        "catalog_name": "main", "schema_name": "sales", "name": "ext_orders",
        "table_type": "EXTERNAL", "data_source_format": "PARQUET", "storage_location": "s3://datawell/ext/orders",
        "columns": [
            {"name": "id", "type_text": "int", "type_name": "INT", "type_json": '{"name":"id","type":"integer","nullable":true,"metadata":{}}', "position": 0},
            {"name": "amount", "type_text": "int", "type_name": "INT", "type_json": '{"name":"amount","type":"integer","nullable":true,"metadata":{}}', "position": 1},
        ],
    })
    expect(st == 200 and ext_tbl.get("table_id"), "admin creates EXTERNAL table through DataWell", (st, ext_tbl))
    # Upload a Parquet file using temporary READ_WRITE credentials minted through DataWell.
    st_ec, ext_creds, _ = http_call(DATAWELL, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", token=adm_tok, body={
        "table_id": ext_tbl["table_id"], "operation": "READ_WRITE",
    })
    expect(st_ec == 200 and ext_creds.get("aws_temp_credentials"), "admin gets READ_WRITE key for external table through DataWell", (st_ec, ext_creds))
    buf = io.BytesIO()
    pq.write_table(pa.table({"id": pa.array([7], type=pa.int32()), "amount": pa.array([70], type=pa.int32())}), buf)
    s3_client(ext_creds).put_object(Bucket="datawell", Key="ext/orders/part-0.parquet", Body=buf.getvalue())
    ok("uploaded Parquet data to external table using DataWell temp credentials")
    # Also verify omitted columns works for EXTERNAL DELTA tables.
    st_ed, delta_ext, _ = http_call(DATAWELL, "POST", f"{UC}/tables", token=adm_tok, body={
        "catalog_name": "main", "schema_name": "sales", "name": "ext_delta_empty",
        "table_type": "EXTERNAL", "data_source_format": "DELTA", "storage_location": "s3://datawell/ext/delta_empty",
    })
    expect(st_ed == 200 and delta_ext.get("table_id"), "admin creates EXTERNAL DELTA table with omitted columns", (st_ed, delta_ext))
    st, _, _ = http_call(DATAWELL, "POST", f"{UC}/tables", token=adm_tok, body={
        "catalog_name": "main", "schema_name": "sales", "name": "overlap_tbl",
        "table_type": "EXTERNAL", "data_source_format": "DELTA", "storage_location": "s3://datawell/ext/orders/sub",
    })
    expect(st == 400, "DataWell refuses overlapping table location", st)

    # Ada creates a MANAGED Delta table from Spark in main.sales (which Ada owns), and Spark reads BOTH!
    sp_ada = spark_of(ada_uc)
    sp_ada.sql(
        "CREATE TABLE main.sales.managed_orders (id INT, amount INT) USING delta "
        "TBLPROPERTIES ('delta.feature.catalogManaged' = 'supported')"
    )
    sp_ada.sql("INSERT INTO main.sales.managed_orders VALUES (1, 10), (2, 20)")
    rows = [tuple(r) for r in sp_ada.sql("SELECT * FROM main.sales.managed_orders ORDER BY id").collect()]
    expect(rows == [(1, 10), (2, 20)], "Ada creates managed table from Spark and reads it back", rows)

    ext_rows = [tuple(r) for r in sp_ada.sql("SELECT * FROM main.sales.ext_orders").collect()]
    expect(ext_rows == [(7, 70)], "Spark reads external table created through DataWell", ext_rows)

    # A catalog made while Spark runs. Only a session's own settings name it, with that person's token.
    st, later, _ = http_call(DATAWELL, "POST", f"{UC}/catalogs", token=adm_tok, body={"name": "later", "storage_root": "s3://datawell/later"})
    expect(st == 200, "admin creates the catalog later while Spark runs", (st, later))
    st, sch, _ = http_call(DATAWELL, "POST", f"{UC}/schemas", token=adm_tok, body={"catalog_name": "later", "name": "stock"})
    expect(st == 200, "admin creates schema later.stock", (st, sch))
    share(adm_tok, "catalog/later", "ada@example.com", add=["USE_CATALOG"])
    st, sch, _ = http_call(DATAWELL, "PATCH", f"{UC}/schemas/later.stock", token=adm_tok, body={"owner": "ada@example.com"})
    expect(st == 200, "admin transfers later.stock to Ada", (st, sch))
    sp_later = spark_of(ada_uc, "later")
    sp_later.sql(
        "CREATE TABLE later.stock.items (id INT) USING delta "
        "TBLPROPERTIES ('delta.feature.catalogManaged' = 'supported')"
    )
    sp_later.sql("INSERT INTO later.stock.items VALUES (5)")
    both = [tuple(r) for r in sp_later.sql("SELECT i.id, o.id FROM later.stock.items i, main.sales.ext_orders o").collect()]
    expect(both == [(5, 7)], "Ada reads both catalogs in one session", both)
    spark_refused(lambda: spark_of(ben_uc, "later").sql("SELECT * FROM later.stock.items").collect(), "Ben may not read later.stock.items")

    st, managed_tbl, _ = http_call(DATAWELL, "GET", f"{UC}/tables/main.sales.managed_orders", token=ada_tok)
    expect(st == 200 and managed_tbl.get("table_id"), "Ada reads managed_orders through DataWell", (st, managed_tbl))
    managed_id = managed_tbl["table_id"]
    managed_loc = managed_tbl["storage_location"]

    # Ben cannot see managed_orders, cannot get a key (including while unfinalized as a staging table), and cannot make a table in Ada's schema.
    st, _, _ = http_call(DATAWELL, "GET", f"{UC}/tables/main.sales.managed_orders", token=ben_tok)
    expect(st == 404, "Ben gets 404 for hidden managed table", st)
    st, ex, _ = http_call(DATAWELL, "GET", f"{UC}/tables/main.sales.managed_orders/exists", token=ben_tok)
    expect(st == 200 and ex.get("table_exists") is False, "Ben gets table_exists=false", (st, ex))
    st, _, _ = http_call(DATAWELL, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", token=ben_tok, body={
        "table_id": managed_id, "operation": "READ",
    })
    expect(st == 404, "Ben gets 404 for hidden table credentials", st)

    # Unfinalized staging table in main.sales: Ada gets write key, Ben gets 403!
    st, staged, _ = http_call(CATALOG, "POST", f"{UC}/staging-tables", token=ada_uc, body={
        "catalog_name": "main", "schema_name": "sales", "name": "unfinished_tbl",
    })
    expect(st == 200 and staged.get("id"), "Ada creates unfinalized staging table", (st, staged))
    st, _, _ = http_call(CATALOG, "POST", f"{UC}/temporary-table-credentials", token=ben_uc, body={
        "table_id": staged["id"], "operation": "READ",
    })
    expect(st == 403, "Ben gets no key for Ada's unfinalized staging table", st)
    spark_refused(
        lambda: spark_of(ben_uc).sql(
            "CREATE TABLE main.sales.ben_bad (id INT) USING delta TBLPROPERTIES ('delta.feature.catalogManaged' = 'supported')"
        ),
        "Ben may not create a table in Ada's schema",
    )

    # Direct-at-UC storage-place security check: even if Ada owns a schema and registers
    # file:///secrets or a subfolder of someone else's table straight at UC, no key or content leaks!
    st, file_tbl, _ = http_call(CATALOG, "POST", f"{UC}/tables", token=ada_uc, body={
        "catalog_name": "main", "schema_name": "sales", "name": "direct_file",
        "table_type": "EXTERNAL", "data_source_format": "DELTA",
        "storage_location": "file:///secrets", "columns": [],
    })
    expect(st == 200 and file_tbl.get("table_id"), "Ada registers direct file:///secrets table at UC", (st, file_tbl))
    st_k, ans_k, _ = http_call(CATALOG, "POST", f"{UC}/temporary-table-credentials", token=ada_uc, body={
        "table_id": file_tbl["table_id"], "operation": "READ",
    })
    has_key = any(ans_k.get(f) for f in ("aws_temp_credentials", "azure_user_delegation_sas", "gcp_oauth_token", "r2_temp_credentials"))
    expect(not has_key, "direct file:///secrets table yields no storage credentials", (st_k, ans_k))
    try:
        got = sp_ada.sql("SELECT * FROM main.sales.direct_file").collect()
        raise SystemExit(f"FAILED direct file:///secrets returned rows: {got}")
    except Exception as exc:
        msg = str(exc)
        missing_markers = (
            "PATH_NOT_FOUND",
            "DELTA_TABLE_NOT_FOUND",
            "TABLE_OR_VIEW_NOT_FOUND",
            "FileNotFoundException",
            "NoSuchFileException",
            "does not exist",
            "is not a Delta table",
        )
        expect(
            any(m in msg for m in missing_markers),
            "direct file:///secrets fails in Spark only because folder or table is missing",
            msg[:500],
        )
    http_call(CATALOG, "DELETE", f"{UC}/tables/main.sales.direct_file", token=ada_uc)
    # Ben tries to register a table pointing inside Ada's managed_orders folder straight at UC (even if Ben owned another schema!).
    st_bs, _, _ = http_call(DATAWELL, "POST", f"{UC}/schemas", token=adm_tok, body={"catalog_name": "main", "name": "bens_own"})
    expect(st_bs == 200, "admin creates main.bens_own", st_bs)
    http_call(DATAWELL, "PATCH", f"{UC}/schemas/main.bens_own", token=adm_tok, body={"owner": "ben@example.com"})
    st_ov, ans_ov, _ = http_call(CATALOG, "POST", f"{UC}/tables", token=ben_uc, body={
        "catalog_name": "main", "schema_name": "bens_own", "name": "steal",
        "table_type": "EXTERNAL", "data_source_format": "DELTA",
        "storage_location": managed_loc.rstrip("/") + "/_delta_log", "columns": [],
    })
    expect(st_ov == 403, "Ben cannot register table inside Ada's table folder even in Ben's own schema", (st_ov, ans_ov))

    # Step 6: Running Spark session of demote@example.com loses access on very next query when admin is removed!
    sp_demote = spark_of(demote_uc)
    rows_d = [tuple(r) for r in sp_demote.sql("SELECT * FROM main.sales.managed_orders ORDER BY id").collect()]
    expect(rows_d == [(1, 10), (2, 20)], "demote@example.com reads Ada's table in Spark while admin", rows_d)
    st_dc, demote_creds, _ = http_call(DATAWELL, "POST", "/api/2.0/unity-catalog/temporary-table-credentials", token=demote_tok, body={
        "table_id": managed_id, "operation": "READ",
    })
    expect(st_dc == 200, "demote@example.com gets storage key while admin", st_dc)

    # Remove administrator flag via DataWell API.
    st, ppl, _ = http_call(DATAWELL, "GET", "/datawell/1/people", cookie=adm_cookie)
    demote_id = next(p["user"]["userId"] for p in ppl["values"] if p["user"].get("emailAddress") == "demote@example.com")
    ben_id = next(p["user"]["userId"] for p in ppl["values"] if p["user"].get("emailAddress") == "ben@example.com")
    st, _, _ = http_call(DATAWELL, "PUT", f"/datawell/1/people/{demote_id}", cookie=adm_cookie, body={"administrator": False})
    expect(st == 204, "admin removes administrator right from demote@example.com", st)

    # Immediately refused on DataWell API AND on the already-running Spark session!
    st, _, _ = http_call(DATAWELL, "GET", f"{UC}/tables/main.sales.managed_orders", token=demote_tok)
    expect(st == 404, "demoted admin loses DataWell API access on very next request", st)
    spark_refused(
        lambda: sp_demote.sql("SELECT * FROM main.sales.managed_orders").collect(),
        "demoted admin loses access on very next query in running Spark session",
    )
    # Previously issued S3 key still reads the table's files until expiry (known limit).
    prefix = managed_loc.removeprefix("s3://datawell/")
    objs = s3_client(demote_creds).list_objects_v2(Bucket="datawell", Prefix=prefix + "/").get("Contents", [])
    expect(len(objs) > 0, "existing storage key still works until it expires", len(objs))

    # Save state for phase2, in which Ada shares.
    with open("/tmp/state.json", "w") as f:
        json.dump({
            "adm_cookie": adm_cookie,
            "ada_tok": ada_tok,
            "ada_uc": ada_uc,
            "managed_loc": managed_loc,
            "ben_id": ben_id,
            "ben_tok": ben_tok,
            "ben_uc": ben_uc,
            "sales_id": sales_id,
            "managed_id": managed_id,
        }, f)
    print(f"phase1: {passed} checks passed")


if __name__ == "__main__":
    # Open Spark sessions keep threads alive, and after a failure Python would wait for them.
    try:
        main()
    except BaseException as exc:
        print(exc) if isinstance(exc, SystemExit) else traceback.print_exc()
        sys.stdout.flush()
        os._exit(1)
