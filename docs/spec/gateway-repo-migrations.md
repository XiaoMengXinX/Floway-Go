# gateway-repo-migrations: SQLite migrations

These specifications cover the migration runner, the ledger, and the schema and data transformations for the ported migrations through 0135.

| File | Contents |
|---|---|
| This file | Runner, ledger, transactions and PRAGMAs, SQLite semantics, notation, vector format |
| [gateway-repo-migrations-0001-0065.md](gateway-repo-migrations-0001-0065.md) | `0001_init.sql` through `0065_responses_state.sql` |
| [gateway-repo-migrations-0066-0124.md](gateway-repo-migrations-0066-0124.md) | `0066_expiration_sweeps.sql` through `0124_user_email.sql` |
| [Migration 0125](#migration-0125) | `0125_site_settings_offload_large_request_fields.sql` |
| [Migration 0126](#migration-0126) | `0126_external_identities.sql` |
| [Migration 0127](#migration-0127) | `0127_rename_inbound_pack_owner_kind.sql` |
| [Migration 0128](#migration-0128) | `0128_passkeys_and_site_public_origin.sql` |
| [Migration 0129](#migration-0129) | `0129_plugin_storage.sql` |
| [Migration 0130](#migration-0130) | `0130_plugin_scheduled_jobs.sql` |
| [Migration 0131](#migration-0131) | `0131_unify_chatgpt_quota_metric_labels.sql` |
| [Migration 0132](#migration-0132) | `0132_split_vendor_dialect.sql` |
| [Migration 0133](#migration-0133) | `0133_add_protocol_target_options.sql` |
| [Migration 0134](#migration-0134) | `0134_add_common_shaping_options.sql` |
| [Migration 0135](#migration-0135) | `0135_add_protocol_translation_options.sql` |

Dependencies: `SqlDatabase` (`libs/platform`, provides `exec` and `prepare(...).bind(...).run()/all()`) and `createNodeSqliteDatabase` (`platforms/node`, opens the database).

## Migration 0125

`0125_site_settings_offload_large_request_fields.sql` appends `offload_large_request_fields INTEGER CHECK (offload_large_request_fields IS NULL OR offload_large_request_fields IN (0, 1))` to `site_settings` after `id, site_name, updated_at`. Existing rows, including the seeded singleton, receive NULL. All defaults remain absent. Only `updated_at` has PRAGMA `notnull = 1`.

## Migration 0126

`0126_external_identities.sql` uses ordinary rowid tables with no column defaults or foreign keys. Index keys use ascending BINARY order with auxiliary rowid.

- Create empty `external_identities` with required columns in order `issuer TEXT, subject TEXT, user_id INTEGER, provider_username TEXT, id_token_claims_json TEXT, created_at TEXT`. Unique `user_id` uses `sqlite_autoindex_external_identities_1`. Primary key `(issuer, subject)` uses `sqlite_autoindex_external_identities_2`. Both indexes are full. Claims accept arbitrary text.
- Append nullable `expires_at TEXT` to `sessions` after `last_seen_at`. Existing sessions get NULL. Add nonunique `idx_sessions_expires` on `expires_at` where `expires_at IS NOT NULL`. Keep the user and primary key indexes.
- Create `single_sign_on_settings` with `id INTEGER PRIMARY KEY` constrained to 1 (rowid alias), followed by required `enabled INTEGER, provider_name TEXT, issuer TEXT, client_id TEXT, client_secret TEXT, public_origin TEXT, scopes TEXT, default_group_ids_json TEXT, session_ttl_hours INTEGER, updated_at TEXT`. Only 0 and 1 are valid for enabled. No indexes or other checks. Insert `1, 0, 'SSO', '', '', '', '', 'openid profile email', '[]', 168` and the current SQLite UTC time in `YYYY-MM-DDTHH:mm:ss.sssZ` format.

## Migration 0127

Update every `spilled_files` row with `owner_kind = 'inbound-json-pack'` to `inbound-pack`, including claimed rows in any state. Preserve file keys, paths, ownership keys, deadlines and claims. A collision on the unique owned pair fails the update.

## Migration 0128

Apply the following changes in order. All tables use ordinary rowids, no column defaults and no foreign keys. Both new TEXT primary keys allow NULL under SQLite rowid semantics. All secondary indexes are nonunique, ascending and full.

1. Append nullable `public_origin TEXT` to `site_settings`, requiring length at least one for non-null values. Update only existing row 1 from SSO row 1. Map the empty string or an absent source to NULL. Preserve whitespace, trailing slashes and both timestamps.
2. Rebuild `single_sign_on_settings` through `single_sign_on_settings_next` with the columns and constraints from migration 0126 except `public_origin`. Copy all remaining values verbatim. An empty table stays empty.
3. Create `passkeys` with `id TEXT PRIMARY KEY, user_id INTEGER, name TEXT, public_key TEXT, counter INTEGER, device_type TEXT, backed_up INTEGER, transports_json TEXT, aaguid TEXT, created_at TEXT, last_used_at TEXT`. All fields after the ID are required except last use. Require a name length of 1 to 64, a nonnegative counter, device type `singleDevice` or `multiDevice`, and backed-up status 0 or 1. Create `idx_passkeys_user_id` on `user_id`.
4. Create `passkey_challenges` with `id TEXT PRIMARY KEY, kind TEXT, user_id INTEGER, challenge TEXT, rp_id TEXT, origin TEXT, expires_at TEXT, created_at TEXT`. All fields after the ID are required except user ID. Require kind `registration` or `authentication`. Create `idx_passkey_challenges_expires` on `expires_at`.

## Migration 0129

`plugin_kv` and `plugin_files` each use a primary key of `(plugin_id, key)`. Times are Unix milliseconds. A row with `expires_at` equal to the current time is expired. Plugin storage remains accessible by ID across changes to the installed archive and its evaluation.

The partial indexes `idx_plugin_kv_expires_at` and `idx_plugin_files_expires_at` cover `(expires_at, plugin_id, key)` where `expires_at IS NOT NULL`. The `plugin_files_retire_replaced` trigger runs when an update changes `storage_key`. The `plugin_files_retire_deleted` trigger runs after every deletion. Both insert the old storage key into `spilled_files` with owner kind `plugin-file`, owner key `json_array(OLD.plugin_id, OLD.key)`, state `retired` and `collect_after = 0`. A duplicate file key rolls back the statement, including all affected metadata rows.

## Migration 0130

`plugin_scheduled_jobs` stores one row per `(plugin_id, job_id)`. Claims set `locked_until` and `lock_token`. Completion with the matching token clears both fields and records `last_run_at` and `last_error`. Uninstall deletes the plugin row, job history, KV rows and file metadata in separate steps. File deletion returns storage keys for immediate cleanup and queues retired blobs in `spilled_files`.

## Migration 0131

Canonicalizes historical ChatGPT-only `quota.window.used_percent` samples whose text limit is empty or premium and whose window is numeric. Replaces the limit with codex, retaining the remaining label JSON and the newest sample in each minute bucket. Existing canonical samples win equal timestamps; for competing legacy samples with equal timestamps the lexically greater original label JSON wins. Removes only the selected legacy rows. Other providers, unknown upstream IDs, metric names, named limits, and nonnumeric windows remain unchanged. No table structure changes. Older versions can write the legacy series again, but cannot restore the original labels of migrated samples.

## Migration 0132

Split `vendorDialect` in upstream, manual model and cached model overrides. DeepSeek sets the Chat token parameter, thinking style and JSON schema fallback. Qwen sets the Chat token parameter and both Chat and Responses thinking styles. Mistral sets the Chat token parameter and strict field whitelist. Standard sets all five. Each dialect overwrites the fields it defines. Other fields retain their existing values or inherit from the parent layer. For example, a DeepSeek model override inherits a Mistral upstream’s whitelist.

Cached model `options` store all five resolved fields and set `openaiChatCompletionsContinuousUsageStats` to false.

## Migration 0133

Migrations 0133–0135 fill missing keys in `upstream_models.model_json` where `options` is an object. They preserve existing values including explicit nulls, leave overrides unchanged and retain the cache revision and fetch time.

Migration 0133 defaults `openaiChatCompletionsTargetProtocol`, `openaiResponsesTargetProtocol`, `anthropicMessagesTargetProtocol` and `geminiGenerateContentTargetProtocol` to `"auto"`.

## Migration 0134

Default `usageReasoningTokensAccounting` to `"auto"`, `forceBreakPrefixCache` and `mergeConsecutiveSameRole` to false, `minMaxTokens` to 0 and `budgetToEffortThresholds` to `{"lowMax":2048,"mediumMax":8192,"highMax":32768}`.

## Migration 0135

Default `openaiChatCompletionsToolResultMedia` to `"hoist-to-user"`, `anthropicMessagesFallbackMaxTokens` to `{"preset":"auto"}` and `geminiGenerateContentMissingThoughtSignature` to `"skip-sentinel"`.

## Compatibility requirements

1. On startup, the Go version must upgrade a database left by the reference implementation at any level to the latest level, producing the same contents as a reference upgrade.
2. The reference implementation must be able to open and further upgrade databases created or upgraded by Go. The ledger table name, columns, and recorded filenames must therefore match exactly.
3. SQL formatting may differ. The semantics of `sqlite_schema` must match for tables, column order, declared types, NOT NULL, DEFAULT, PRIMARY KEY, collation, WITHOUT ROWID, AUTOINCREMENT, foreign keys, indexes (name, columns, direction, expression, partial predicate), triggers (name, timing, event, behavior), and the values accepted by CHECK. Column order is part of the interface because later migrations copy entire rows using INSERT without column names.
4. Compare JSON text written back byte for byte, including key order, minification, and number formatting.

## Symbols

### gateway/repo/src/migrations-dir.ts

| Symbol | Description |
|---|---|
| `migrationsDir` | A `URL` constant pointing to the `src` directory's sibling `migrations/` with a trailing slash. Resolve it relative to the module's own URL without accessing the filesystem. The Go migration runner embeds the SQL files in `migrations.Files` |

### platforms/node/src/migrate.ts

| Symbol | Description |
|---|---|
| `DEFAULT_MIGRATIONS_DIR` | Filesystem path converted from `migrationsDir`, evaluated once at module load |
| `applyMigrations(db, dir = DEFAULT_MIGRATIONS_DIR)` | Asynchronous, returns no value. Applies all pending migrations in order |

Steps for `applyMigrations`:

1. Outside any explicit transaction, create the ledger `_migrations` with a single column `name TEXT PRIMARY KEY`. Leave it unchanged if it already exists. `name` has no NOT NULL constraint, so `PRAGMA table_xinfo` shows `notnull=0` and `pk=1`.
2. Read all ledger `name` values once. Only TEXT matches filenames. Even if a BLOB contains the exact UTF-8 bytes of a filename, execute the file and add a separate TEXT entry. Do not reread the ledger during the run.
3. List direct children of `dir`. Keep only names ending in `.sql` (case-sensitive, without checking for regular files). Sort in ascending UTF-16 code unit order.
4. Process each entry in turn. If its name is in the applied set, skip it without reading the file or comparing contents. Otherwise:
   1. Read the entire file as UTF-8 before BEGIN. Propagate read errors directly. Earlier commits stand.
   2. Execute `BEGIN` (deferred). Propagate errors directly without running ROLLBACK.
   3. Pass the entire file to `exec` as a single multi-statement SQL script. Do not split on semicolons because files contain trigger bodies, trailing comments, and empty statements.
   4. Insert the filename into `_migrations` (full basename including `.sql`).
   5. Execute `COMMIT`.
   6. If any of steps 3 through 5 fails, execute `ROLLBACK`, ignore any error from ROLLBACK itself, and throw the original error without wrapping or prefixing it. Stop processing files.

Resulting behavior:

| Case | Result |
|---|---|
| Empty directory | Only `_migrations` is created |
| Empty file or comments only | Recorded as applied |
| Failure midway | Undo all schema and data changes for that file and omit it from the ledger. Earlier files remain applied. After a fix, rerunning resumes at that file |
| Unknown ledger name | Keep it unchanged without error |
| Ledger gap or new file sorting before applied files | Execute missing files in filename order regardless of gaps, without comparing against a maximum level |
| File ends its own transaction and the subsequent COMMIT fails | Throw `cannot commit - no transaction is active`. Changes committed inside the file and the autocommitted ledger row persist |
| Directory named `*.sql` | Read error (`EISDIR` in Node) before opening a transaction |

Errors come directly from SQLite, e.g. `near "NOT": syntax error`. Startup waits for `applyMigrations` before creating the repo, listening on a port, or starting scheduled maintenance. Failure aborts process startup. There are no retries, file locks, checksums, down migrations, or progress logs. Concurrent startup of two processes relies on SQLite locking. The default busy timeout is 0, so contention produces `database is locked`.

### Filenames

The migration sequence skips `0012` and `0095`. Both `0011` and `0025` have two files each, sorted by full filename:

- `0011_drop_models_cache_v2.sql` precedes `0011_usage_cost_snapshot.sql`
- `0025_drop_messages_count_tokens.sql` precedes `0025_responses_item_metadata.sql`

The two linked ranges cover filenames through 0124. See [migration 0125](#migration-0125) through [migration 0135](#migration-0135) above. The schema vectors identify each migration by `levels[].migration`. Cloudflare D1 deployments use a separate `d1_migrations` table that the runner ignores. A database exported from D1 without `_migrations` is treated as level 0 and fails at the first `CREATE TABLE`.

## Connection and PRAGMAs

| Setting | Value | Effect |
|---|---|---|
| `foreign_keys` | ON, set after opening the connection and before migrations | Enforce foreign keys throughout migration. Changes to this PRAGMA inside a transaction have no effect, so migration files cannot disable it |
| `legacy_alter_table` | OFF | `RENAME TO` rewrites references in other tables' REFERENCES clauses, indexes, and triggers. A rename fails if the schema references a missing table |
| `defer_foreign_keys` | OFF | Check foreign keys after each statement |
| `recursive_triggers` | OFF | Triggers cannot recursively fire themselves |
| Journal mode, synchronous, busy timeout | SQLite defaults (`delete`, FULL, 0) | The reference implementation leaves these unchanged |

Before opening the database, `createNodeSqliteDatabase(path)` recursively creates the parent directory of `path`, so the default path `./data/floway.db` works on first deployment. For statement result semantics (direct change counts, numeric binding, safe integer checks, atomic batches), see [gateway-repo.md](gateway-repo.md#database-semantics).

`prepare` executes only the first nonempty statement and ignores subsequent SQL. `exec` runs the entire script. Go's `Prepare` and `Query` use the former semantics, direct calls to `Exec` the latter. Unbound parameters take SQL NULL. Double quotes delimit identifiers, so `SELECT "abc" AS x` raises `no such column: "abc" - should this be a string literal in single-quotes?`. When reading TEXT, replace the maximal invalid prefix of each invalid UTF-8 sequence with U+FFFD. Preserve BLOB bytes.

Use the same connection with `foreign_keys` enabled from BEGIN through COMMIT. Pin the connection or limit the pool to one connection.

With foreign keys enabled, `DROP TABLE` on a parent implicitly deletes all rows first, invoking `ON DELETE CASCADE` on child tables without firing DELETE triggers. This determines two outcomes:

- `0034` and `0038` rebuild `upstreams`, emptying `models_cache`.
- `0102` and `0105` save and drop child tables first, then restore them after rebuilding `upstreams`, preserving child data.

`DROP TABLE` also removes the table's own indexes and triggers. Triggers on other tables that merely reference it remain.

## Required SQLite features

- JSON: `json`, `json_valid`, `json_type`, `json_extract`, `->`, `json_set`, `json_insert` (including `[#]`), `json_remove`, `json_patch`, `json_object`, `json_array`, `json_quote`, `json_array_length`, `json_group_array`, `json_group_object`, `json_each`.
- Math functions: `pow`, `sqrt`, `atan2`, `degrees`, `round`.
- `printf` with `%!.*g`, `%0*d`, and `%*s`, plus `iif`, `strftime('%f')`, and `randomblob`.
- `UPDATE ... FROM`, `RENAME COLUMN`, window functions, recursive CTEs, partial indexes, expression indexes, upsert.

The reference implementation runs on SQLite 3.55.0, which also generated the vectors.

### JSON semantics

| Topic | Semantics |
|---|---|
| Missing key vs. JSON null | `json_type` returns SQL NULL for a missing path and the text `null` for JSON null. `json_extract` returns SQL NULL for both. In these specifications, “present” means `json_type` is non-NULL and “non-null” means `json_extract` is non-NULL |
| Booleans | `json_extract` converts true/false to integers 1/0, so numeric 1 also passes an equality check against 1. “True” means the extracted value equals 1, including JSON true and numeric 1 |
| Rebuilding arrays or objects | Elements come from `json_each.value` and pass through SQL values. true/false become 1/0, numbers use SQLite formatting (`1e3` becomes `1000.0`, `1.50` becomes `1.5`), null stays null, and object and array contents stay intact. When rewriting a whole row, this also applies to unchanged elements |
| Applying JSON functions to elements | String elements are parsed as JSON text, so an element like `"x"` causes the migration to fail with `malformed JSON`. `0018`, `0025`, `0049`, `0070`, and `0073` write back only modified elements, so strings containing valid JSON (`"5"`, `"null"`, `"[]"`, `"{\"a\":null}"`) pass validation and retain their original strings. Other array rebuilds write back parsed results, turning `"5"` into 5. Steps that read only the element itself without accessing fields (`0016`, `0033`, `0104`, `0107`, `0122`) preserve strings |
| Moving a single value | `json_extract` also passes values through SQL, preserving strings and the contents of objects and arrays |
| Expected arrays | Lists are extracted with `json_extract` before expansion. JSON null acts as an empty list. Strings are parsed as JSON text, so `"x"` fails the migration (in `0033` and `0055` the list occupies the whole column, and for `0054` see its `tiers` entry). Objects expand to an array of values in member order. Steps explicitly requiring an array skip other types |
| Filtering arrays | Filters use SQL comparisons. Comparing JSON null to any value yields NULL, so null elements also drop out. This applies to `0016`, `0104`, and `0122` |
| Rewriting | UPDATE minifies the entire matched document. Unmatched rows remain byte-for-byte intact |
| Numbers | Numbers copied with a document retain their original spelling, e.g. `1.0`. Numbers passed through SQL use SQLite formatting, e.g. `1.5e-07` and `1.0e+21` |
| Key order | `json_set` replaces existing keys in place and appends new keys. Removing and then setting a key moves it to the end |
| Missing parents | `json_set` creates missing object parents. A scalar parent leaves the document unchanged. Setting `[0]` on an empty array appends an element |
| `json_patch` | RFC 7396 merge. Null-valued patch keys delete target keys. Nulls inside subobjects absent from the original target are also removed. Untouched nulls in the target remain |
| `json_group_object` | Rows with SQL NULL keys produce no member. Duplicate keys appear repeatedly as supplied |
| Aggregating zero rows | `json_group_array` returns `[]` and `json_group_object` returns `{}` |
| Malformed JSON | Throws `malformed JSON` and rolls back the entire migration. Only steps explicitly marked as skipping malformed JSON check `json_valid` first |

Whether JSON returned by a scalar subquery retains its JSON subtype depends on the SQLite version. The reference implementation wraps rebuilt arrays and objects in `json()` to prevent 3.54.1 from writing them as quoted strings. Go should also convert explicitly without relying on subtype propagation.

`LIKE` is case-insensitive for ASCII. `GLOB` and `=` are case-sensitive. `trim(x)` strips only U+0020. `length` and `substr` count Unicode code points.

## Notation

Table definitions list `column type` pairs in `cid` order.

| Notation | Meaning |
|---|---|
| `T` `I` `R` `B` | TEXT, INTEGER, REAL, BLOB |
| `!` | NOT NULL |
| `=v` | DEFAULT with v written verbatim, including quotes for strings |
| `PK` | Column-level PRIMARY KEY. `T PK` without `!` allows NULL, consistent with SQLite |
| `∈{a,b}` | CHECK for set membership. NULL yields NULL and passes CHECK. NOT NULL rejects it separately |
| `nonempty` | CHECK `length(column) > 0` |
| `U` | UNIQUE index |

- `now` means `strftime('%Y-%m-%dT%H:%M:%fZ','now')`, i.e. ISO 8601 UTC with milliseconds.
- `hex(n)` means lowercase hexadecimal text of length 2n encoding n random bytes.
- “Rebuild X” means create a new table, copy all rows column by column, drop the old table, rename the new one to X, then recreate the listed indexes. Copy columns unchanged unless a transformation is specified.
- “Model array” means `config_json.models`. Element-wise rewrites preserve order and the contents of untouched elements.

## Vectors

Location: `internal/gateway/repo/testdata/migrations/`. The generator first runs the reference `applyMigrations` level by level, saving database copies, then starts each scenario from a copy.

Cell encoding: NULL as `null`, INTEGER as a JSON number (`{"$bigint"}` outside the safe integer range), REAL as `{"$real":"<shortest JavaScript representation>"}`, BLOB as `{"$bytes"}`, TEXT as a JSON string. The following markers appear only in expected values:

| Marker | Comparison |
|---|---|
| `{"$now":true}` | Text in `now` format representing a time during migration |
| `{"$match":"re"}` | The regex must match the entire TEXT. With `$bind`, identical names within a scenario must bind to identical values and different names to distinct values |
| `{"$range":[a,b]}` | INTEGER in the inclusive range |

Two seed steps are available. `{"insert":table,"rows":[row]}` inserts the supplied columns row by row. `{"sql":text,"params":[...]}` executes one statement. Bind integers as INTEGER.

### schema.json

`definitions` stores deduplicated table definitions keyed by 12-character hashes. `levels[i].tables` maps each table present at that level (including `_migrations`, excluding `sqlite_%`) to its definition. Definition fields:

| Field | Contents |
|---|---|
| `withoutRowid`, `strict`, `autoincrement` | Booleans |
| `columns` | Each entry is `[cid,name,type,notnull,dflt_value,pk,hidden]` from `table_xinfo` |
| `collations` | Columns with nondefault collations |
| `foreignKeys` | Each entry is `[id,seq,table,from,to,on_update,on_delete,match]` |
| `indexes` | Sorted by name, including autoindexes. Each `columns` entry is `[seqno,cid,name,desc,coll,key]` from `index_xinfo`. `cid=-2` denotes an expression and `cid=-1` a rowid. `expressions` supplies `[seqno,text]` and `where` supplies the partial predicate |
| `triggers` | Sorted by name, including `timing`, `event`, the `of` list, and whether WHEN is present (`conditional`). `triggers.json` verifies behavior |

CHECK is omitted here, so a migration changing only CHECK may leave the hash unchanged. `constraints.json` verifies these constraints. `expressions` and `where` contain whitespace-normalized text. Comparisons ignore case and whitespace.

### unusual.json and unusual_types.json

These inputs are valid stored values that the gateway itself would never write. Results come from actual reference runs. Each entry contains `name`, `from`, `to`, `seed`, `query`, and either `rows` (all rows from `query` in order) or `error` (exact SQLite error text, including temporary table names).

### data/

`data/<migration without .sql>.json` is an array of scenarios. `data/upgrade.json` covers upgrades across multiple levels to the latest level. Each entry contains:

- `from`, the last file applied when seeding, `seed`, the seed steps, and `to`, the file to upgrade through afterward.
- On success, `tables` lists the full contents of every nonempty table after upgrade, excluding `_migrations` and `sqlite_%`. Unlisted tables must be empty.
- On failure, `error` is `{code,message}`, where code is the SQLite extended result code. Database contents must match the pre-upgrade state and the ledger must remain at `from`. CHECK failures use the normalized message `CHECK constraint failed` and compare only the code. Actual messages include the constraint source verbatim, including line breaks and indentation. CHECK expression spelling is therefore part of the contract, specified by `check_texts.json`.

Rows are ordered by rowid (primary key for WITHOUT ROWID tables). Compare data vectors as sets. A separate case covers usage group insertion order in `0106`.

### constraints.json

Each entry covers a table definition with CHECK, collation, or foreign keys. At `level` run `setup`, then for each `cases` entry `[column overrides, code]`, insert the row formed by merging `base` with the overrides and undo that insertion. Code 0 means acceptance. Other values are extended result codes (275 CHECK, 787 FOREIGN KEY, 1299 NOT NULL, 1555 PRIMARY KEY, 2067 UNIQUE, 20 datatype mismatch, 1811 trigger ABORT, 1 malformed JSON in a trigger or CHECK). `through` is the last level where the definition applies.

### check_texts.json

Each entry uses `level`, `table`, `setup`, and `base` as in `constraints.json`. Each `cases` entry is `[column overrides, CHECK source text]`. The insert fails with `CHECK constraint failed: <source text>`. Compare verbatim.

### triggers.json

Each entry starts at `level` and executes `steps` in order. Roll back each failed step individually and continue. `expect.changes` counts directly modified rows, `expect.error` gives the error, and `expect.after` lists the full contents of tables in `dump` that changed since the previous step. Omitted `after` means none changed. `RAISE(ABORT)` uses code 1811 and an exact message match.

### runner.json

Each entry specifies directory contents `files` (`{"$directory":true}` denotes a subdirectory), `before` to execute before running, optional `filesBeforeSecondRun` to write before the second run, and `error`, `ledger` (in insertion order), `objects`, and `tables` after each run.
