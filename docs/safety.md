# Safety model

DGopher is built to be used on production databases. This page describes
what it does to keep you from changing data by accident, how it handles
transactions, and how it keeps passwords safe.

Every statement goes through one policy,
[`internal/safety`](../internal/safety), before it reaches the server. A
statement the policy cannot classify counts as a write.

- [The policy at a glance](#the-policy-at-a-glance)
- [Read-only connections](#read-only-connections)
- [Large changes](#large-changes)
- [Preview a change](#preview-a-change)
- [Large scans](#large-scans)
- [Scripts and SQL files](#scripts-and-sql-files)
- [Transactions](#transactions)
- [Lost and idle connections](#lost-and-idle-connections)
- [Grid edits](#grid-edits)
- [How statements are classified](#how-statements-are-classified)
- [What the policy cannot catch](#what-the-policy-cannot-catch)
- [The AI chat's agents](#the-ai-chats-agents)
- [Secrets](#secrets)

## The policy at a glance

Each connection has an environment: development, staging or production.
The environment decides what asks first.

| Statement | Development | Staging | Production |
| --- | --- | --- | --- |
| Reads | run | run | run |
| Writes (`INSERT`, `UPDATE`, …) | run | run | ask |
| Schema changes (`CREATE`, `ALTER`, …) | run | ask | ask |
| Destructive statements (below) | ask | ask | ask, and you type the connection's name |
| Default commit mode | auto | auto | manual |

ClickHouse, Redis and the MongoDB console always use auto-commit.

![On a production connection, a DELETE without WHERE asks for the
connection's name to be typed before it runs](images/production-confirm.png)

### Destructive statements

These always ask, in every environment:

- `DROP` and `TRUNCATE`.
- Replacing a table, as `CREATE OR REPLACE TABLE`.
- `UPDATE` or `DELETE` without a `WHERE`, or with one that is always true:
  `WHERE 1=1`, `WHERE TRUE`, `id = id`, `t.id = id`, `1=1 AND 2=2`,
  MySQL's `&&`, `1 IN (1)`, `1 BETWEEN 0 AND 2`, `NULL IS NULL`, and casts
  such as `TRUE::bool` or `CAST(1 AS bool)`. This includes such a
  statement inside a `WITH`.
- ClickHouse `ALTER`s that lose rows: `CLEAR COLUMN`, `MODIFY TTL`,
  `MATERIALIZE TTL`, `REPLACE PARTITION`, `DETACH PARTITION` and
  `MOVE PARTITION … TO TABLE`.
- `ALTER … TRUNCATE PARTITION`.
- Redis `FLUSHALL`, `FLUSHDB`, `KEYS` and similar commands.
- MongoDB statements listed under [MongoDB](#mongodb).

### Redis

Redis commands that write follow the Writes row. Commands that need a
connection of their own, such as `SELECT`, `AUTH`, `MULTI`, `SUBSCRIBE`
and `MONITOR`, are refused everywhere. The console and the key browser
share a pool of connections, so such a command would affect the others.

### MongoDB

MongoDB shell statements follow Redis's rules
(`safety.ReviewMongo`): writes ask on production only, and schema changes
such as `createIndex` count as writes. Every statement is classified
before it is sent; the console runs no JavaScript, so nothing runs that
was not classified.

- **Writes:** inserts, updates, replaces, deletes, `findOneAndX`,
  `bulkWrite`, index and collection changes, an `aggregate` with `$out`
  or `$merge`, and an explained write. A `runCommand` counts as a read
  only when its command is a known read (`find`, `count`, `listX`,
  `serverStatus`, …); any other command, or one the app does not know,
  counts as a write. `adminCommand` and `commandHelp` are judged as the
  command they name.
- **Destructive, so they always ask** (with the name typed on
  production): `drop`, `dropDatabase`, `renameCollection`,
  `dropIndexes` and `dropIndex("*")`, `deleteMany`, `updateMany` and
  `remove` with an empty filter (and the same inside `bulkWrite` or a
  `runCommand`), `killOp`, and `shutdown`. `remove(filter, {justOne: …})`
  deletes one document when `justOne` is truthy as `mongosh` reads it,
  and every match otherwise.
- **A `deleteMany` or `updateMany` that asks** counts its matches first,
  and the question says how many (or that they could not be counted in
  time). There is no large-change limit as for SQL: the count only
  informs the question.
- **Document edits break the grid rule below.** Save applies the
  pending edits in one transaction where the server has transactions (a
  replica set or sharded cluster, not FerretDB): each edit must change
  exactly one document by its `_id`, or all roll back. An edit is an
  `updateOne` with `$set` and `$unset`, or, when a changed field's name
  holds a dot or starts with `$`, an `updateOne` with a pipeline that
  sets that field by its name with `$setField`; no edit replaces a whole
  document. On a standalone
  server or FerretDB they apply one at a time and stop at the first
  failure; the edits before it stay, and the confirmation says so before
  you save. Stop takes effect before the next edit; while a save runs,
  the tab refuses Find, Refresh, Discard, Load More and Fetch All, and
  while documents are read it refuses edits and Save. When the commit's
  result is unknown, the error says the save may or may not have
  happened.

## Read-only connections

A read-only connection refuses writes in two places:

- **In the app.** A statement the app cannot classify counts as a write
  and is refused.
- **On the server.** The app sets the server's own read-only mode:

  | Engine | Setting |
  | --- | --- |
  | PostgreSQL | `default_transaction_read_only` |
  | MySQL | `transaction_read_only` |
  | MariaDB | `tx_read_only`, which every release from 10.11 has |
  | TiDB | none: TiDB refuses the read-only setting (error 1235), so the app's check is the only one |
  | CockroachDB | `default_transaction_read_only`; the app also refuses `CREATE STATISTICS`, `EXPLAIN ANALYZE (DEBUG)`, any `crdb_internal` function but known reads, a `SET search_path` that names `crdb_internal`, and a `SET` or `RESET` of `allow_unsafe_internals`, which it lets through |
  | YugabyteDB | `default_transaction_read_only`; the app also refuses any `yb_` function but known reads, and a `SET` or `RESET` of `yb_disable_transactional_writes` or `yb_enable_upsert_mode`, which it lets through |
  | TimescaleDB | `default_transaction_read_only`; the app also refuses TimescaleDB's functions that change something, any function of its `_timescaledb_` schemas, a `SET search_path` that names one, and a `SET` or `RESET` of `timescaledb.restoring`, some of which it lets through |
  | SQL Server | none: SQL Server has no read-only session, so the app's check is the only one |
  | Oracle | `READ_ONLY` on each session, from 23ai; before 23ai, none, so the app's check is the only one (`SET TRANSACTION READ ONLY` would let autonomous transactions, `NEXTVAL`, `LOCK` and DDL through) |
  | ClickHouse | `readonly=2` |
  | SQLite | `mode=ro` with `query_only` |
  | DuckDB | `access_mode=READ_ONLY` |
  | DuckDB server (Quack) | none: Quack attaches no database read-only, so the app's check is the only one |
  | MotherDuck | none, but for a read-scaling token, which MotherDuck holds read-only |
  | MongoDB, FerretDB | none: MongoDB has no read-only session, so the app's check is the only one |

The app also refuses any statement that could switch read-only off: one
that contains `READ WRITE`, `set_config`, `read_only`, `readonly`,
`query_only`, `access_mode` or `read_write`, even inside a string or a
quoted name. Before it looks, it decodes PostgreSQL `U&"…"`, `U&'…'` and
`E'…'` escapes and ClickHouse backslash escapes, and it refuses any
`UESCAPE`.

This matters because the server's setting is not always enough. A
PostgreSQL session can turn its setting off with `SET`, and DuckDB's
setting does not cover a database attached `READ_WRITE`. The app refuses
both statements, so for these engines the app's check is the one that
holds.

## Large changes

On staging and production, in auto-commit, a statement that may change
many rows runs in a transaction of its own first: `UPDATE`, `DELETE`,
`MERGE`, `REPLACE`, or an upsert (`ON CONFLICT DO UPDATE`,
`ON DUPLICATE KEY UPDATE`, `INSERT OR REPLACE`).

If it changed more rows than the limit, the app asks whether to commit.
The limit is in **Settings → Safety → Large changes** (1,000 rows by
default; 0 turns the check off).

- If you do not agree, the change rolls back.
- A stopped run rolls back. Either way, the script stops.
- Closing the editor while it asks tells you what will roll back.
- In manual commit the transaction stays open anyway, and the editor shows
  its row count.

The count is the one the server reports. An upsert's or a `MERGE`'s count
includes the rows it inserts. MySQL counts the rows matched, changed or
not, and counts a row that `ON DUPLICATE KEY UPDATE` changes twice.

These changes are not held for a count:

- On DuckDB and in-memory SQLite. Their sessions share one connection and
  one transaction, and holding the change would take that transaction from
  the other editors.
- On a MySQL table without transactions, such as MyISAM. A rollback that
  could not undo such a table's changes says so.
- In a MySQL session with autocommit off: the change waits for your
  `COMMIT` anyway.
- `EXPLAIN ANALYZE`, MariaDB's `ANALYZE` of a statement, `RETURNING`, and
  a `WITH` that changes rows. Their rows are read, not counted.
- Run SQL File, imports, copies and generated rows. They ask once for
  everything they will run.

On production, applying grid changes or a row comparison that updates or
deletes more existing rows than the limit asks for the connection's name,
as an `UPDATE` without `WHERE` does.

## Preview a change

**Preview Changes** (⌥⌘E, in the menu beside Explain) shows the rows an
`UPDATE` or `DELETE` would change before it runs. Unlike DBeaver, which
has no such command, it reads them without changing anything:

- It rewrites the statement as a `SELECT` of the same table and `WHERE`,
  and counts them. The rewrite goes through the policy like any statement
  and runs as the editor's own reads, without a savepoint.
- On MySQL, an `UPDATE` whose `SET` value reads a column it sets before
  is refused: MySQL would read the new value, which the preview cannot
  show.
- An `UPDATE`'s preview shows each `SET` column's new value, tinted, beside
  the value it has now. A `DELETE`'s rows are tinted as deleted.
- **Run** runs the statement as it was previewed, through every check
  below. Edited since the preview, Run is unavailable until you preview
  again.
- It reads one table's rows. A statement that reads another table (`FROM`,
  `USING`, a join, a `WITH`, MySQL's forms of several tables), T-SQL's
  `OUTPUT` and `TOP … PERCENT`, and ClickHouse's `ALTER TABLE` mutations
  are refused, saying why, and nothing is sent.

On production, the confirmation of an `UPDATE` or `DELETE` the preview can
read also says how many rows it changes, counted just before it asks. A
count that takes more than 5 seconds, or fails, is said to, and the
confirmation still asks. Its **Preview Changes** button opens the preview
instead of running.

## Large scans

On production, each statement run from an editor is explained before it
runs. If its plan estimates that a step reads more rows of a table than
the limit, the app asks first, naming each such table, with **Show Plan**
to see the plan instead. DBeaver has no such check.

- The limit is in **Settings → Safety → Large scans** (1,000,000 rows by
  default; 0 turns the check off).
- It checks queries, `INSERT`, `UPDATE`, `DELETE`, `MERGE` and `REPLACE`,
  alone or in a script, but not schema changes, `SHOW`, `CALL`, `VACUUM`
  and other statements without a plan, Explain runs, Run SQL File or
  Redis.
- A write that asks on production anyway asks once, with both reasons. In
  a script, Run All covers these questions as it covers writes.
- The plan's estimate is the server's guess. The rows a step reads come
  from the plan on most engines, and from the table's statistics on
  PostgreSQL, TimescaleDB and YugabyteDB (`pg_class.reltuples`), so a
  table never analyzed is not checked. DuckDB estimates after its filters,
  so it may say fewer rows than it reads. SQLite plans give no estimates
  and are not checked.
- If the plan cannot be read, the statement runs, and the editor says it
  ran without the check and why.
- Inside an open transaction, the check and the count run behind a
  savepoint where the engine has them (the PostgreSQL and MySQL families
  and SQLite files, not DuckDB, in-memory SQLite, ClickHouse, SQL Server
  or Oracle), so their failure cannot abort the transaction. They are
  recorded in the audit log with their purpose; the savepoints, as every
  statement sent, in its [traffic](audit-log.md#traffic).
- After a lost connection, the statement is refused once, as before
  ([After a lost connection](#after-a-lost-connection)): the check and
  the count do not use up that refusal.

## Cloud storage

DuckDB reads files on S3, Google Cloud Storage, Azure and HTTPS
([Cloud files](features/cloud-files.md)). These rules hold on every DuckDB
connection:

- **No silent downloads.** DuckDB's automatic extension install is off;
  the app asks before downloading `httpfs`, `aws`, `azure`, `quack` or
  `motherduck`, and audits the download. One exception: once the user
  allows `motherduck`, its `LOAD` may fetch a newer `motherduck_impl`
  when MotherDuck releases one, as DuckDB's CLI does.
- **No secrets on disk.** Saved DuckDB secrets are off, so
  `CREATE PERSISTENT SECRET` is refused and `~/.duckdb/stored_secrets` is
  neither read nor written. The app's storage credentials are loaded as
  temporary secrets when a connection opens, outside the history and the
  audit log. After an extension download, or when you save or delete a
  credential, they are loaded again on a separate connection to the same
  database, outside any transaction you have open: those statements
  appear in the audit log's traffic with their secrets masked, never in
  the history. The audit log names the credentials loaded, never their
  secrets. Pre-signed URLs have their signature masked in the history and
  the audit log, and an editor opened on one keeps no query file.
- **DuckDB files read no URL until you allow it.** A shared `.duckdb` file
  can hold views that fetch URLs; with your credentials loaded, they could
  read your private buckets. So a DuckDB file connection starts with every
  remote file system turned off (`disabled_filesystems`), which a typed
  `SET` cannot turn back on, until you allow that file. The choice is kept
  in your own settings, by the file's path, never in `dgopher.json`.
  Turning it on or off reconnects every open connection to that file,
  after asking what disconnecting would lose. In-memory DuckDB
  connections, as Files (DuckDB), read with the project's credentials.
- **Writes to a production bucket ask.** A `COPY … TO` or an
  `EXPORT DATABASE` to a URL under a Production storage credential's scope
  asks you to type the credential's name, whatever the connection's own
  environment; under a Staging
  credential it asks to confirm. When the connection's own rules already
  ask for its name, that name is typed and the bucket is listed among the
  reasons. A URL no credential covers is signed by your AWS chain and does
  not ask.
- **Large cloud scans ask.** See
  [Large scans and the result footer](features/cloud-files.md#large-scans-and-the-result-footer).
- A DuckDB file whose path holds `?` or `#` is refused: the driver would
  drop the options after them, read-only and these rules among them.
- **A DuckDB server's connection reads no URL.** Its local DuckDB has
  every remote file system off, as a DuckDB file without cloud access, and
  loads no storage credential. Its token is a temporary secret, which
  `duckdb_secrets()` shows redacted, never an `ATTACH` option, which
  `duckdb_databases()` would show. A MotherDuck connection's token is the
  `motherduck_token` setting, which DuckDB shows redacted too.

## Scripts and SQL files

**Scripts in an editor.** On production, a script asks before each write:
Run, Skip, Run All or Cancel. A destructive statement, or one that commits
the open transaction, still asks on its own after Run All.

**Run SQL File** runs a file without opening it in an editor:

1. It reads the whole file first and asks once for all of it. On
   production, a file that writes asks for the connection's name.
2. It names any statement that commits a transaction the file began
   itself (whether by `BEGIN` or by turning autocommit off), such as
   MySQL's DDL, or that takes effect at once outside the transaction,
   such as YugabyteDB's DDL or MySQL's `CREATE TEMPORARY TABLE`.
   Everything that ran before an implicit commit — or took effect at
   once — stays even if the file fails later.
3. It runs the file in one transaction, all or nothing, when the engine
   supports it and the file does not manage its own transactions
   (`BEGIN`, `SET autocommit = 0`, `SET IMPLICIT_TRANSACTIONS ON`).
4. It checks each statement against what you agreed to as it runs.
5. If the file stops with a transaction it began still open, the app rolls
   it back, records the rollback in the audit log, and fails the run with
   the line that began it. On MySQL the app asks the server whether a
   transaction is open, so a dump that turns autocommit off and then
   commits ends well.

## Transactions

### What the app shows

The transaction state shown is the one the server or its driver reports:
MySQL's status flags, SQLite's autocommit flag, DuckDB's transaction ID,
and PostgreSQL's transaction status. It does not depend on how the
statement was written. A comment before `BEGIN`, `ROLLBACK TO SAVEPOINT`,
`COMMIT AND CHAIN` and `XA START` leave a transaction open. A deadlock or
an implicit commit ends it.

The title bar lists every open transaction and how long it has been
open. Its button turns red and says so when one of them is on production
("· PROD") or has failed ("· 1 failed"); hover it for which.

### Pending transactions

**Pending Transactions** (⌘K ⌘P, the palette, the View menu, or the first
item of the title bar's "open transactions" menu) lists every open
transaction of every editor and table tab in one tab:

- One row per transaction: environment, connection, tab, state, rows
  changed, statements and how long it has been open. A row's state says
  when the transaction failed (it only rolls back), when a statement is
  running in it, and when the idle limit is about to roll it back.
- Below the list are the statements the cursor row's transaction ran, in
  order: time, text, rows changed or returned, and duration. They are kept
  in memory only, the latest 1,000 per transaction, with secrets hidden as
  in the audit log. Query history keeps every run as before.
- **Commit** (`c`) and **Roll Back** (`r`) end the chosen transactions;
  ⌘⌥⇧↵ and ⌘⌥⇧R work too. ↑ ↓ move, ⇧↑ ⇧↓ and Space choose several, ⌘A
  chooses all, `g` or ↵ goes to the tab, and ⌘C copies the statements
  as a script to run again, leaving out those not kept as they ran: one
  with a secret hidden, cut at 4 KiB, or a grid change.
- A commit of more than one transaction, or of one on production, asks
  once, naming each. A rollback never asks, as the idle rollback does not.
- Each commit and rollback goes the way the tab's own Commit and Roll Back
  go, so the audit log has the same entries.
- An ended row stays, dimmed, with its statements, until you leave the
  tab.

On DuckDB and in-memory SQLite, where every tab shares one transaction,
only the tab that began it has a row; the statements of the tabs running
inside it show in that row, marked with their tab.

DBeaver shows pending transactions in a dialog and a transaction log per
editor. Here it is one tab, with several transactions ended at once, the
environment and state of each, and single keys.

MySQL's `SET autocommit = 0` does not open a transaction. The next
statement that reads or writes a table does. Until then the editor's bar
says autocommit is off, and closing or quitting asks nothing. Its writes
then wait for `COMMIT`, as in manual commit: a statement that would commit
them implicitly asks first, and grid edits stay in the transaction they
open.

### Manual commit

In manual commit, every write runs in a transaction. Before a run's first
statement the app begins one if none is open. After a statement that
committed it implicitly, it begins another and says so. It begins none for
a statement that takes effect at once, which Roll Back would not undo (see
below), or that cannot run in a transaction.

### Closing, disconnecting and quitting

- **An open transaction.** Closing a tab, disconnecting, removing a
  project or quitting asks first: Cancel, Roll Back and Quit, or Commit
  and Quit, each button naming what you asked. Roll Back and Commit end
  the transaction, then do it.
- **The session ending.** When the system ends the session and will not
  wait, as at logout or shutdown on Windows, DGopher asks nothing: it rolls
  back every open transaction, as Roll Back would, and the audit log
  records each rollback.
- **Work in progress.** Disconnecting, removing a project, deleting a
  connection or quitting while work runs on the connection lists that work
  and what stopping it loses, and asks. This covers Run SQL File, imports,
  copies, generated rows, applying a row comparison, backups and restores,
  exports, schema changes, applying grid changes, and Redis bulk work. If
  you agree, the app stops the work and waits up to 10 seconds for it to
  roll back what it left open.
- **Tabs stay when you disconnect.** Editors keep their text and connect
  again at the next run. Tables, diagrams and the other views of the
  connection wait in place and open again on Connect. The table designer
  closes. Deleting a connection or removing its project closes its tabs.
- **A clean start for the next tab.** Closing a tab closes its connection.
  The next tab inherits no schema, `search_path`, role, variables, locks,
  temporary tables or transaction.

### DuckDB and in-memory SQLite

These engines use a single connection, so all their tabs share one
transaction. That transaction belongs to the tab that began it.

- Other tabs say that they run inside it.
- Their Commit and Roll Back are refused and name the owner tab. So are
  their typed `COMMIT`, `END`, `ROLLBACK` (not `ROLLBACK TO`), `ABORT`,
  `BEGIN` and `START TRANSACTION`. The check runs before a run and again at
  each such statement, in case another tab began a transaction meanwhile.
- The tab's status bar, the idle warning and the close and quit prompts name only
  the owner.
- Work in other tabs counts as use of the owner's transaction, so it does
  not roll back as idle while they work.
- Every tab reads the shared state again each frame, so the owner sees
  when another tab's statement ends or fails the transaction.
- A Commit or Roll Back sends nothing when the open transaction belongs to
  another tab, or when none is open.
- A schema change that runs in its own transaction (the table designer, a
  model's migration) is refused while a transaction is open, because its
  `BEGIN` would fail and abort it. So is a DuckDB backup, whose export
  would include the transaction's uncommitted rows.
- A Commit, or a typed `COMMIT` or `END`, of a transaction that something
  else aborted (a catalog read cut short, a failed backup) rolls it back
  and says that nothing was committed. DuckDB itself would answer with a
  rollback and no error.
- Closing the owner's tab rolls its transaction back as soon as the
  connection is free. No other tab takes the transaction over meanwhile.

### MySQL implicit commits

On MySQL, a statement that commits an open transaction implicitly asks
first, because Roll Back could no longer undo what ran before it. These
are DDL and the rest of
[MySQL's list](https://dev.mysql.com/doc/refman/8.4/en/implicit-commit.html),
except statements on temporary tables. MariaDB adds `CREATE`, `ALTER` and
`DROP SEQUENCE`; TiDB any `CREATE`, `ALTER` or `DROP` but a local
temporary table's or a plan binding's, and `FLASHBACK` and `RECOVER`.

When no transaction is open yet, it still asks if a write comes before it
in the same run inside a transaction: the app's own in manual commit, or
one the run begins with `BEGIN` or `START TRANSACTION`.

### Schema changes that take effect at once

On YugabyteDB, a schema change, `TRUNCATE`, `GRANT` or `REVOKE` inside an
open transaction takes effect at once: it is not part of the transaction,
and does not commit it. Roll Back does not undo it, so it asks first, as
an implicit commit does, and manual commit begins no transaction for it.
The MySQL family's `CREATE TEMPORARY TABLE` is the same: it commits
nothing, and Roll Back keeps the table.

YugabyteDB builds an index without online backfill inside a transaction,
and writes to the table meanwhile can leave it inconsistent. So manual
commit runs `CREATE INDEX` outside one, unless it says `NONCONCURRENTLY`.

### Cancelling and stopping

- **Cancel from another connection.** On MySQL, and on PostgreSQL,
  TimescaleDB and YugabyteDB with **Cancel with** set to
  `pg_cancel_backend`, Esc, Stop
  and the statement timeout send `KILL QUERY` or `pg_cancel_backend` from
  a separate connection outside the pool. This stops the statement and
  keeps the session: its variables, settings and temporary tables, and its
  transaction (on PostgreSQL left failed, to roll back). If the cancel
  cannot be sent, or the statement has not ended 5 seconds after it, the
  app drops the connection instead. The audit log records the cancel as it
  records any statement sent. The cancel names the session's connection
  ID as the server numbers it; a proxy that shares server connections,
  such as ProxySQL, RDS Proxy, or pgbouncer and pgcat in transaction mode,
  may number it differently, so keep PostgreSQL's default there. On a
  YugabyteDB cluster behind a load balancer, the cancel's connection may
  reach another node, which does not know the session. With
  `pg_cancel_backend`, Stop on what the app reads for itself, as a
  table's rows or a count, closes that read's connection instead of
  cancelling it, and the server may finish the read.
- **PostgreSQL cancel request.** By default PostgreSQL cancels with the
  protocol's CancelRequest on a new connection, and keeps the session. A
  gateway that drops it, such as Warpgate, needs `pg_cancel_backend`:
  otherwise the app drops the connection 10 seconds later and the query
  goes on. Behind Warpgate with web approval, the cancel's own connection
  waits for an approval too, unless Warpgate's
  `web_approval_grace_period_seconds` covers it, and a cancel not approved
  within 5 seconds drops the connection.
- **Count.** Stop ends the `COUNT` statement on PostgreSQL, SQLite and
  DuckDB. On MySQL and ClickHouse the app stops waiting and closes the
  connection, and the server may finish the count. On DuckDB, stopping
  would abort the transaction open on its one connection, so Stop is
  disabled and says why.
- **Fetch All.** Stop ends after the page being read. The rows stay, and
  the query stays open to read more.

## Lost and idle connections

### After a lost connection

A connection can be lost to a network drop, `KILL`,
`pg_terminate_backend`, or a MySQL cancel that dropped the connection. The
app reconnects, but the new session has lost its schema, `search_path`,
role, variables and temporary tables. So the next statement is refused
once, with that explanation. Running it again runs it on the new
connection, and the editor shows the schema it is in now.

A script, even one set to continue past errors, and Run SQL File stop at
that point, so the rest never runs without what the lost session had set.
A grid apply that loses its connection leaves the refusal for your next
statement.

An SSH tunnel that ends under a connection is different: nothing can be
reached until it is opened again, so the app does not reconnect. The
connection fails with "SSH tunnel closed", each open transaction's
rollback is audited and named in the error it shows, and the tabs wait for
**Reconnect**.

### After sleep or a network change

When the computer wakes, or the network comes back, each connected server
is pinged, with 5 seconds to answer. Local files (SQLite, DuckDB) are not
pinged: a sleep loses them nothing. A server that answers is left alone; a
session the server ended anyway is found at its next statement, as above.

A server that does not answer while a tab holds an open transaction, rows
waiting to be committed or changes not applied is never reconnected on its
own. The tabs give up their sessions as at a disconnect, each rollback is
audited, and one dialog, "Transaction lost while asleep" (or "while
offline"), says what was lost and offers **Reconnect**. A lost transaction
is always reported, never hidden.

A server that does not answer with nothing at stake is reconnected
quietly through the usual connect, so the trusted-destination,
environment and password checks still run. A reconnect that would ask
anything (a destination to trust, a password, a new SSH host key) asks
nothing: the connection stays failed, and a notification offers
**Reconnect**. Each editor's next statement is refused once, as after a
lost connection.

### Idle transactions

A transaction left idle rolls back. A warning appears 10 seconds before,
and you can cancel it. The limits are:

| Environment | Rolls back after |
| --- | --- |
| Production | 10 minutes |
| Staging | 15 minutes |
| Development | 30 minutes |

The idle time of transactions, and of connections below, starts again
when the computer wakes: sleep is not idle time. The network coming back
does not restart it.

### Idle connections

A connection left unused disconnects:

| Environment | Disconnects after |
| --- | --- |
| Production | 1 hour |
| Staging | 2 hours |
| Development | 4 hours |

DuckDB and SQLite stay connected. A connection never disconnects while it
holds something: an open transaction, uncommitted rows, grid changes not
yet applied, a running statement, export, job or dashboard panel, an open
table, diagram, Redis, activity, users or search tab, or an open copy or
row-comparison dialog.

After it disconnects, its editors stay with the rows they show, and its
tree in the sidebar stays open, marked Not connected. Neither reconnects
while it shows. An editor brought back into view reconnects it if the
connection auto-connects, and so does opening it in the sidebar again. The
next run reconnects it and is refused once, as after a lost connection.

Each connection can set its own limits under Options in its form:
a number of minutes, 0 for the environment's default, or Never roll back
and Never disconnect.

## Grid edits

![A grid edit before it is applied: the changed cell, and the UPDATE
statement to review in the question that asks to apply it](images/edit-review.png)

- Grid edits are shown as SQL to review, then applied in one transaction.
  Each statement must change exactly one row by primary key, or everything
  rolls back. MongoDB document edits differ on servers without
  transactions; see [MongoDB](#mongodb).
- Inside an open transaction, grid changes go behind a savepoint. A failed
  apply rolls back to it and keeps the transaction. DuckDB has no
  savepoints, so grid changes are refused there while a transaction is
  open: a failed change would abort all of it.
- Stop while changes are applied takes effect before the next change. The
  statement already sent runs to its end, then every change rolls back (to
  the savepoint, inside an open transaction, which stays open). Cutting
  the statement short instead would make SQLite roll back the whole
  transaction and might make MySQL drop the connection. A `COMMIT` or
  `RELEASE` once sent is never cut short, so its outcome is always known.
- Deleting rows names the tables whose foreign keys point at them.
- Reading rows again while changes are pending (refresh, sort, filter,
  fetching more, running the editor again) asks first: Apply, Discard or
  Cancel.
- A result whose statement does more than read, such as one that calls
  `nextval` or uses `FOR UPDATE`, cannot be edited, and says why: reading
  it again would run it again.

**Server activity.** Cancel query and End session (and Redis's
`CLIENT KILL`) go through the policy as if the connection were not
read-only. This lets a read-only monitoring connection stop runaway work;
the server's privileges decide whether it may. They always ask, and End
session on production asks for the connection's name.

## How statements are classified

The policy decides from each statement's class: read, write, schema
change, transaction or session, and whether it is destructive. The main
rules are below; [How SQL is read](sql.md#classification) has the full
list.

- **The app splits a script the way the server does,** with each server's
  comments, quotes, escapes and dollar-quoted strings. Tests check these
  rules against the real servers.
- **Ambiguous strings count as their most dangerous reading.** A session,
  role, database or server setting can change where strings end:
  PostgreSQL's `standard_conforming_strings = off` makes `\` an escape,
  MySQL's `NO_BACKSLASH_ESCAPES` makes it a plain character, and MySQL's
  `ANSI_QUOTES` makes `"…"` a name. A statement that holds a `\` (or, on
  MySQL, a `"`) is read under every rule its server can switch to. So a
  write with a backslash in a string may ask where it otherwise would not.
- **More than one statement in one text** counts as a destructive write
  and asks everywhere. On PostgreSQL the server refuses such text too.
- **Code keeps the danger of what it holds.** Creating a procedure,
  function or trigger whose body has a `DROP` asks as the `DROP` would.
- **Hidden writes count as writes:** a `SELECT` that calls a function with
  side effects (such as `pg_terminate_backend`, `nextval` or MySQL's
  `GET_LOCK`), `SELECT … FOR UPDATE` and `FOR SHARE` (which lock rows while
  the result or transaction is open), `SELECT … INTO`, and statements that
  change the server rather than the session (`SET GLOBAL`, `RESET`, …).
- **Secrets are redacted** from history, the Redis console and the audit
  log, including from error messages that quote the statement.

## What the policy cannot catch

The policy reads text; it cannot know everything a statement will do.

- SQL built at run time, such as `EXECUTE format(…)`, cannot be known.
- A function that writes but is not on the app's list looks like a read.

For a guarantee that nothing can bypass, connect as a database role that
has only read privileges.

DuckDB also reads local files and, by default, installs extensions from the
network on first use. A shared `.duckdb` file can hold views that read your
files or fetch a fixed URL when you query them.

## The AI chat's agents

The chat's agent reaches your databases only through DGopher's tools: they
read schemas, and run a read only once you allow it, never on production
and never on a connection that keeps its rows from the chat.

- **Claude Code, pi and Codex** start with their own tools switched off,
  so they cannot read files or run commands.
- **ACP agents** (Gemini CLI, GitHub Copilot, Cursor, Goose and those you
  add) keep their own tools: ACP has no way to switch them off. DGopher
  refuses everything they ask permission for, except its own tools, does
  not lend them its own file access or terminals, runs them in a folder of
  its own (not your project's), and removes `DGOPHER_*` variables from
  their environment. What an agent does without asking, such as reading a file,
  still happens. The chat asks once per agent before it runs one, and marks
  its header "Own tools". A project's workspace never starts an agent you
  have not allowed.

## Secrets

### Where passwords come from

Each connection takes its password from one source:

| Source | Where it is kept |
| --- | --- |
| System keychain | macOS Keychain, Windows Credential Manager, or the Secret Service on Linux, under the service `DGopher` |
| Environment variable | Not stored. Read at each connect from a variable whose name starts with `DGOPHER_`. |
| Command | Not stored. A command such as `op read "op://Vault/DB/password"` prints it at each connect. |
| Ask every time | Not stored. Kept in memory until you disconnect. |
| Cloud identity | Not stored. A short-lived token from `aws`, `gcloud` or `az` (PostgreSQL and MySQL). |

- The password's source is a menu on the Password label's line in the
  connection form. Before you save, the form says exactly where the
  password will be kept: for the keychain, the lock in the field gives the
  service and the account name in its tooltip; for the other sources, the
  line under the field says it.
- If no keychain is available, the app asks for passwords at each connect
  instead of storing them, and the line under the field says so.
- Project files (`dgopher.json`) never hold passwords.
- Environment variables must start with `DGOPHER_`, so a cloned repository
  cannot make the app send, say, `GITHUB_TOKEN` to a host it chooses.
- The SSH password or key passphrase can come from the keychain or a
  command too. A proxy's password is kept in the keychain.

### Password commands

- A command runs directly, never through a shell, with a 30-second limit.
- Its output is never logged, saved or audited.
- When it fails, the app shows what it printed to stderr. The audit log and
  query history record only that it failed and its exit status.
- A command from a project file is shown and must be approved before it
  first runs.

### Commands and statements on connect

- A Run before or Run after command runs directly, never through a shell.
  The approval below, not the missing shell, is what keeps a shared file
  from running code on your computer: such a command is shown in full and
  must be approved, and any change asks again.
- What a command prints is never logged or audited. A failure shows its
  exit status and its last line of output, long tokens masked; the audit
  log keeps only the status.
- A Teleport tunnel (`tsh proxy db`) as Run before is first checked with
  `tsh status`, which reads the local login and contacts no server.
  **Sign In** runs `tsh login` for the proxy and user the command names,
  directly, and audits that it ran; `tsh` opens the browser itself.
- What a server shows while connecting (a gateway's approval link, an SSH
  server's questions) is the server's text, shown as data. A link opens
  in the browser only when you click it, and only an `http` or `https`
  one. Answers to questions are never logged or audited.
- A user name starting `ticket-` is refused when saving or testing:
  Warpgate reads it as a ticket, a secret, which the project file would
  share.
- Statements on connect go through the policy: when you save or test
  them, one that writes, changes the schema, or turns the session's
  read-only off is refused on a read-only connection, and what the policy
  confirms (a write on production, a `DELETE` without `WHERE` anywhere) is
  asked once, listing them. Statements from a project file are checked
  again at each connect. Each statement is audited as it is sent, on every
  session.

### Connections from a project file

A connection you create or edit in the app is trusted when you save it. A
connection that arrived in `dgopher.json` from someone else asks before it
first connects. The question shows on the
[connecting surface](features/connections.md#while-connecting), or in the
route panel when the form tests it. It lists every field that decides
where the password goes and how safely:

- the server, TLS and whether it is verified, the CA file, a client
  certificate, and an Oracle wallet;
- a proxy, SSH and jump hosts, with an SSH host of `~/.ssh/config` as
  this computer's file resolves it;
- the commands run before connecting and after disconnecting, and the
  statements run on every session;
- where the password comes from: a variable, a command's exact text, or a
  cloud identity's command;
- clear-text passwords;
- the environment, read-only and the commit mode.

It asks again when any of these changes, such as after a `git pull`, and
marks what changed. It also asks when the environment, read-only or commit
mode would protect less (production to staging or development, read-only
off, manual commit to auto). A change that protects more is accepted
without asking.

Trust is kept in your own config, not the project, so a repository cannot
approve its own servers ([Where things are kept](storage.md)).

### A password goes only where it was typed for

A password in the keychain is tied to its destination: the engine, host,
port, user and database, the SSH tunnel and the Redis topology, and, when
set, the client certificate, Oracle wallet, jump hosts, proxy, cloud
identity and clear-text mode. A proxy's password is tied to the proxy too.

If any of these changes, for example when a pulled `dgopher.json` points
the connection at another host, the app finds no password for the new
destination and sends none. Enter the password again in the connection's
form. A password stored before this rule existed asks to be typed once,
and can then be kept again.

When a connection's ID changes, its password and trust move to the new ID.
The old entries are removed only after the new ones and `dgopher.json` are
written. Teammates who pull the new ID are asked again whether to trust
it.

### Rules for each protocol

- **SSH jump hosts** log in with a key file or the SSH agent. The SSH
  password goes only to the final SSH host.
- **PostgreSQL** never reads `~/.pgpass`, `~/.postgresql`'s certificates or
  your `PG*` environment variables. A `PGSERVICE` that names no service
  makes the connection fail rather than go elsewhere.
- **PostgreSQL clear-text passwords** are never sent under `prefer` or
  `require`. Neither mode checks the server's certificate, so the server
  asking could be anyone in the path. Such a server fails to connect, with
  an error that says so and points at the TLS setting; use verify-full.
  Warpgate's PostgreSQL listener asks this way.
- **Cloud identity tokens, MySQL clear-text passwords, and MongoDB
  `PLAIN` clear-text passwords and `MONGODB-AWS` credentials** are sent
  only over verified TLS (`verify-full`).
- **SQLite file paths** holding `?` or `#` are refused (like DuckDB): the
  driver would read them as URI query parameters or drop the app's options
  (`mode=ro`, `query_only`) as a URI fragment.
- **MySQL `caching_sha2_password`** under `disable` and `prefer` fetches
  the server's public key without checking it, so an attacker in the path
  can learn the password. Where the network is not yours, use require, or
  better verify-full.
- **Backup tools** run with the app's settings only. `pg_dump` and
  `pg_restore` read none of the PostgreSQL files or variables above and
  keep the clear-text rule (from libpq 16). `mysqldump` reads no option
  file but the app's, and no `MYSQL_*` variables.

### Files on disk

Files in the app's directories are written atomically with mode 0600, in
directories with mode 0700.
