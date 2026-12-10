# The quack service of compose.yaml: a DuckDB server over Quack, with a
# table to read and edit, on plain HTTP (9494) and on HTTPS with the
# certificate DuckDB makes itself (9495). The database is in memory, so a
# restart starts it afresh.
import time

import duckdb

TOKEN = "dgopher"

con = duckdb.connect()
con.execute("INSTALL httpfs; INSTALL quack; LOAD quack")
con.execute("""
CREATE SCHEMA shop;
CREATE TABLE shop.orders (id INTEGER PRIMARY KEY, customer VARCHAR NOT NULL, total DECIMAL(12,2));
INSERT INTO shop.orders VALUES (1, 'ada', 12.50), (2, 'grace', 40.00), (3, 'linus', 7.25);
""")
for port, plain in ((9494, True), (9495, False)):
    con.execute(
        "SELECT * FROM quack_serve(?, token => ?, disable_ssl => ?, allow_other_hostname => true)",
        [f"quack:0.0.0.0:{port}", TOKEN, plain],
    )
print("serving", flush=True)
while True:
    time.sleep(3600)
