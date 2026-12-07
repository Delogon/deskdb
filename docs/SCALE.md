# Scale test rig

M7 promises numbers: 10 million records on a Raspberry Pi, 100 million on a server. The rig makes tables of that size in minutes, runs a fixed list of operations against a running server through its HTTP API, and writes down how long each takes and how much memory the server holds meanwhile. It is a development tool: nothing of it is in the release binary.

## One command

```sh
scripts/scale/run.sh --shape orders --records 1000000 --profile standard
```

The script

1. builds a development binary (`go build -tags dev`),
2. starts a throw-away PostgreSQL cluster with the settings of the profile (`deskdb config --postgres`) and, for `pi`, in a 256 MB control group,
3. migrates it and generates the table (`deskdb dev seed-large`),
4. starts `deskdb serve` with `DESKDB_PROFILE` set, in a 256 MB control group for `pi`, under a supervisor that starts it again when it is killed (as a container's restart policy does),
5. runs the harness (`deskdb dev scale-run`), which writes `scale-results/<profile>-<shape>-<records>.md` and `.json`,
6. times `pg_dump` and `pg_restore` of the result, serial and with `-j` (`...-dump.md`),
7. stops everything and removes the scratch space.

It needs `go`, the PostgreSQL programs (`initdb`, `pg_ctl`, `psql`, `pg_dump`, `pg_restore`; `--pg-bin DIR`), and free disk of about ten times the size of the table in `--work DIR`. Run it as an ordinary user; as root it starts PostgreSQL as the user `postgres`. `scripts/scale/run.sh --help` lists every option.

### The 10 million baseline

One command per profile, on a quiet machine, and a few hours (the 10 million load itself takes minutes; the backup, snapshot, export and search are what take the time):

```sh
scripts/scale/run.sh --shape all --records 10000000 --profile standard --out scale-results
scripts/scale/run.sh --shape all --records 10000000 --profile pi       --out scale-results
```

Use `--shape orders` or `--shape readings` for the two shapes of the baseline; `--records 100000,1000000,10000000` makes one run for each size. Do not run it on a machine that does other work: the numbers are the point.

### The profiles

| | `standard` | `pi` |
| --- | --- | --- |
| Server | `DESKDB_PROFILE=standard`, no memory limit | `DESKDB_PROFILE=pi`, memory limit 256 MB |
| PostgreSQL | the `standard` settings of [PROFILES.md](PROFILES.md) (`shared_buffers=2GB`, ...), no memory limit | the `pi` settings (`shared_buffers=32MB`, `work_mem=2MB`, `max_connections=20`, 15 minute checkpoints, ...), memory limit 256 MB |

The settings are not copied into the script: it asks `deskdb config --postgres --format=flags` for them and passes the result to `pg_ctl`, so that the rig follows the profile table. The memory limits are the `postgres` and `deskdb` rows of the container table in PROFILES.md (256 MB each for `pi`), applied with a control group (cgroup v1 or v2, which needs root or a delegated group). Where the host does not allow a control group the report says "no hard memory limit": the profile's own settings still apply, but a server that would be killed for memory on a Pi is not killed here, so read its peak memory against 256 MB yourself. A memory-limited server that is killed shows as a failed operation ("the server process was killed ... and restarted"), and the run goes on. A limit set only on the Go heap (`GOMEMLIMIT`) is not used: neither the images nor the compose files set one.

`--pg-url postgres://user:pass@host:port` uses an existing PostgreSQL (a service container, a managed server) instead of starting one; the profile's PostgreSQL settings and memory limit are then not applied to it, and the report says so.

The CPU and disk are those of the host: a Raspberry Pi 5 with an SSD is not a four-core cloud machine. The release check of M7 is one run of this script on a Pi.

On a PostgreSQL older than 18 (local trials only, DeskDB needs 18 or later) the script adds a `uuidv7()` function to `template1`, and a build that refuses the old server needs a local overlay; CI uses PostgreSQL 19.

## What it makes

The generator (`internal/testutil/bigdata`) creates the base, its tables and fields through the normal services (the same calls the API makes), and then fills the tables with `COPY`, which is the only way to get millions of records into PostgreSQL in minutes. It writes the rows of a table and the rows of its links (`deskdb.links`) side by side on several connections. Afterwards it runs `VACUUM ANALYZE`, so that the planner has statistics and the visibility map is set, as in an installation that has run for a while. Everything is a pure function of the seed and the record's index, so the same seed makes the same data (the ids of options, tables and fields are made by the server and differ).

| Shape | Tables | What it is for |
| --- | --- | --- |
| `readings` | Readings (time, device, three numbers, a status) and Devices | The time-series shape. A device reports once a minute; 3 % of the rows arrive up to six hours late, 0.2 % up to three days late. The device is a link, as it is in a table today. |
| `orders` | Orders (text, long text, numbers, selects, a date, a checkbox, a date and time, a link to a customer) and Customers (a tenth as many) | The large standard table. |
| `organisation` | Units: a tree (a one-to-many link, 3 to 8 children each) and a network (a many-to-many link, 3 to 7 per node, half of them to near neighbours) | The graph shape: 100,000 nodes and 500,000 network links at the default size. |
| `articles` | Articles: title, body in English or German (60 to 4,000 words, so some are TOASTed), author, date, word count, topic | The search and embedding shape. |

`--records N` is the size of the main table (Readings, Orders, Units, Articles). The record ids look like those the server makes (version 7 UUIDs, increasing with the index), the created and modified times follow the index.

Speed: the generator is built for 200,000 records per second or better on the main table; the speed it reached is in the manifest (`recordsPerSecond`) and printed at the end. Tables with links (readings, orders) are slower than tables without, because the links table has a trigger and three indexes. Machines that do other work at the same time are slower: on a four-core build machine with five other jobs running, orders reached 240,000 records per second at best and 60,000 to 90,000 in the busiest runs, so measure the speed on a quiet machine.

### Use from a Go test

```go
acc, err := bigdata.Bootstrap(ctx, app, pool, "", "")          // first account and workspace
m, err := bigdata.Seed(ctx, app, acc, bigdata.Options{
    Pool: pool, Shape: bigdata.Orders, Records: 50_000, Seed: 1,
})
h, err := bigdata.NewHarness(m, bigdata.HarnessOptions{URL: server.URL, Origin: origin})
report, err := h.Run(ctx)
```

`internal/testutil/bigdata` tests every shape at 50,000 records in the normal test run: the shape of the data, the determinism, and that the result can be read through the API by the harness.

### The commands

Both exist only in a build made with `-tags dev` (`deskdb dev` is an unknown command in a release build).

```sh
go build -tags dev -o /tmp/deskdb-dev ./cmd/deskdb
deskdb dev seed-large --shape orders --records 1000000 --seed 1 --out manifest.json
deskdb dev scale-run  --manifest manifest.json --url http://127.0.0.1:8080 --pid-file server.pid --md report.md
```

`seed-large` needs a migrated, empty database (`deskdb migrate`), the usual `DESKDB_*` settings, and the application's database URL; with `DESKDB_OWNER_DATABASE_URL` set it also analyses the links table, which the application's role may not. It creates the first account (`scale@example.org`), a base, the tables and an access token, and writes them to the manifest (mode 0600: the manifest holds a token and a password). `scale-run` reads the manifest. `deskdb dev scale-run --help` lists its options (`--only`, `--skip`, `--repeats`, `--limits`, `--restore-bin`, ...).

## What it measures

Every operation runs several times (7 by default; an operation that takes more than three seconds runs once). The report has the median and the 95th percentile (nearest rank), and the resident memory of the server process, sampled every 20 ms: before the operation and the highest value during it. Memory that Go has taken and keeps counts: read the figure as the peak of the process, not as the cost of the operation alone. Time spent waiting for the API's rate limit (`429`) is not counted.

| Operation | What it does |
| --- | --- |
| `list/<order>/first`, `list/<order>/deep` | The first page and a page at the middle of the table (100 records), for the default order and for three sorts. The deep page continues after a cursor made from the data when it was generated, as a client has that scrolled halfway; scrolling there page by page would take thousands of requests. |
| `filter/...` | The first page under each of three filters, one selective, one a few per cent, one of 25 % or a range. |
| `count/...` | The total of the table, and under each filter (`includeCount`). |
| `search/table/...`, `search/base/...` | A text in a few records and a text in many, in the grid's search and in the search of the base. |
| `aggregate/groups`, `aggregate/summary` | Records grouped by a select with one field summed, and the footer summary of a column. |
| `write/insert`, `write/insert batch`, `write/update`, `write/update batch`, `write/delete`, `write/delete batch` | One record and a batch (500 to insert, 100 to update). The harness changes only the records it inserted and deletes them again. |
| `export/csv` | The whole table as CSV, streamed; the report shows the size received. |
| `snapshot/take` | A snapshot of the base, until the run is done; the snapshot is deleted afterwards. |
| `backup/run` | An instance backup through the admin API (unencrypted, so the restore needs no key), until it is done. |
| `restore/run` | `deskdb restore` of that archive into an empty database of the same server; the memory shown is that of the restore process. |

All of it goes through the HTTP API with a personal access token, except the admin operations (the session of the admin) and the restore, which has no API (`deskdb restore` is a command). The pages are what a client gets, with hidden fields and personal data handling as for any other reader.

### The guard

`--limits FILE` (lines of `operation-prefix milliseconds`) makes `scale-run` exit with an error when an operation fails or a median is above its limit. `scripts/scale/nightly-limits.txt` holds generous limits (a few times what the one million records run took on the build machine), so that only a real regression trips them.

### pg_dump and pg_restore with `-j`

`scripts/scale/run.sh` ends each run by dumping the whole database with `pg_dump -Fc` and with `pg_dump -Fd -j N`, and restoring each with `pg_restore -j 1` and `-j N`, and prints the four times (`...-dump.md`). It uses the plain tools, not DeskDB's backup: the archive of `deskdb backup` carries the dump as a script that `pg_restore` loads in one transaction, so `-j` does not apply to it today. The comparison says what a parallel dump and restore would be worth.

## The nightly job

`.github/workflows/scale-nightly.yml` runs `scripts/scale/run.sh --shape "orders readings" --records 1000000 --profile standard --limits scripts/scale/nightly-limits.txt` every night against a PostgreSQL 19 service container, and by hand (`workflow_dispatch`, with the number of records). It is not part of the pull request checks. The numbers go to the job summary and to the artifact `scale-results`.

## Batch ingest throughput

Measured by `DESKDB_INGEST_RIG=1 go test ./internal/integration -run TestIngestRig` (D13). Machine: 4-core Xeon 2.1 GHz, shared, 16 GB, PostgreSQL on the same machine.

| Profile | Target | Measured |
| --- | ---: | ---: |
| `standard` | 20,000 records/s | 31,000 records/s sustained |
| `pi` | 2,000 records/s | not measurable on this machine; D20 measures it on the nightly rig |

The run sent 1,000,000 readings over HTTP in batches of 10,000 with 4 writers, and was held to the profile's ingest bucket (25,000 records/s; bursts reached 75,000 to 140,000 records/s). 146 interactive requests ran at the same time: median 6 ms, worst 74 ms.

## Verification of M7: the bounds

M7 promises numbers (the tracker's "verified sizes"): time-series tables of 100 million records on the `standard` profile and 10 million on `pi`; standard tables of 10 million records on `standard` and 1 million on `pi`. `scripts/scale/verify.sh` checks them. The bounds below were written down **before** the measurements of this item and are not changed by them: a miss is reported as a miss (see [Findings](#findings)), fixed in the code, or answered by a lower number in the guides, never by a quiet change here.

A bound is about the **median** of the operation as a client sees it (HTTP, a personal access token, a page of 100 records), at the size the column names, with the data generated by this rig. A number is only a claim for the machine and size it was measured on; every figure in the results below says both.

### Interactive reads

Within **300 ms** on `standard` and **1.5 s** on `pi`:

| Operation (rig name) | What it is |
| --- | --- |
| first page (`list/default/first`, and for a time series `list/newest/first`) | The first 100 records in the default order. A time series is newest first. |
| time-range list (`ts/range/day`, `ts/range/hour`) | One day and one hour of a time series, by a filter on its time field. |
| one series over a span (`ts/series/week`) | One device over seven days. |
| record by id (`ts/record by id`, `record/by id`) | One record read through the list endpoint's id filter. |
| count in its capped or estimated form (`count/all`, `count/<filter>`, `ts/count/*`) | `countKind` `estimate` or `capped`; an exact count is only expected on small tables. |
| chart from a summary (`chart/year summary`) | The aggregate request behind a chart over a year, answered from a summary table (`source: summary`). |
| search with the full-text index (`search/table/*` after the index is ready) | The grid's search box on a large table. The search of the base: within 3 s, its own limit per table. |
| neighbours of a node (`traverse/neighbours`) | Two levels around one node of the graph shape. A subtree or a path (`traverse/subtree`, `traverse/path`): within 2 s, the statement timeout of the traversal. |
| search by meaning (`meaning/exact`, `meaning/indexed`) | The query vector is a fixed fake one, so the time is the database's. Exact search up to `embeddings.exact_rows` vectors (50,000 on `standard`, 20,000 on `pi`), an HNSW index above. |

Tighter, from the design note of the time-series tables, at **1 million readings on `standard`** (a CI runner): first page newest first 50 ms, one series over seven days 100 ms, a count with a time filter 200 ms, a record by id 10 ms.

Not bounded, only reported: a list sorted by a field that has no managed index (the advisor builds one after it has seen the shape; until then the sort reads the table, as in the baseline), a bucketed aggregate over the raw records (**3 s on `standard` and 10 s on `pi` at 1 million records**: it reads every record of the span once), the first fill of a summary table, and the exact count of a large table.

### Writing

| Operation | Bound |
| --- | --- |
| ingest (`ingest/throughput`) | 20,000 records per second sustained on `standard`, 2,000 on `pi` (D13), batches of 10,000, four writers, held to the profile's ingest rate limit. |
| single insert, update, delete (`write/*`) | Within 300 ms on `standard` and 1.5 s on `pi`; batch operations within twice that. |

### Heavy jobs next to people

While each of an index build (full-text), an embedding backfill, a summary refresh, a retention drop and a conversion to a time series runs, the interactive operations (first page, record by id, count, and on a time series a time-range list) stay within **twice their bound**: 600 ms on `standard`, 3 s on `pi` (`heavy/*` in the report: the medians during the job next to the medians just before it).

### Memory

- Idle: the server's resident memory with these tables present stays within the budget of its profile: **54 MB on `pi`** (the budget of the release, measured as `scripts/check-idle-memory.sh` does) and, as a report, the number on `standard`.
- Flat: the server's resident memory during an export, an ingest run and a conversion grows by at most **100 MB** over its level before the operation, and by about the same at every size. On `pi` the 256 MB control group never kills the server.

### Backup and restore

| Operation | Bound |
| --- | --- |
| snapshot, backup, restore (`snapshot/take`, `backup/run`, `restore/run`) | Linear in the size of the database; at 1 million orders not above 3 times the times of the baseline (snapshot 8.8 s, backup 10.9 s, restore 13.3 s). |
| restore drill (`drill/restore`) | The same order as restore; the PostgreSQL disk needs 2.5 times the database (BACKUP.md). |
| locks | The most locks one `pg_dump` or restore session holds stays below `max_locks_per_transaction` times `max_connections` (the size of PostgreSQL's lock table), and the partition count of a time series times its tables stays well below it. The measured counts are in the results. |
| disk | The free disk needed for a backup (archive) and a restore drill is written down per size. |

### Where the numbers come from

Every number of the results is one run of `scripts/scale/verify.sh` on one machine; the header of each table names the machine, PostgreSQL version, the profile and the size. Runs on a shared machine (several jobs at the same time) are marked as such: a miss that shows only under load average above 3 is written as such and repeated once; a miss that reproduces on a quiet machine is a finding.

## Results

D20 fills this table at the end of M7 from runs of `scripts/scale/run.sh` (median of the operation, `standard` profile unless a column says `pi`). The baseline of the code before M7 is not in the repository.

| Operation | Orders 1 M | Orders 10 M | Orders 10 M, `pi` | Readings 10 M | Readings 10 M, `pi` | Readings 100 M |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| list, first page, default order | | | | | | |
| list, first page, sorted | | | | | | |
| list, page at the middle, sorted | | | | | | |
| filter, first page | | | | | | |
| count of the table | | | | | | |
| count under a filter | | | | | | |
| search for a rare text | | | | | | |
| aggregate (groups) | | | | | | |
| insert one record | | | | | | |
| insert 500 records | | | | | | |
| export, whole table | | | | | | |
| snapshot | | | | | | |
| backup | | | | | | |
| restore | | | | | | |
| server peak memory | | | | | | |
