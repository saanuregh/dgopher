# Changelog

The changes of each version of DGopher.

## Unreleased

### Fixed

- **Linux:** the window's app id, and its class on X11, is `dgopher` also
  when the dynamic loader starts the binary, as the NixOS package does. The
  desktop now matches the window to DGopher's entry, for its icon and
  window rules.
- **ACP agents in the AI chat** reach DGopher's tools also when the dynamic
  loader starts the binary, as the NixOS package does.

## 0.12.0

### Added

- **DuckDB servers over Quack (beta):** connect to a DuckDB that runs
  `quack_serve`, with its token in the keychain, and TLS verified or pinned
  to the server's certificate.
- **MotherDuck,** through DuckDB's own extension: give a token, and a
  database or none for all of them. The app asks before it downloads the
  extension.
- **Find Local Databases…,** in the command palette and the connection
  sheet: lists the databases in a project's compose and `.env` files and in
  running Docker or Podman containers. Choosing one fills in the connection
  sheet; nothing is saved until you save it.
- **Audit log rotation and retention:** past 50,000 entries, the oldest
  move to compressed archives, which Verify Integrity still checks. They
  are kept forever unless you set Settings → Safety → Audit retention.
- **Sticky scroll** in every code editor: while you scroll, the line that
  opens each subquery, parenthesis or JSON object around the top line stays
  pinned above it. Turn it off in Settings → Editor.
- **ACP agents in the AI chat:** Gemini CLI, GitHub Copilot, Cursor and
  Goose show in the agent menu when their command is installed, and Add
  ACP Agent… adds any other agent that speaks the Agent Client Protocol.
  They get DGopher's tools, under the same safety policy. An ACP agent
  keeps its own tools, so the chat asks before it first runs one and marks
  it "Own tools".

### Changed

- **Linux requires GTK 4.14 or newer** (Ubuntu 24.04+, Debian 13+, Fedora 40+,
  or NixOS). DGopher draws on the GPU with Vulkan, or on the CPU without a
  Vulkan driver. Existing Linux installs on older GTK 3-only distributions
  should not auto-update to this release without installing GTK 4
  (`libgtk-4-1`) first.
- **Shortcuts:** ⌘0 now resets the zoom, ⌘K ⌘0 focuses the navigator (they
  swapped), and ⌘⌥⇧N fetches every row, because ⌘⇧= now zooms in.
- **Numbers show without thousands separators** by default. Turn them on
  with Group Thousands in Numbers in the grid's format menu.
- **Hidden sensitive values** stay hidden when you copy them or open them
  in a spreadsheet app, and cannot be edited or filtered by until you
  choose Show Values. Export… still writes the real values.
- **MongoDB's `PLAIN` and `MONGODB-AWS` sign-ins** need verified TLS, and a
  SQLite file path holding `?` or `#` is refused.
- The built-in themes have stronger contrast, pinned columns are tinted,
  and disabled menu items say why they are unavailable.
- Questions about pending changes, open transactions and destructive
  actions start on Cancel, so a stray Enter does not commit or discard.
- Upgraded UI engine to MyGo 1.0 (`v1.0.0-beta.14`) retained signal architecture,
  with native frozen columns and hardened single-instance Unix socket locking.
- **Show in Folder, Show File, Show in Files, Themes Folder and Open in
  Spreadsheet App** say when the system could not open or show the file,
  instead of doing nothing.

### Fixed

- **Safety checks** catch more statements that write: TiDB's versioned
  comments, DuckDB's lockdown settings, MySQL's parenthesized
  `UNION … INTO OUTFILE`, Oracle packages with side effects, and MongoDB's
  `bulkWrite` and `mapReduce`. Explain Analyze checks the statement again
  with its variables filled in.
- **Secrets** are hidden in more places: the Redis console and its errors,
  unquoted passwords and tokens, and failed statements of an SQL file.
- **Shared projects:** files that link outside the project's folder are
  refused, and a changed Oracle wallet or MongoDB sign-in asks for trust
  again.
- Cancelling while a MongoDB or import commit is being sent no longer
  interrupts it.
- A Redis string longer than 64 KiB stays read-only when shown in part, so
  saving cannot cut it short.
- Loading more MongoDB documents while inserts are pending no longer moves
  edits onto another document.
- Turning cloud access or read-only on or off for a DuckDB file reconnects
  only once the old connection has closed, so the change always applies.
- Damaged or hostile files (Excel, XML, Pickle, protobuf, compose, `.env`
  and Oracle wallets) no longer exhaust memory or crash the app.
- Large grids, charts and Redis key trees redraw with less work.

## 0.11.0

### Added

- **Teleport and Warpgate:** reach databases behind either access
  gateway.
  - **Warpgate…** fills in the host, port, `user#target`, TLS Verify
    and a keep-alive. Redis, Valkey and MongoDB go through Warpgate's
    SSH listener as `user:target`.
  - What the server shows while connecting appears under its hop:
    PostgreSQL notices, such as Warpgate's approval link (with **Open
    Page**), and SSH keyboard-interactive questions (with **Continue**).
    While one waits on you, connecting may take up to 30 minutes.
  - **tsh proxy db…** writes a `tsh proxy db --tunnel` command, kept
    running, and points the connection at it. An expired Teleport login
    offers **Sign In**, which runs `tsh login` in the browser; an account
    that signs in with a password or one-time code is shown the command
    to run in a terminal. A per-session MFA touch shows as a prompt.
- **Cancel with,** under a PostgreSQL, TimescaleDB or YugabyteDB
  connection's Options: the protocol's cancel request (the default) or
  `pg_cancel_backend` from another connection, which gateways such as
  Warpgate pass on.
- **Session notices** (`RAISE NOTICE`) show in the editor's Output.
- **Files on S3, GCS, Azure and HTTP** through DuckDB. Storage
  credentials (S3 and S3-compatible stores such as R2 and MinIO, GCS,
  Azure) live in the project, with their secrets in the keychain, and
  their buckets can be browsed in the navigator. Bucket paths complete in
  the editor, a run asks before a large scan, and **Open URL**
  (Ctrl+Alt+O) opens or imports a remote file. Remote reads are blocked
  for a Files connection until you allow them for that file, and a write
  to a bucket is confirmed by typing its target.
- **On connect,** a new section of the connection sheet: a command to run
  before connecting (waiting for it to end, or keeping it running until a
  port opens, as `kubectl port-forward`, which a popover fills in), a
  command to run after every disconnect, and statements run on every new
  session. Commands start without a shell, and a teammate's appear in the
  trust prompt.
- **SSH hosts from `~/.ssh/config`:** the SSH host field takes a `Host`
  alias, and empty fields take its address, port, user, key and jump
  hosts. `ProxyCommand` is never run.
- **Pending Transactions** (⌘K ⌘P), a tab listing every open
  transaction of every tab, with what each has run, to commit (`c`) or
  roll back (`r`) several at once. The title bar's open-transactions
  button says `· PROD` or `· N failed` and turns red.

### Changed

- Query history shows SQL in the editor's colours.
- The clear-text password refusal points at TLS **Verify**.
- A `ticket-` user name is refused in a project file, because Warpgate
  reads it as a secret.

### Fixed

- Accepting a column completion in a grid's WHERE filter leaves the
  caret after the name, quotes names that need it, and works anywhere in
  the filter.
- Passwords set with Redis `CONFIG SET` or `SENTINEL SET` are hidden in
  history and the audit log, and lines copied to stderr are redacted.
- A failed `RELEASE SAVEPOINT` during grid edits rolls the edits back,
  instead of leaving them in your transaction.
- Import, fill and copy review, show and audit their cleanup `DROP`, and
  run it when `BEGIN` fails.
- A failed write of the MySQL backup's password file is reported.
- Disconnecting or ending a transaction covers every notebook cell's
  results.
- Two data races, on the window list and in cloud scan sizing, and an
  empty part in a contains filter's column mark.

## 0.10.0

### Added

- **A new connection form:** one large sheet. Search the engine list, or
  paste a URL or a file's path into its search box; fill in one scroll of
  sections (Server, Sign in, Safety, Shown as, Network, Options); and see
  the connection's row and its route beside it. Test Connection ticks
  each hop (proxy, SSH tunnel, server and sign in) with its time, marks
  the hop that failed, goes to its field with Show Field, and can be
  stopped. Save and Connect stays open until connected. Keys: ⌘K search,
  ⌘T test, ⌘S save, F6 show field.
- **One connecting surface,** drawn on the route, asks to agree to a
  shared connection, for a password, or to trust a new SSH host key, and
  shows "Could not connect" with Edit Connection or Retry first by the
  cause. Inside the form's test these questions show in its route panel,
  and a new SSH host key can now be trusted there.
- **Keep-alive**, under a connection's Options, pings its idle sessions
  every so many seconds, so that firewalls and proxies do not drop them,
  as DBeaver's Keep-Alive does. Off by default; imported from DBeaver.
- **MongoDB** as an engine family of its own, and **FerretDB** as an
  engine of it, with its own name and version. Connect to one server, a
  replica set or a sharded cluster, with `mongodb://` and
  `mongodb+srv://` URLs, more hosts, replica set, auth source and
  mechanism, read preference and direct connection, over TLS, an SSH
  tunnel or a proxy. Amazon DocumentDB and Azure Cosmos DB connect as
  MongoDB, untested. DBeaver Community Edition has no MongoDB support.
- **The navigator** lists a MongoDB connection's databases with their
  sizes, their collections and views, and each collection's indexes,
  with Open Documents, Open Console and Refresh.
- **A collection browser:** filter, sort and fields in the shell's
  syntax; grid, JSON and tree views; 200 documents a page with Load More
  and Fetch All; and edits held until **Save…**, which shows a statement
  per edit, asks once, and saves in one transaction where the server has
  them. An edit changes only the fields it names, even those whose names
  hold a dot or start with `$`. On a standalone server or FerretDB the edits apply one by one,
  and those before a failure stay; the question says so first.
- **A MongoDB console** for shell statements (`find`, `aggregate`,
  `runCommand`, `use`, `show`, `ObjectId()`, `ISODate()`, …), with
  completion of collections, methods (tagged read, write or risky) and
  `$` operators. Every
  statement is checked by the safety policy before it is sent: writes
  ask on production, and `drop`, `dropDatabase`, a `deleteMany` or
  `updateMany` with an empty filter and similar always ask, a
  `deleteMany` or `updateMany` that asks counts its matches first. It runs no
  JavaScript and no transactions.
- MongoDB statements and commands go into the audit log, of kind
  **mongo**, with passwords hidden.
- **Compare plans:** a Compare view beside Plan and Flame Graph shows
  another plan next to this one, each with its advice, and how the time or
  estimated cost changed: by default the explain the last run replaced,
  as before and after adding an index. DBeaver has no plan comparison.
- **Index suggestions:** advice about a scan that reads every row to keep
  few, on PostgreSQL, YugabyteDB, TimescaleDB, SQL Server and Oracle, and
  the indexes SQL Server finds missing, show the `CREATE INDEX`; the
  indexes CockroachDB recommends show its statements. A partition's or a
  TimescaleDB chunk's index goes on its partitioned table or hypertable,
  read from the catalog. Insert into Editor and Copy, in the plan and the
  command palette; nothing runs from there.

### Changed

- The connection form's General, Options and Network tabs, and its From
  URL field, are gone; see the new form above. A connection to another
  machine shows no environment chosen until you pick one. The password's
  source is a menu beside its label.
- With no project, New connection opens the form at once; **Save in**
  names a new project folder, made on Save.
- The start page has one **New connection** card in place of New
  connection and Paste a URL. In a narrow window the form drops the route
  panel, then the engine list.
- The trust question, the password prompt, the new host key dialog and
  the "Could not connect" alert are now the connecting surface.

### Fixed

- Plan advice no longer names a cast's type, as `text`, a word of a
  string, or an outer query's column among the columns of a PostgreSQL
  filter, and now names a column read through a cast.
- Every index CockroachDB recommends for a plan is advised, not only the
  first.
- A name spelled as a reserved word, as `order` or `user`, is quoted
  where the app writes it: completion, hovers, fixes and the card view's
  filters, on PostgreSQL and the engines lexed as it, MySQL and its
  family, SQLite and SQL Server, as on Oracle before.

## 0.9.0

### Added

- **Valkey** as an engine of Redis's family: its name and own version
  ("Valkey 9.2", not the Redis 7.2.4 it reports for compatibility), and
  `valkey://` and `valkeys://` URLs. It works as Redis does, and turns on
  what its server has, such as each hash field's TTL from Valkey 9, and
  JSON and search with valkey-bundle. A Redis connection that reaches a
  Valkey server offers **Use Valkey**, as the other families do.
- A Valkey cluster can open a database other than 0, when its servers set
  `cluster-databases` (Valkey 9.0 and later).
- On Valkey the Slow Log panel is the **Command Log**, which also lists
  the largest requests and replies, by size. `COMMANDLOG GET` and `LEN`
  count as reads, as `SLOWLOG`'s do.
- **Preview Changes** (⌘⌥E, in the Explain menu, the Run submenu and the
  palette) shows the rows an UPDATE or DELETE would change, read-only,
  with each new value beside the old one, then Cancel or Run. It writes
  nothing. DGopher's own; DBeaver has none.
- **A plan check on production.** A query, INSERT, UPDATE or DELETE run
  from an editor on production is explained first, and a table scan past
  Settings → Safety → Large scans (1,000,000 rows) asks first, with Show
  Plan. Its reasons share one question with the policy's.
- **Folders and bookmarks for a project's files.** Queries, Dashboards
  and Data Models hold nested folders on disk, with New Folder…, Rename…
  (F2), Delete…, Move to Folder and drag and drop. Sort By ▸ Name or
  Last Modified on each heading. Bookmark tables, views, routines and
  files with ⌘⌥⇧D, as DBeaver does.
- **Settings → Notifications** chooses how long work and work at risk
  alert you: off, notification, sound, or both, and the seconds long work
  takes (10). Many more things now tell you when they end or fail, and a
  click on a notice brings its tab forward.
- The sidebar's foot shows the **memory DGopher uses**; a click shows
  what holds it, tab by tab, and **Free Memory**.
- **Zoom the whole window** with ⌘= and ⌘-, a pinch or ⌘ and the wheel,
  from 50% to 300%, and ⌘K ⌘0 to reset. It is kept for the next start.
  The grid's text size has its own field in Settings.
- **New SQL Editor** (Ctrl+T) asks where, in a picker of connections and
  their databases, the current one first.
- A **filter over the navigator** leaves the connections, tables and files
  whose names match, with the matched letters underlined.
- DuckDB queries and imports JSON Lines named `.ldjson` or `.jsonlines`,
  and gzip or zstd copies of CSV and JSON files, such as
  `events.jsonl.gz`.
- The system offers DGopher to open SQLite, DuckDB and `.sql` files, and
  the Linux packages add a `dgopher` command.
- Keys for what only the pointer reached: Ctrl+Alt+PageDown and PageUp
  for the next and previous result, F8 to the error's place, Ctrl+I for a
  cell's card, Ctrl+Enter and Ctrl+Backspace to allow or deny the AI
  agent, Roll Back ⌘⌥⇧R, Maximize Results ⌘K ⌘⇧M, Export ⌘K ⌘X, and
  filter by the cell's value ⌘K ⌘= and ⌘K ⌘⇧1.
- **What's New in DGopher** shows the release notes once after an update,
  and from the Help menu.

### Changed

- **A new look.** The navigator is two panes, the project's files above
  the connections, with denser rows and each engine's two-letter badge.
  The editor's toolbar starts with the connection it runs on, in its
  environment's color on staging and production. Every dialog shares one
  shell in four widths, text and icons follow one scale, and the themes
  keep text readable (4.5 to 1). Every unavailable button says why in its
  tooltip.
- More rows fit on screen: the grid's rows are 22 px, one result takes no
  row of tabs, and the bars that slid in over the grid and the editor are
  gone; their buttons keep still in the toolbars.
- A table's columns are designed in a grid, a row each.
- The start page of a project with connections leads with them and the
  query files last changed.
- Table tabs restore their filter, sort and chosen cell after a restart,
  a reconnect or Reopen Closed Tab.
- After sleep or a network change, connections are checked: an idle one
  reconnects quietly, and one holding a transaction, changes or running
  work is reported lost, never closed silently.
- Error dialogs hide secrets in their text and show the error's hint;
  failed counts, applies, dashboard panels and connections offer Retry.
- ⌘P lists recently opened tables first.
- A statement that returns no rows shows its outcome, such as "3 rows
  affected", as the Output's headline. Stop shows how long the run has
  taken. A grid without rows says why, with Clear Filter when a filter is
  the reason.
- DuckDB 2.0.1 and SQLite 3.54.1. DuckDB opens and writes 1.x files
  without upgrading them, but a `.duckdb` export is in 2.0's format,
  which DuckDB 1.x cannot open.
- The key browser's type filter lists a module's types, such as vector
  sets or time series, only when the server has the module.

### Fixed

- A ClickHouse user in readonly mode can connect, with Read-only on or
  off.
- On Windows, querying a dropped CSV no longer fails with a syntax error.
- A dropped file whose name holds `[`, `*` or `?` opens that file, not
  others its name matches as a pattern.
- After a cell edit or Tab to the record view, the arrow keys move in the
  grid again.
- Deleting a connection forgets its tables' settings, filters and colors,
  which a new connection with its ID took over.
- Some layout sizes, such as the chat's width, now last past one run.
- The tour's buttons fit their card.

## 0.8.0

### Added

- **Connection folders.** A project's connections group into nested
  folders, saved in `dgopher.json` as DBeaver saves them. Create one with
  **New Folder…**, rename it (F2) or delete it (Delete), which moves its
  connections to the folder above. Drag connections and folders onto a
  folder, or use **Move to Folder** or the connection form's Folder field.
- **Import from DBeaver…** copies DBeaver Community Edition's saved
  connections into a project, each in its DBeaver folder: engine,
  address, TLS, SSH tunnel, proxy and environment. Its saved passwords go
  to the keychain only when you tick the box to import them.

### Changed

- Connections at the top of a project are listed by name, after its
  folders, rather than in file order.
- A submenu stays open while the pointer moves diagonally toward it.
- A triple click selects a whole paragraph in text fields and selectable
  text, rather than one wrapped line.
- Popups such as a combo box's list stay within the window and scroll
  inside it.

### Fixed

- A new SQL editor's file is always chosen in the navigator as it opens;
  before, the file before it sometimes stayed chosen.

## 0.7.3

### Changed

- Linux releases add an `.rpm` package, for Fedora, openSUSE and other
  RPM-based distributions. Like the `.deb`, it is updated by installing
  the new one.
- Long file paths in Run SQL File, Import and Redis bulk import are cut at
  their start, so the file's name stays in view.
- Holding Ctrl (⌘ on macOS) over a table's name in the SQL editor shows it
  in the link color as well as underlined.
- On macOS, queries, imports and exports keep their full speed while
  DGopher's window is hidden.
- When Windows logs out or shuts down with a transaction open, DGopher
  rolls it back without asking, since it cannot stop the logout, and
  records the rollback in the audit log.
- A field that takes the focus scrolls into view, as the key being
  recorded in **Customize Keyboard Shortcuts**.
- Scroll bars are restyled, as in VS Code.
- The Windows build leaves out WebView2, which DGopher never uses.

### Fixed

- In a window that is not in front, chosen rows and cells keep a light
  gray tint rather than turning dark gray behind their text.

## 0.7.2

### Changed

- Numbers in the grids show in your region's format with thousands
  separators by default, as in DBeaver. **View/Format** turns off
  either one: **Numbers in Regional Format** writes `.` and `,`, and
  **Group Thousands in Numbers** leaves out the separators.
- The value editor's calendar pages through months without changing the
  date: a click, Enter or Space picks the day.
- Windows open once drawn, without a blank first frame.
- While an update is available, the title bar's menu reads **Update to
  <version>…** in place of **Check for Updates…**.
- Every menu draws in the app's theme: right-click menus, the menus of
  tables, text fields and the editor, and the buttons' menus now share one
  look and keyboard model. Type an item's first letters to move to it.
- A prompt about an open transaction names the action on its buttons, as
  **Roll Back and Quit** and **Commit and Quit**.
- A button that is off for a reason, as **Edit Structure**, **Compare**
  or **Run and Keep**, can be reached with Tab, which shows the reason;
  screen readers read it as unavailable.

### Fixed

- From the 29th to the 31st, the calendar's next or previous month no
  longer skips a month, as from January 31 to March.
- On Windows, a window reopens where it was on displays with different
  scaling, rather than centered.

## 0.7.1

### Changed

- Ctrl+Enter on a comment line runs the statement below it; on a blank line
  between two statements it runs nothing.
- Prompts about an open transaction offer Cancel, Roll Back and Commit.
  Quitting, removing or reloading a project, and deleting a connection each
  ask in their own words; removing a project always asks.
- Esc cancels a running query only when the editor did not use it (Vim,
  completion, find), and Cancel Query can be bound to another key.
  Ctrl+Shift+W closes all tabs.
- In the navigator, F4 edits a connection and Delete deletes it. The
  command palette can connect, edit, duplicate, delete, back up, restore
  and import.
- Grid changes apply deletes first, then updates, then inserts. Delete on a
  mixed selection marks every row. Enter on a NULL cell of a text column
  sets empty text.
- A multi-table export needs `${table}` in its file name, and no export
  writes over an existing file.
- Redis: deleting a key uses `UNLINK`; removing members and replacing a hash
  field ask first; Load All asks above 10 MiB; binary strings show as
  read-only hex.

### Fixed

- Writes that passed as reads: MySQL `/*! */` hidden after a `--` comment,
  T-SQL `ADD SIGNATURE` after a statement, `dblink_send_query` and other
  PostgreSQL functions with side effects, side effects in a `SET`'s value,
  and `SCROLL_LOCKS` cursors.
- AI chat reads run in a read-only transaction, as dashboards do, and the
  errors it sends to the agent are redacted.
- Closing an Oracle editor whose rollback failed says the transaction may
  have been committed.
- Quitting no longer loses a data model's unsaved changes or an AI answer
  without asking; removing a project closes its dashboards and models.
- A mistyped port is refused instead of saved as the default port.
- A project's state file that is a symbolic link is refused.
- Crashes: the import dialog after an idle disconnect, a chart of NaN or
  infinite values, and a chart of values close together around 1e17.
- Exports and imports: rounding of decimals in Parquet and DuckDB files,
  integers past 64 bits read as floats, "rows read" and Open in Spreadsheet
  App ignoring the grid's sort and filter, and a typed cell value dropped
  by ⌘S, refresh or close.
- Catalog loads that finish after a reconnect no longer show the old
  server's objects.
- Redis: a scan that times out keeps its keys and moves on, list replace
  checks the value, hashes show when field TTLs cannot be read, and Save
  keeps the TTL on Redis 5.

## 0.7.0

### Added

- SQL Server 2019 and later, and Azure SQL: T-SQL run a batch at a time (up
  to `GO`), with every result set and message of a batch; its catalog and
  table designer, query plans with SQL Server's index suggestions, users,
  activity, maintenance and backup. TLS, Entra ID, Kerberos, SSH and
  proxies. SQL Server has no read-only session, so DGopher's own check is
  what keeps a read-only connection from writing.
- Oracle 19c and later: Oracle SQL and PL/SQL units run to a `/` line,
  binds asked for, `DBMS_OUTPUT` lines shown as messages; its catalog and
  table designer, query plans, users, activity, maintenance, and Data Pump
  backup and restore. Service name or SID, EZConnect and connect
  descriptors, TLS (TCPS) and wallets, SSH and proxies. From 23ai the
  server itself keeps read-only connections from writing.
- MariaDB, TiDB, CockroachDB, YugabyteDB and TimescaleDB are engines of
  their own, each with its own query plans, activity, catalog and backup
  rather than MySQL's or PostgreSQL's:
  - MariaDB: its plans, locks, users and roles, sequences, system-versioned
    tables, and `mariadb-dump`.
  - TiDB: its plans and cluster activity; a read-only connection is kept
    from writing by DGopher, as TiDB refuses MySQL's read-only setting;
    backups are schema only.
  - CockroachDB 26.2 and later: its catalog, plans with index
    recommendations, sessions, locks, statistics and jobs.
  - YugabyteDB 2024.2 and later: plans with storage reads, activity of the
    node reached, sizes, and `ysql_dump`.
  - TimescaleDB: hypertables, continuous aggregates, chunks and jobs, and
    restores wrapped in TimescaleDB's pre- and post-restore calls.
- After connecting, DGopher checks which engine the server really is and
  offers to switch a connection set to another engine of its family. Test
  Connection names the server's engine too.
- The engine picker is a drop-down, with Neon and Supabase as PostgreSQL
  presets.

### Changed

- Schema changes and other statements the server commits or applies at
  once, as on CockroachDB, YugabyteDB and TiDB, ask or warn first instead
  of promising a rollback.
- The read-only checkbox says whether the server or DGopher keeps the
  connection from writing.
- MyGo 0.7.1: animations repaint only what moves, and the connecting dot
  and the results' placeholder draw at 30 frames a second, for less power.
  The macOS disk image and Windows installer are now named
  `dgopher-<version>-<arch>.dmg` and `dgopher-setup-<version>-<arch>.exe`.

### Fixed

- MySQL and MariaDB: a write hidden behind a version-gated comment
  (`/*!99999 SELECT */ DELETE …`) is now treated as a write, and so are
  sequence functions.
- Statements written with Unicode spaces are read as the server reads
  them, so they can no longer pass as reads.
- Passwords written without quotes (`IDENTIFIED BY tiger`) are cut from
  history and the audit log.
- `INTERVAL` and `POINT` columns no longer count as numbers.
- A changed label, such as Connect becoming Disconnect, no longer stays
  half faded beside the SQL editor's blinking caret.

## 0.6.0

### Added

- Zoom the SQL editor's and the results grids' text with a touchpad's
  pinch, with ⌘ (Ctrl elsewhere) and the mouse wheel, and with ⌘= and ⌘-;
  ⌘K ⌘0 puts it back at its default size. The keys can be changed in the
  keymap.

### Changed

- MyGo 0.6.4: steadier scroll bars, faster editing of long lines, diffs
  folded before they are first drawn, and fixes on Windows and Linux.

## 0.5.0

### Added

- ClickHouse: a Protocol switch on the connection form, Native or HTTP. A
  connection saved before keeps the guess from its port (HTTP on 8123 and
  8443) until it is saved from the form.
- From URL reads ClickHouse's JDBC URLs as DBeaver shows them, including
  `clickhouse:http://`, `clickhouse:https://`, `ch` and `ssl=true|false`.

### Changed

- ClickHouse without a port uses ClickHouse's own defaults: 9000 or 8123,
  and 9440 or 8443 with TLS. A native connection with TLS and no port moves
  from 9000 to 9440.
- AI chat: each editor's chat has its own connection to its agent and
  cannot reach another editor's chat. The agent library is now built into
  the app.

### Fixed

- ClickHouse: a user granted only its own databases, as on ClickHouse
  Cloud, can connect; projections and skip indices it cannot read show as
  none instead of failing.

## 0.4.0

### Added

- Errors say what most likely went wrong: a rejected password, an unknown
  database, nothing listening, a host not found, a timeout, a TLS or SSH
  problem, a keychain that could not be read. The full text is under
  Details, with Copy, and the fix is beside it: Retry, Edit Connection,
  Reconnect or Refresh.
- Notifications: a bell in the title bar lists the session's errors,
  messages and log lines. Show Latest Error (⌘K ⌘E) and Notifications
  (⌘⇧N) open them from the keyboard.
- An SSH tunnel that ends after connecting fails its connection with the
  reason and offers Reconnect; open transactions' rollbacks are audited.

### Changed

- What you do that fails tells you at once in a dialog: a connect you asked
  for, a lost SSH tunnel, part of the navigator you opened. Connects at
  start and by restored tabs stay quiet and go to the notifications.
- Errors wait their turn ("1 of 2") instead of replacing each other, and
  every brief message shows.
- A failed connection says why once, in the editor's toolbar; the navigator
  marks it with ⚠, and its error rows take the keyboard's selection.
- A table's Structure says "Couldn't read indexes" or "Couldn't read foreign
  keys" rather than none.

### Fixed

- A keychain that could not be read no longer lets saving the connection
  form delete the saved password.
- A connect that asked for a password, or to trust an SSH host, now shows
  its failure.

## 0.3.0

### Added

- Tabs: drag a tab out past the window's edge to open it in a new window.
- Windows: the window's minimize, maximize and close buttons are drawn in
  DGopher's theme, with Windows 11's snap layouts on maximize.

### Changed

- Faster drawing: only what changed is redrawn and laid out again, windows
  out of sight draw nothing, and mouse-wheel scrolling glides (MyGo 0.6).
- Titles beside smaller text line up on a shared baseline.
- Linux: the Debian package and install script no longer require WebKitGTK.

### Fixed

- A file dropped on the middle of the window now opens.

## 0.2.1

### Added

- Updates: DGopher checks for a new version once a day and offers to
  install it, from Check for Updates… in the app menu or the title bar's
  menu. Updates are signed, and the app installs only those signed with
  DGopher's key. The Debian package does not update itself.

## 0.2.0

### Added

- Notebooks: a SQL file whose header says `-- view: notebook` shows as
  cells, each of which runs on its own and keeps its own results.
- Editor groups: split the editor by dragging a tab or with a key. Each
  group has its own tabs, and a status bar for its connection.
- Keymaps: Zed-style key bindings, with two-key sequences, set in
  `keymap.json`.
- AI chat beside an editor, on Claude Code, Codex or pi, with a choice of
  model and effort. The agent cannot write files or run a shell: it lists
  and describes tables, runs read queries and draws charts, each after
  asking you, through the safety checks and into the audit log.
