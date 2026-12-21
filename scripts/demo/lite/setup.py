#!/usr/bin/env python3
"""Create a SQLite demo and register the available lite demo connections."""
import json
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import urllib.request

rowset = os.environ.get("ROWSET_BIN", shutil.which("rowset") or "rowset")
subprocess.run([rowset, "start"], check=True, stdout=subprocess.DEVNULL)
if sys.platform == "darwin":
    default = Path.home() / "Library/Application Support"
elif os.name == "nt":
    default = Path(os.environ["APPDATA"])
else:
    default = Path(os.environ.get("XDG_CONFIG_HOME", Path.home() / ".config"))
profile = Path(os.environ.get("ROWSET_DESKTOP_DIR", default / "Rowset/Community"))
state = json.loads((profile / "instance.json").read_text())
base = "http://127.0.0.1:" + str(state["port"])

def request(path, body=None, token=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    payload = json.dumps(body).encode() if body is not None else None
    with urllib.request.urlopen(urllib.request.Request(base + "/api" + path, data=payload, headers=headers), timeout=30) as response:
        return json.load(response)

ticket = request("/local/open", {}, state["key"])
token = request("/auth/local", ticket)["accessToken"]
demo_dir = profile / "demo-lite"
demo_dir.mkdir(mode=0o700, exist_ok=True)
database = demo_dir / "sqlite-demo.sqlite3"
with sqlite3.connect(database) as conn:
    conn.executescript("""
    CREATE TABLE IF NOT EXISTS customers(id INTEGER PRIMARY KEY, name TEXT, city TEXT);
    CREATE TABLE IF NOT EXISTS orders(id INTEGER PRIMARY KEY, customer_id INTEGER, total NUMERIC, status TEXT);
    INSERT OR IGNORE INTO customers VALUES (1,'Ayşe','İstanbul'),(2,'Can','Ankara'),(3,'Deniz','İzmir');
    INSERT OR IGNORE INTO orders VALUES (101,1,125.50,'paid'),(102,2,89.90,'pending'),(103,1,240.00,'paid'),(104,3,45.00,'cancelled');
    """)
items = [("sqlite", "SQLite Lite", 1, str(database), "local", "")]
if "--sqlite-only" not in sys.argv:
    items.extend([
        ("postgres", "PostgreSQL Lite", 55432, "rowset_demo", "rowset", "rowset_demo"),
        ("mongodb", "MongoDB Lite", 57017, "rowset_demo", "", ""),
    ])
existing = request("/connections", token=token)["connections"] or []
saved = request("/saved-queries", token=token)["queries"] or []
for engine, name, port, dbname, user, password in items:
    connection = next((item for item in existing if item["name"] == name), None)
    if connection is None:
        connection = request("/connections", {
            "name": name, "engine": engine, "host": "127.0.0.1", "port": port,
            "database": dbname, "connectionUsername": user, "password": password,
            "environment": "dev", "tlsMode": "disable",
        }, token)
    query = "SELECT * FROM orders WHERE status = 'paid';"
    if engine == "postgres":
        query = "SELECT * FROM sales.orders WHERE status = 'paid';"
    if engine == "mongodb":
        query = 'db.orders.find({"status": "paid"}).sort({"total": -1})'
    if not any(item["connectionId"] == connection["id"] and item["name"] == "Paid orders" for item in saved):
        request("/saved-queries", {"connectionId": connection["id"], "name": "Paid orders", "sql": query}, token)
    check = request("/connections/" + connection["id"] + "/test", {}, token)
    if not check.get("ok"):
        raise RuntimeError(name + ": " + str(check.get("error")))
    print(name + " ready")
print("Run rowsetsh, select a Lite connection, then use F9 for Paid orders.")
