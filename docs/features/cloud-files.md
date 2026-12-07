# Cloud files

Query and import CSV, JSON and Parquet files on Amazon S3, S3-compatible
stores (MinIO, Ceph and others), Cloudflare R2, Google Cloud Storage, Azure
Blob Storage and plain HTTPS, read by DuckDB without downloading them
first. DBeaver CE passes typed `CREATE SECRET` and `s3://` queries to
DuckDB, but has no credentials, bucket browsing or URL opening.

## Open a URL

- **Open URL…** in the File menu and the palette (⌥⌘O) takes an `s3://`, `gs://`, `r2://`,
  `az://` or `https://` URL. Globs pass through, as
  `s3://lake/2026/*.parquet`. Enter opens an editor on the Files (DuckDB)
  connection with `SELECT * FROM read_parquet('…') LIMIT 1000`, as a
  dropped local file does. ⌥Enter imports the file into a new table of a
  connection you pick, the one chosen in the navigator first; with one SQL
  connection it goes there at once
  ([Import files](moving-data.md#import-files)).
- Each row names what signs the URL: a storage credential and its
  environment, your AWS chain for an `s3://` URL no credential covers, or
  "public". A URL no credential covers offers **New Storage Credential for
  …**.
- In an editor on a DuckDB connection with cloud access, typing inside an
  `s3://`, `gs://`, `r2://` or `az://` string under a credential's scope
  completes the next folder or file from the bucket's listing; a folder
  not listed yet is listed once you pause typing.
- Excel and XML files cannot be read from a URL: download them, then drop
  the file.
- Recent URLs are listed in the empty box and in Open Recent, kept without
  their query string, which may hold a pre-signed URL's signature. A URL
  with a query string opens in an editor that keeps no query file, so the
  signature never lands in the project; its tab shows a lock that says
  so. Closing it after editing asks, and Save asks where to save it.
- Pasting works in the Open URL box. Dropping URL text from a browser on
  the window does not open it.

## Storage credentials

A project's storage credentials sign the URLs under their scope. They are
listed under **Storage** in the navigator, once there is one; **New
Storage Credential…** is in the palette and the project's + menu.

- **Kinds and sign-ins:**

  | Kind | Signs in with |
  | --- | --- |
  | Amazon S3 | the AWS chain (profile, environment, SSO or instance role, in the AWS CLI's order; nothing kept), or access keys |
  | S3-compatible | access keys, with the endpoint, path or host URL style, and HTTPS (on by default; off warns for a host other than this computer) |
  | Cloudflare R2 | access keys and the account ID |
  | Google Cloud Storage | HMAC keys |
  | Azure Blob | the Azure CLI's sign-in, a managed identity, or a connection string |

  When Azure's sign-in fails, the error says to run `az login` or check
  the credential's sign-in.

- **Scope** is the bucket or prefix it signs, as `s3://lake/2026/`. As
  in DuckDB, it signs only URLs that start with it as written: an
  `s3://` scope does not sign `s3a://` URLs, nor a `gcs://` scope
  `gs://` ones. Where two scopes match a URL, the longer one signs; the
  form warns of an overlap.
- **Environment** works as a connection's: writes under a Production
  credential's scope ask you to type its name
  ([Safety](../safety.md#cloud-storage)).
- **Test** lists the scope with the credential as typed, and says why it
  failed: access denied, a host it cannot reach, or a DuckDB extension it
  needs.
- Secrets (secret keys, a connection string) go to the system keychain,
  never to `dgopher.json`. A teammate's credential whose secret is not in
  your keychain says **no secret** on its row; edit it (F4) to enter yours.
- **Browsing:** expanding a credential lists its scope one level at a time,
  folders first, then files with their size (sizes on S3, S3-compatible, R2
  and Google Cloud Storage). A listing stops at 10,000 objects and says the
  list is incomplete; Esc or collapsing stops it. In such an open folder, the
  navigator's filter lists again the names that start with what you typed
  (case-sensitive), once typing pauses, under **Matches for "…"**.
  Unlike the rest of the filter, which matches any part of a name in any
  case, this remote match is case-sensitive and matches the start of a name.
- **Menus:** a credential has Open URL in it, Edit (F4), Test, Refresh,
  Copy Scope URL and Delete; a folder has Open All Parquet Files, Import
  All into a Connection, Insert into Editor (⌥↵), Copy URL and Refresh; a
  file has Open, Import into a Connection, Insert into Editor (⌥↵) and Copy
  URL. Insert into Editor writes `read_parquet('<url>')`, `read_csv(…)` or
  `read_json(…)` (a folder's `<folder>**/*.parquet`) at the caret of the
  editor in front, when that editor reads cloud storage, as Files (DuckDB);
  dragging the row onto the editor does the same.

## DuckDB extensions

DuckDB reads cloud files with its `httpfs` extension, signs in through the
AWS chain with `aws`, and reads Azure with `azure`. None is built into
DGopher, and DuckDB's own silent download is turned off. When a query, a
Test or a listing needs one, the app asks once for all that are missing,
with their size and source (`extensions.duckdb.org`), then downloads them
to `~/.duckdb/extensions`, loads the credentials that were waiting for
them, and runs what was asked. Cancel leaves the error with a **Download**
button to ask again.

## Large scans and the result footer

- Before a statement that names `s3://`, `gs://` or `r2://` files runs,
  the app sums their sizes from the bucket listing (no file is
  downloaded). Above 1 GB it asks once per tab, naming the files' total:
  Parquet often reads only the columns it needs, so less may be read.
  HTTPS and Azure files are not sized, and sizing gives up after 5 seconds.
- The result's footer names the scheme, the number of files and what
  signed them, as `s3 · 4,182 files · prod-lake`, or says **size not checked**.

## Which connections read the cloud

- Files (DuckDB) and every other in-memory DuckDB connection read cloud
  files with the project's credentials.
- A DuckDB file connection reads none until you allow it: its query says
  **Cloud access is off for warehouse.duckdb** with **Allow Cloud
  Access…**, which names the file and the credentials it would get. The
  choice is kept in your own settings, never in the project, and the
  connection's menu turns it off again. See
  [Safety](../safety.md#cloud-storage) for why.
