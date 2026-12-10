# Connections

Keys are written as on macOS; on Linux and Windows, ⌘ is Ctrl and ⌥ is Alt.
[Keyboard shortcuts](../keyboard.md) lists the default keys.

## Engines

| Engine | Notes |
| --- | --- |
| PostgreSQL | browse its other databases from one connection |
| CockroachDB, YugabyteDB, TimescaleDB | PostgreSQL's family: connect and work as PostgreSQL does, except where [Engine support](../engines.md#engines-of-a-family) says otherwise |
| MySQL | |
| MariaDB, TiDB | MySQL's family: connect and work as MySQL does, except where [Engine support](../engines.md#engines-of-a-family) says otherwise (TiDB's read-only is the app's check alone) |
| SQL Server | SQL Server 2019 and later, and Azure SQL; databases above schemas; password, Entra ID or Kerberos ([engines](../engines.md#sql-server)) |
| Oracle | Oracle 19c and later; a service name, as a pluggable database's, or a SID; password; TLS with an optional wallet ([engines](../engines.md#oracle)) |
| ClickHouse | native protocol or HTTP, chosen under **Protocol**; the port defaults to 9000 or 8123, 9440 or 8443 with TLS required or verified |
| SQLite | a file, or in memory; **New…** creates an empty file |
| DuckDB | a file, or in memory; **New…** creates an empty file |
| MotherDuck | a MotherDuck database, or all of an account's, through DuckDB's motherduck extension; a token ([engines](../engines.md#motherduck)) |
| DuckDB server (beta) | a DuckDB server over Quack, DuckDB's own protocol, which DuckDB still calls beta: host, port (9494) and a token; TLS off, verified or pinned ([engines](../engines.md#duckdb-server-quack)) |
| Redis | one server, a cluster, or the master Sentinel names |
| Valkey | Redis's family: connects and works as Redis does, except where [Engine support](../engines.md#valkey) says otherwise |
| MongoDB | one server, a replica set or a sharded cluster, by host list or DNS SRV (`mongodb+srv://`); an empty database field logs in to `admin` and opens tabs on `test` ([engines](../engines.md#mongodb), [MongoDB](mongodb.md)) |
| FerretDB | MongoDB's family: connects and works as MongoDB does, except where [Engine support](../engines.md#ferretdb) says otherwise |

**New…** never replaces a file that is already there; it opens it as it
is.

MotherDuck is listed with the hosted services. The list also offers
**Neon** and **Supabase**, which fill in a
PostgreSQL connection with TLS verify-full, the service's database and,
for Supabase, its user, and show the form of its host names.

After connecting, DGopher reads which engine of its family the server
is. When it differs from the connection's, as a CockroachDB server saved
as PostgreSQL, a notice says so and offers **Use CockroachDB**, which
saves the connection with that engine; nothing changes without it. The
notification keeps the offer, and **Don't Ask Again** stops it for that
server's version. The offer does nothing while a connection form is open,
or once the connection's server or engine changed since; when a saved
password could not be read, the form opens to have it entered before
saving. **Test Connection** names the server's engine too, and offers to
change the form's.

## The connection form

**New connection** (⌘N) opens one large sheet in three parts: the engine
list, the form, and a panel with the connection's route.

- **The engine list** is grouped by kind. Its search box (⌘K) finds an
  engine, and also takes a pasted [connection URL](#connection-urls) or a
  file's path. The form follows the engine chosen at once. Editing a
  connection hides the list; **Change engine** brings it back.
- **The form** is one scroll, in sections:
  - **Server**: where the database is, or its file.
  - **Sign in**: the user, and the password. Where the password comes
    from (the keychain, an environment variable, a command, asked every
    time, or a cloud identity) is a menu on the Password label's line. A
    password kept in the keychain shows a lock in its field, whose tooltip
    says where; the other sources have one line under the field.
  - **Safety**: the environment, read-only, and no rows to the AI chat.
  - **Shown as**: the name, the color (**Auto** takes the environment's),
    the ID when editing, the project (when there are several) and the
    folder. Editing, the header names the project.
  - **Network**: TLS, the SSH tunnel and the proxy, each opening in place.
  - **On connect**: a command run before connecting, one run after
    disconnecting, and statements run on every session
    ([On connect](#on-connect)).
  - **Options**: auto-connect, the commit mode, the idle-transaction and
    idle-connection limits, the [keep-alive](#keep-alive) interval,
    **Cancel with** on PostgreSQL, TimescaleDB and YugabyteDB, and the statement
    timeout. The heading opens and closes them. **Cancel with** chooses how
    Esc, Stop and the timeout stop a query: **Cancel request** (the
    default) or `pg_cancel_backend` from a separate connection, which
    gateways that drop cancel requests, as Warpgate, need. Behind
    pgbouncer or pgcat in transaction mode, keep the default
    ([why](../safety.md#cancelling-and-stopping)).
- **The route panel** shows the connection's row as the navigator will
  show it, and the route to the server as hops: the Run before command, a
  proxy, an SSH tunnel, the server and sign in, then the statements on
  connect. A file has a single hop, and its statements. Run after shows
  under the route, past a dashed rule.
- **Test Connection** (⌘T) ticks each hop with how long it took, then
  reports the server's version and whether TLS was used. A failure marks
  its hop and keeps the reason, to read and copy; **Show Field** (F6) goes
  to the field it is about. ⌘T or **Stop** stops a test that runs. Any
  change to the form sets the route back to not tested.
- A test that needs a password, a new SSH host key trusted, or your
  agreement to a shared connection asks in the route panel.
- **Save** (⌘S) saves. A refused Save says why under the field at fault,
  or over the buttons.
- **Save and Connect** keeps the sheet open while it connects, the route
  ticking, and closes it once connected. A failure stays in the panel.
- **Auto-connect** (off by default) opens the connection when DGopher
  starts, and connects its editors as they come into view.
- In a narrow window the route panel goes first, then the engine list;
  the result of a test then shows over the buttons.

With no project open, the sheet opens at once. **Save in**, under Shown
as, names the folder of a new project, made when you save; **Choose…**
picks another, and **Add Existing Folder…** lists one that exists
instead.

The sheet's keys are fixed: they cannot be changed in the keymap.

Where DGopher differs from DBeaver:

- One sheet in place of a wizard with pages and tabs.
- A URL goes in the engine list's search box; there is no separate URL
  field.
- A connection to another machine shows no environment chosen until you
  pick one, and does not save without it.
- Test Connection reports each hop of the route, with where a failure
  happened.

## While connecting

A connect that needs nothing from you stays silent. One that asks
something, or fails, shows one connecting surface, drawn on the
connection's route:

- **Questions** sit on the hop they are about: agreeing to a shared
  connection's route ([why](../safety.md#connections-from-a-project-file)),
  the password, and a new SSH host key to compare and trust. The
  password is still asked before anything opens. When several connects
  wait, the surface counts them, as "1 of 3".
- **Once answered,** the hops tick as they connect; the surface closes by
  itself once connected. **Stop** stops the connect; Esc hides the
  surface and the connect goes on. Esc on a question cancels it.
- **"Could not connect"** marks the hop that failed and gives the reason,
  with **Copy**. Its main button follows the cause: **Edit Connection**
  for a setting at fault, which opens the form at that field, or
  **Retry** for what may pass next time. The failure is also in the
  notifications.
- A changed SSH host key is refused: the surface says so and offers only
  **Copy** and **Close**.
- **What the server shows while connecting** sits on its hop too: a
  gateway's approval link, as Warpgate's, with **Open Page** and the
  security key to compare; "waiting for an administrator"; an SSH
  server's questions, with **Continue**; a security key to touch. The
  link opens only when you click it or press Enter. While the server
  waits on you, the connect waits too, up to 30 minutes, or until
  **Stop**; other connects keep their usual limits. Once connected, the
  same message for a new tab's connection is a notification. A plain
  warning the server sends as a connection opens shows only on a connect
  already on screen: it opens no surface and no notification. When a
  message says why the connect fails, as Teleport refusing a one-time
  code, the failure keeps it, on the surface and on the sheet's route.

Quiet reconnects ([after sleep](#after-sleep-or-a-network-change)) and
a failure an open view reports itself show no surface.

## Folders

Connections can be grouped in folders in the navigator, as in DBeaver.
Folders nest, and belong to one project; they are saved in its
`dgopher.json` ([fields](../project-files.md)).

- **New Folder…** is in the sidebar's **+**, on the project's menu, a
  folder's, and a connection's. From a connection, the folder is made beside it and the
  connection moves into it.
- Move a connection by dragging it onto a folder, or onto the project's
  name for the top level; by its **Move to Folder** menu; or with **Folder**
  under the form's Shown as, shown once the project has a folder. Folders
  drag too, but not into themselves.
- **Rename…** (F2) renames a folder, and the folders in it follow.
- **Delete…** (Delete) asks first, then deletes the folder and the folders
  in it. No connection is deleted: they all move to the deleted folder's
  parent.
- Folders come first, then connections, each by name.
- A folder's icon is muted until a connection in it is connected.

Where DGopher differs from DBeaver:

- A folder's name may not be empty or hold `/` or `\`, and two folders
  in one place may not share a name, even by case. DBeaver checks none of
  this.
- **Move to Folder** is not in DBeaver; it moves a connection without
  the mouse.
- On delete, DBeaver leaves the connections of a folder inside the deleted
  one in a folder that is gone; DGopher moves them to the parent too.

## Environments and colors

Each connection has an environment: development, staging or production.
It decides what asks before running; see [Safety model](../safety.md).

- A connection to another machine saves only once you choose its
  environment, Development included, and again when an edit points it at
  another machine. This is because the default, Development, asks nothing
  before a write. Local servers and files keep the default. Connections in
  the project file keep the environment they say.
- A connection's own color replaces its environment's in the navigator, its
  tabs and the band above its work. On staging and production, the band and
  the questions before a write keep the environment's color, so a color
  from a shared project cannot make production look safe.

## Connection URLs

Paste a URL, or a file path, into the engine list's search box to fill in
the form, including TLS. It is read on paste or ↵; a URL it cannot read
says why, and changes nothing. Editing a connection shows the
list after **Change engine**.

- Schemes: `postgres://`, `postgresql://`, `cockroachdb://`,
  `cockroach://`, `yugabytedb://`, `timescaledb://`, `mysql://`,
  `mariadb://`, `tidb://`, `clickhouse://`, `ch://`, `redis://`,
  `rediss://`, `valkey://`, `valkeys://`, `sqlite://`, `sqlite3://`, `duckdb://` and `file://`.
- ClickHouse's JDBC URLs, as DBeaver shows them, choose HTTP:
  `clickhouse:http://`, `clickhouse:https://` (verify-full TLS), with
  `ch` for `clickhouse` and an optional `jdbc:` before. A URL that names
  no protocol keeps the old rule: HTTP on ports 8123 and 8443, native
  elsewhere.
- TLS is read as each driver reads it:
  - PostgreSQL's `sslmode`: `verify-ca` and `verify-full` become
    verify-full.
  - MySQL's `ssl-mode` or `tls`: `tls=true` becomes verify-full.
  - ClickHouse's `secure` or JDBC's `ssl`, and `rediss://` and
    `valkeys://`, become
    verify-full, or require (encrypted, not verified) with `skip_verify`.
  - `ssl=true` or `ssl=false` on PostgreSQL and MySQL become require or
    disable.
- An unknown value, two values that disagree, or a `tls_server_name` is
  shown as an error rather than quietly taken as prefer. (The app checks
  the certificate against the URL's host.)

## Find local databases

**Find Local Databases…**, in the command palette or the connection
sheet's engine list, offers the databases a project folder describes and
those running in containers on this computer. Choosing one opens the
connection sheet filled in; nothing is saved until **Save**.

- **What is read**, in the project folder's top level only:
  - the compose file (`compose.yaml`, `compose.yml`, `docker-compose.yml`
    or `docker-compose.yaml`, with its `compose.override.*`): services whose
    image is a supported engine's, at the port they publish, with the login
    their environment sets (`POSTGRES_PASSWORD`, `MYSQL_*`, `MSSQL_SA_PASSWORD`,
    `MONGO_INITDB_ROOT_*` and the like). `${VAR}` values come from the
    folder's `.env`. A service that publishes no fixed port is noted, not
    offered.
  - `.env` and `.env.*` files: any value that is a database URL, such as
    `DATABASE_URL`, `REDIS_URL` or `MONGODB_URI`. A URL naming a compose
    service (`@db:5432`) is read as that service's published port.
  - running Docker or Podman containers, through the engine's API socket,
    read-only: `DOCKER_HOST` or `CONTAINER_HOST` when set, else the Docker
    CLI's current context, else the usual sockets.
- One server found in several places is one row, which says where it was
  found (`.env: DATABASE_URL +1`); the sheet's title lists every place.
  Servers the project has a connection to already are not offered.
- When a folder is added as a project and its files name a server on this
  computer it has no connection to, a notification offers **Add…** (one)
  or **Show…** (several). Nothing is read for the folders already listed
  when the app starts.
- Passwords found go to the keychain on **Save**, never to `dgopher.json`.
  A found connection starts as Development; one to another computer is
  marked **remote**, and Save asks for its environment first.
- Not found: rootless Podman without `podman.socket`, and Podman machine
  on macOS without `podman-mac-helper`. An Oracle container's service
  name (`FREEPDB1`) is not in its environment, so it is typed in.

DBeaver Community Edition finds no local databases; DGopher differs here.

## Import from DBeaver

**Import from DBeaver…**, in the sidebar's **+** menu, a project's menu
or the command palette, copies the connections DBeaver Community Edition
saved into a project.

- It looks in DBeaver's own folder (`DBeaverData`, including the Flatpak
  and Snap ones on Linux); **Choose…** picks another, such as a copied
  `workspace6` or project folder.
- Every connection is listed and ticked, except one DGopher cannot open
  and one the project has already (same engine, host, port, SSH server,
  database and user, or the same file). Hover a row's status for the
  reason, or for what did not carry over.
- Each connection goes into its DBeaver folder, made in the project when
  it is missing. A folder the project has already is used whatever its
  case: DBeaver's `Prod` goes into `prod`. A folder name holding `\`
  cannot be DGopher's, so the connection stops in the folder above it.
- Carried over: the engine, host, port, database, user, TLS mode and
  certificate files, the SSH tunnel and its jump hosts, a SOCKS proxy,
  read-only, the keep-alive interval, the bootstrap queries as
  Statements, the before-connect and after-disconnect shell commands
  (asked about before they first run, as a teammate's are), and the environment from DBeaver's
  connection type: `prod` is Production, `test` Staging, `dev`
  Development. A custom type that
  confirms every statement is Production, one that confirms data
  changes Staging. Auto-commit is kept where it differs from the
  environment's default.
- DBeaver gives every new connection its `dev` type, so that type says
  nothing of the server. A server on another machine left on it shows
  **Choose…** in place of its environment, and is imported only once one
  is chosen, as the connection form asks.
- **Import saved passwords into the keychain** is off until you tick it.
  DBeaver keeps passwords encrypted with a key written in its source, so
  DGopher can read them; ticked, they go to the system keychain, never
  to `dgopher.json`. Unticked, a connection whose password DBeaver saved
  asks for it each time it connects; an SSH or proxy password is not
  asked for, so type it in the connection's settings, as the message
  after the import says.
- Not imported: DBeaver's empty folders, connection colors, filters and
  driver properties; Oracle TNS aliases; MotherDuck; a key pasted into
  DBeaver rather than a key file; and projects locked with a DBeaver
  project password. DBeaver before 6.1.3 kept connections in XML, which is not
  read.

Each connection imported is in the [audit log](../audit-log.md) as added.

## Passwords

The password comes from the system keychain, a `DGOPHER_*` environment
variable, a command such as a password manager, a cloud identity, or is
asked every time. [Secrets](../safety.md#secrets) explains each.

## TLS

- Modes: off, prefer, require, or verify (the certificate and the host
  name), with a custom CA file.
- A client certificate logs in where the server asks for one.
- Prefer uses TLS when the server offers it, and connects without TLS when
  it does not.
- Prefer and require encrypt but do not check who the server is. So on
  PostgreSQL, under either mode, a server that asks for the password in
  clear text is refused. See [Secrets](../safety.md#rules-for-each-protocol).
- Whether TLS was used shows after the server's version ("TLS" or "no
  TLS"), and in the connect's audit entry.
- ClickHouse over HTTP ignores `HTTP_PROXY` and refuses redirects to
  another host, so its password stays with the server.
- A DuckDB server's TLS is off, verify (the system's certificates and
  the host name) or **Pin**: the certificate whose SHA-256 you give,
  whatever names or signed it, as a server's own self-signed one. **Read
  from server** reads the certificate through the connection's SSH tunnel
  or proxy and shows its fingerprint to compare with the one from the
  server's administrator; **Use This Fingerprint** pins it. Through a
  tunnel or a proxy the server is reached at 127.0.0.1, which no
  certificate names, so there TLS is pinned or off. A new connection's TLS
  starts off for `localhost` and verified elsewhere, as DuckDB's does.

## SSH tunnels

- **Sign in with** ticks the ways to try, in turn: the SSH agent, a key
  file with a passphrase, a password. Each shows only its own fields, and
  only the ways ticked are saved. **Jump hosts…** adds the jump hosts.
- **Secrets from** (keychain or command) is one menu for the tunnel. A
  command prints the key's passphrase while a key file is ticked, else the
  password.
- **SSH host** also takes a `Host` of your `~/.ssh/config`. The button
  beside it (or Alt+↓ in the field) lists them. The fields left empty
  take the file's values: the address, port, user, key file and jump
  hosts (`HostName`, `Port`, `User`, the first readable `IdentityFile`,
  `ProxyJump`, and `Include`d files). A field you type wins, and says
  what the file has under it. A line under the fields says what the
  host resolves to, and the route shows `bastion → user@host:port`.
- The alias is saved, not what it resolves to, and resolved again at
  each connect: a bastion that moves in the file follows. A host that
  uses `ProxyCommand`, or reaches a jump host that does, is refused, since
  DGopher never runs it. A `Match` block other than `Match host` or
  `Match all`, as `Match exec`, is skipped. `/etc/ssh/ssh_config` is not
  read. A host name with a dot keeps reaching that host unless its block
  sets a `HostName`.
- Jump hosts work as `ssh -J` does. A jump host logs in with the key file
  or the agent; the password goes only to the final SSH host. So a tunnel
  through jump hosts needs a key or the agent.
- **Keyboard-interactive** login, after the ways above: the final SSH
  host's questions show on the connecting surface, as Warpgate's
  "Press Enter when done" with its approval link, or a one-time code.
  DGopher never answers them with the saved password, and a jump host's
  are never asked.
- Host keys are checked against `known_hosts`, including each jump host's.
  A new host must be trusted explicitly after you compare its fingerprint:
  when connecting, the question shows on the SSH tunnel's hop of the
  [connecting route](#while-connecting); in the form's test, in its route
  panel. A changed host key is refused as a possible attack.
- **A tunnel that ends after connecting,** as when the network drops or
  the SSH server restarts, fails its connection with "SSH tunnel closed"
  and the reason, in a dialog. Open transactions were lost with it: each
  one's rollback is audited and named in the error. Tabs stay open;
  **Reconnect** connects again. A tunnel that ends is never reconnected on
  its own; only the check after sleep, below, reconnects, and only a
  connection that holds no work.

## After sleep or a network change

When the computer wakes, or the network comes back after being offline,
DGopher checks each connected server: it pings it in the background and
waits up to 5 seconds. SQLite, DuckDB and other local files are left
alone, as a sleep loses them nothing. While the system says it is
offline, the check after a wake waits for the network to come back.

- **The server answers:** nothing changes.
- **No answer, and a tab holds work** (an open transaction, rows waiting
  to be committed, or a tab's changes not applied): the connection fails.
  Its tabs give up their sessions as at a disconnect, each open
  transaction's rollback is audited, and one dialog, "Transaction lost
  while asleep" (or "while offline"), names the connection and what was
  lost, with **Reconnect**. A lost transaction is always reported, never
  hidden, and the connection is never reconnected without you.
- **No answer, and no work:** DGopher reconnects it quietly through the
  usual connect, which still checks the trusted destination, the
  environment and the password, and rebuilds any SSH tunnel. Editors stay;
  their next run is refused once, as their session was reset. Other tabs
  wait for the connection and open again. If connecting would ask you
  something (whether to trust the destination, a password, a new SSH host
  key), it asks nothing: the connection is marked failed and a
  notification, "Reconnect <name>: <reason>", offers **Reconnect**, which
  connects as usual and asks. A failed reconnect is a notification too,
  never a dialog. A reconnect that works only adds "Reconnected <name>
  after sleep" to the notifications.

The idle limits ([safety](../safety.md#idle-transactions)) start again at
the wake, so sleep does not count as idle time.

## Keep-alive

**Keep-alive**, under the form's Options, pings each idle session of a
connection every so many seconds, so that a firewall, NAT or proxy with
an idle timeout does not drop it. A session is an editor's or a data
grid's own connection to the server. It is off (0) by default, as in
DBeaver.

- Only a session that sent nothing for the interval is pinged; one
  running a statement, or still reading rows, is left alone.
- Pings do not count as use: the idle-connection and idle-transaction
  limits run as without them.
- Each ping is in the [audit log](../audit-log.md) as traffic.
- Nothing is pinged while the system is offline, and after a wake the
  interval starts again, once the check after sleep has run.
- SQL servers only. SQLite and DuckDB are local files, and a DuckDB
  server's connection keeps itself alive with Quack's heartbeat. Redis and
  Valkey connections ping by themselves, through their client. MongoDB keeps no
  connection for a tab, and its driver retries on a fresh one.

Where DGopher differs from DBeaver:

- DBeaver pings every session, busy ones included; DGopher pings only
  idle ones.
- After a failed ping, DBeaver reconnects at once. DGopher lets the
  connection go and connects again at the next statement; a transaction
  that was open is reported lost by that statement, never hidden.

## On connect

The **On connect** section runs things as the connection connects and
disconnects. Each row is off until switched on.

- **Run before** runs a command before connecting, as a VPN, a tunnel
  or `kubectl port-forward`. **After it starts** chooses:
  - **Wait for it to end**: it must end with status 0 within 30 seconds,
    as `wg-quick up corp`.
  - **Keep it running**: it runs until the connection closes, as a port
    forward. **Ready when open** names a `host:port` the connect waits for
    (within 15 seconds unless **Within** says otherwise); without one, the
    command is ready once it has run for a second.
- **tsh proxy db…**, beside it, fills in a Teleport tunnel, `tsh proxy
  db --tunnel`, from the database, its user and name, and optionally the
  proxy and the cluster. It points the server at `127.0.0.1` and a free
  local port, turns TLS off for that local hop (the tunnel's own to
  Teleport is verified), clears the password (the tunnel signs in with
  your Teleport certificate), and keeps the command running; **Undo**
  puts it back. Under the command, when it runs `tsh` from your `PATH`, a
  line says who `tsh` is signed in as and until when. Connecting first asks `tsh status`: with the login
  missing or expired, the surface offers **Sign In**, which runs `tsh
  login` and opens the browser for SSO, and **Copy Command**. An account
  that signs in with a password or a one-time code needs a terminal:
  the surface says to run the command there, then **Retry**. With
  per-session MFA, a touch of a security key shows on the surface;
  Teleport takes no one-time code for it, and the surface says so when
  your account has only one.
- **kubectl port-forward…**, at the end of the Command's label, fills in
  the command from a namespace, a service or pod and its port. It also
  points the server at `127.0.0.1` and a free local port, keeps the
  command running and waits for that port; **Undo** in the toast puts it
  all back. With TLS on Verify, it warns that `127.0.0.1` will not match
  the server's certificate.
- **Run after** runs a command after every disconnect: one you ask for,
  an idle one, a lost tunnel or command, and quitting. Its failure is a
  toast and an audit entry; the disconnect does not wait for it.
- **Statements** run, in order, on every new session: the editors', the
  navigator's and the reads' the app makes, and each reconnect's. A
  failing statement stops the connect, and the route says which one. SQL
  engines only, SQLite and DuckDB included.

Commands start directly, without a shell; for pipes or `&&`, write
`sh -c '…'`. A kept command that ends while connected drops the
connection, as a closed SSH tunnel does, and **Reconnect** starts it again.
A reconnect after sleep does not run a command on its own: it waits for
you, as a password command does. A connect waits for the last session's
Run after to end first. Test Connection runs the commands too, and
reports each; testing a connection that is open uses its running
command, and does not run Run after. Test asks, as Save does, before
statements the safety policy confirms.

Where DGopher differs from DBeaver:

- DBeaver has four events (before and after connect, before and after
  disconnect); DGopher has the two that start and stop what a connection
  needs.
- DBeaver fills in `${host}` and other variables; DGopher runs the command
  as written.
- DBeaver can ignore a failing bootstrap query; DGopher stops the connect,
  so a session never runs without the settings it was given.
- DGopher adds readiness on a port and the kubectl preset, and shows both
  commands and the statements as hops of the route.

## Gateways: Warpgate and Teleport

**Warpgate…**, at the end of the Server heading, fills in the settings to
reach a target through [Warpgate](https://github.com/warp-tech/warpgate):
its host, your Warpgate user and the target.

- PostgreSQL and its family: port 55432, user `you#target`, TLS
  **Verify** (Warpgate asks for the password in clear text, which DGopher
  sends only then), **Cancel with** `pg_cancel_backend` for PostgreSQL,
  TimescaleDB and YugabyteDB (Warpgate drops the protocol's cancel), and a 60-second keep-alive (Warpgate closes idle
  sessions after 10 minutes). If you sign in to Warpgate with Google,
  leave Password empty: you approve each connection in your browser, from
  the link the surface shows.
- MySQL and its family: port 33306, user `you#target`, TLS **Verify**.
  MySQL cannot show Warpgate's link, so it needs a Warpgate password.
- Redis, Valkey and MongoDB, which Warpgate does not proxy: the SSH
  tunnel to Warpgate's SSH listener, port 2222, user `you:target`. The
  server stays the database as the target sees it.

Without Warpgate's `web_approval_grace_period_seconds`, every new tab and
every cancel asks for your approval again; a cancel not approved within
5 seconds drops the connection. A user name starting `ticket-`, a
Warpgate ticket, is refused, since it would be saved in the project file.

Teleport goes through its own tunnel: see **tsh proxy db…** under
[On connect](#on-connect).

## Proxies

SOCKS5 or HTTP CONNECT, to the server or to the SSH host, with a user and
a password kept in the keychain.

## Cloud identities and Kerberos

- **Cloud IAM.** PostgreSQL and MySQL can log in with an AWS IAM, Google
  Cloud IAM or Microsoft Entra ID token instead of a password. The cloud's
  own tool (`aws`, `gcloud`, `az`) prints the token after its single
  sign-on. The app makes a new one for new connections as it ages, and
  sends it only over verified TLS: verify-full, with the server's CA file
  unless the system trusts it (AWS's RDS CA bundle, Cloud SQL's server CA).
  AWS takes a region and a profile.
- **LDAP and PAM.** MySQL can send the password as clear text, over verified
  TLS only, as LDAP and PAM logins need. PostgreSQL's LDAP and PAM logins
  take the password as usual, under require or verify-full.
- **Kerberos.** A PostgreSQL server that asks for it gets the ticket from
  your `kinit`, from the credentials cache that `KRB5CCNAME` names, as
  `krb5.conf` (or `KRB5_CONFIG`) sets up. On Windows it uses your login's
  credentials.

## Redis topologies

- **Cluster.** Connect through any node. The key browser scans every
  master, and the console reaches a key on whichever node holds it. A
  Redis cluster has database 0 only; a Valkey cluster may open another
  when its servers set `cluster-databases` (Valkey 9.0 and later).
- **Sentinel.** The connection follows the master to its replacement after
  a failover. It logs in to the sentinels with their own user and password,
  kept in the keychain.
- **SSH.** Through a tunnel, every node is reached through the SSH server.
- The form also sets the key separator for the key tree, and the database
  index.

## The navigator

Each project shows in sections: Connections (open at first), Queries,
Dashboards and Data Models. Each shows a count and, when pointed at, a +
that makes another. With only one project, its name is in the sidebar's
top row and its sections at the top.

- A query file shows, on its line, the connection its `-- connection:`
  line names: a dot in its environment's color before the file's name, and
  the connection's name after it, or the ID in the warning color if no
  connection has it.
- A connection is a tree of databases, schemas, tables, views and columns,
  read as you open it, with row estimates. A database with one schema shows
  that schema's folders directly.
- The navigator follows the tab in front, selecting its query file, table,
  dashboard, data model or connection, and opening what holds it.
- Resting the pointer on a table or a view, or Alt+clicking it, shows its
  [card](sql-editor.md#hover-cards), beside the sidebar.

### Schema objects

A schema's other objects are in folders by kind. Opening one shows its
definition in an editor, where you can change and run it.

The folders are functions and procedures, triggers, sequences and types,
where the engine has them, plus extensions (PostgreSQL), events (MySQL),
macros (DuckDB) and projections (ClickHouse).

A PostgreSQL partitioned table lists its partitions with their bounds.
Open a partition's rows, detach it, or make a new one, its statement
written for the table's partitioning strategy.

### Read Catalog

For very large schemas, **Read Catalog** on a schema sets how much the app
reads. The choice is kept in the project file.

| Choice | Reads |
| --- | --- |
| As Needed | tables with their sizes; a table's columns once it is opened or named in an editor |
| Names Only | no sizes, and columns only once a table is opened, never for completion or the editor's checks |
| Names and Columns | every column of the schema in one query, so completion needs no more |
| Everything | also routines, triggers, sequences and types |

### Menus

| Item | Menu offers |
| --- | --- |
| Empty sidebar | New Connection…, New Project…, Add Existing Folder… |
| Project | New Connection…, New SQL Editor (with a SQL connection), New Dashboard…, New Data Model…; Query History; Audit Log; Show in Files; Reload; Remove from Sidebar… |
| Connection | Connect or Disconnect (Cancel Connecting while it connects), Refresh, New SQL Editor, Run SQL File…, Search Objects…, Server Activity (servers only), Users and Privileges (where supported), Catalog Queries (SQL only), Back Up…, Restore… (not on read-only connections), a submenu for its schema, Edit Connection…, Duplicate, Delete Connection…; on Redis, Open Key Browser |
| Schema | New Table…, View ER Diagram, Import File as New Table…, Export Tables…, Copy Tables to Another Database…, Generate SQL Script…, Generate Documentation…, Save as Data Model…, Run SQL File…, Back Up…, Restore…, Search Objects…, Read Catalog, New SQL Editor, Refresh |
| Table or view | Open Data, View Structure, View DDL, New SQL: SELECT, Build a Query…, Copy Name, Rename…, Export Data…, Import Data…, Generate Test Data…, Drop…; tables also Copy to Another Database…, Compare Rows with…, Maintenance and Truncate…; partitioned tables also New Partition… |
| Partition | Open Data, Detach… |
| Column | Copy Name, Rename… (columns of tables) |
| Function, sequence, type, … | Open Definition, Copy Name |
| Query file, dashboard, data model | Rename…, Duplicate (query files), Delete… |

Keys in the navigator: ⌘↵ opens a `SELECT *` of the table in a new editor,
⌘R reads the schema again, ⌘C copies the table's name, F2 renames it, F4
shows its structure, and Delete opens a `DROP` of it in a new editor to
review and run. On a query file, dashboard or data model, Delete deletes
it.

**Catalog Queries**, on a connection's menu or in the palette, lists the
latest queries the app ran on its own to read the catalog (for the
navigator, completion and so on), with each one's time, arguments and
error.
