# Energy Store

Energy Store is a Go-based service designed to manage, process, and store energy data. It provides both GraphQL and REST APIs for data interaction and supports MQTT for real-time energy data ingestion.

Part of the **eegfaktura** suite — an open-source billing and management platform
for Austrian renewable energy communities (*Erneuerbare-Energiegemeinschaften*, EEG).
It ingests interval consumption/production data arriving over the EDA pipeline via
MQTT and serves the aggregations used for billing and visualisation.
(Container image: `energy-store`.)

**Tech stack:** Go · BadgerDB · Gorilla mux (REST) · gqlgen (GraphQL) ·
Eclipse Paho (MQTT) · Viper · Cobra · Keycloak/OIDC (JWT).

## Features

- **Data Management**: Store and retrieve energy readings and related metadata.
- **GraphQL API**: Flexible data querying using GraphQL (powered by `gqlgen`).
- **REST API**: Standard RESTful endpoints for energy data operations.
- **MQTT Integration**: Real-time data streaming and processing via MQTT.
- **Storage**: Uses `badger` DB for efficient data storage.
- **Excel Support**: Import and export energy data using Excel files.
- **Calculations**: Built-in modules for EEG (Renewable Energy Community) calculations and energy allocations.

## Getting Started

### Prerequisites

- Go 1.26 or later
- Access to an MQTT broker (for real-time features)

### Installation

1. Clone the repository.
2. Navigate to the project directory:
   ```bash
   cd at.ourproject/energystore
   ```
3. Download dependencies:
   ```bash
   go mod download
   ```

### Configuration

Configuration is handled via `config.yaml` or environment variables (prefix `ENERGYSTORE_`, `.` becomes `_`). The
`-configPath` flag names the **directory** that holds `config.yaml` (default `.`).

Key settings: `persistence.path` (BadgerDB directory), `mqtt.host` / `mqtt.id` /
`mqtt.qos`, the subscription topic `mqtt.energySubscriptionTopic`
(e.g. `eda/response/+/protocol/cr_msg`), and `services.master-server`. The Keycloak configuration is read from the
file in the environment variable `KEYCLOAK_CONFIG` (default `./keycloak.json`). Exposed port: **8080** (HTTP),
changed with the environment variable `PORT`.

**Dependencies:** an MQTT broker (mosquitto) for data ingestion, Keycloak for JWT
validation, and on-disk BadgerDB storage.

### Operations: CR_MSG delivery

energystore subscribes to the energy data messages (CR_MSG) with QoS 1 in a persistent session (fixed client id
`mqtt.id`, clean session off) and acknowledges a message only after it has been processed. A message that was
still in process when energystore stopped is delivered again by mosquitto when energystore reconnects. This needs:

- mosquitto with `persistence true`, otherwise the session and its queued messages are lost when the **broker**
  restarts;
- mosquitto `max_queued_messages` (default 1000 per client) raised, or `0` for no limit: while energystore is
  offline or slow, mosquitto queues QoS 1 messages for its session only up to this number and **drops further
  ones silently** (no log on the energystore side; the gap shows in the check before billing). With the manual
  ack a large request queues at the broker instead of in energystore, so this has to be raised before that
  release;
- a unique `mqtt.id` per running energystore; two instances with the same id disconnect each other;
- mosquitto sends at most `max_inflight_messages` (default 20) unacknowledged messages at a time, so a large burst
  is delivered more slowly instead of being buffered in energystore. Raise it (proposal 1,000): the messages
  waiting in energystore are what it batches, and with 20 the batches stay at one or two messages. The setting is
  global in mosquitto.conf and applies to every client (energystore connects with MQTT 3.1.1, so it cannot set
  its own limit); for the clients that acknowledge right away raising it changes nothing in practice.

Read the current values of both settings in prod and pilot before changing them (the mosquitto configuration
there is not in git).

Import settings: `import.parallel` (env `ENERGYSTORE_IMPORT_PARALLEL`, default 4) tenants are imported at the same
time, each in batches of at most `import.batchMax` messages (env `ENERGYSTORE_IMPORT_BATCHMAX`, default 50); a
tenant with more messages queues up again behind the other waiting tenants. `import.maxOpen` (env
`ENERGYSTORE_IMPORT_MAXOPEN`, default 32; a value below `import.parallel` is raised to it) bounds the number of tenants with an open importer
(one being closed still counts). Memory is about 90–112 MB per such tenant, more for a tenant with several
communities (one store each) or while reports and exports hold the same stores open; it is not a hard memory
limit. At the limit a lane first closes
the longest unused idle store (about 0.3 s) or waits until a store becomes idle, so many communities delivering
at once are imported more slowly instead of filling the memory. All three are read once at start.

A message that is stored, cannot be stored, cannot be decoded or causes a recovered panic is acknowledged and not
delivered again. A panic in a batch costs only the message that causes it: the batch is then run message by
message, and the other messages are stored and replied. Only stored data gets the `cr_msg_history` reply
(„Energiedaten empfangen“ in the backend). Log
searches (e.g. Dynatrace): `energy data not stored`, `cannot decode record`, `Error decoding`,
`panic while executing message`, and OOMKilled restarts of the pod.

**Crash loop right after start:** a message that kills the process outright (e.g. out of memory) is delivered again
after every restart. To get out of it, stop energystore (scale to 0), then discard its session at the broker by
connecting once with the **same client id** and a clean session, without subscribing, e.g.
`mosquitto_pub -h <host> -p <port> -i <mqtt.id> -t energystore/session-reset -n` with host and port from
`mqtt.host` (mosquitto_pub uses a clean session by default). Then start energystore again. This drops **every**
message queued for energystore, not only the faulty one, and between the reset and the restart there is no
session, so messages published then are not kept either. The loss window runs from the first crash until
energystore is connected again: note both times and request the energy data of that period again (check before
billing).

### Operations: day sums of the energy report

The energy report (`POST /eeg/v2/{ecid}/report`) keeps the summed values of every calendar day in the store of the
community (bucket `daysum`, key `DAY/jjjj/mm/tt`) and reads them instead of the quarter-hour rows. Size for
800 consumers and 330 producers: about 25 kB per day and 9 MB per year uncompressed (8 bytes per value), about 7 MB
per year on disk after Badger's compression (estimate of the concept's prototype). A day without a sum is computed
from its rows by the next report and stored, except while an import, Excel upload or raw-data delete of the
community holds its write lock (the report then does not wait and stores nothing). Days without rows after the
last day with rows of the period are not stored. Every write of rows drops the sums of its days first. Reports
with time windows (ZVT) read the rows. For `POST /eeg/v2/{ecid}/daily` every day sum also keeps per value column the
quarter hours with quality 1–3 and their largest quality (2 bytes per column, about 6 kB more per day).

The dashboard queries `/summary`, `/load-curve-report` (segments of days, weeks or months), `/intra-day-report` and
`/combined-report` read the community values per hour that every day sum also keeps (24 hours by the wall-clock hour
of the row id, about 1.2 kB per day), for periods of at most 12 months; a load curve of quarter hours (one day, or
over 12 months), longer periods, `/billing-check`, the raw values and the Excel exports read the rows.
`/combined-report` reads the hours only if all its parts can (a request without any part reads the rows). A day
sum missing for them is computed and stored as for the report. Their values can differ from the rows in the last
digits (other order of the additions; the difference grows with the sum, relative about 1e-12, e.g. 4e-7 kWh on
1.8 million kWh; the tests allow 1e-6 kWh). The quality of `/summary` (`qoVConsumer`, `qoVProducer`) counts every
metering point; from the rows it left out the last consumer and producer of a row. In `/combined-report` this
holds only when the whole request reads the hours; otherwise its summary keeps the old quality.

- `daysums.enabled` (env `ENERGYSTORE_DAYSUMS_ENABLED`, default `true`): `false` reads and stores no sums (report
  and dashboard queries read the rows); writing rows still drops them.
- `daysums.checkRate` (env `ENERGYSTORE_DAYSUMS_CHECKRATE`, default `0.01`): share of reports that compute one
  stored day again from its rows. A difference is logged as error `day sum differs from its rows` (with tenant,
  ecId and day) and the sum is dropped.
- `daysums.precompute` (env `ENERGYSTORE_DAYSUMS_PRECOMPUTE`, default `true`): when the MQTT import closes the store
  of a community after 15 s without a message (or after 2 s while more than `import.parallel` are idle), it first
  computes the sums of the days its imports dropped, so the first report after a delivery reads them. It waits
  for the write lock of each day; meanwhile new messages of the community wait. One INFO line per community:
  `day sums: precomputed tenant=… ecId=… days=… in … ms`. Nothing is precomputed when a store is closed for
  `import.maxOpen` or on shutdown, after an Excel upload, a raw-data delete or a tool, or with `daysums.enabled`
  off. A failure logs `day sums: precompute failed` (a panic: `panic while precomputing day sums`); the next
  report then computes the missing days.

Delete the sums with energystore stopped, like the other tools:
`estore daysums-drop --tenant <tenant> --dir <persistence.path> --ecId <ecId>` for one community (a directory without
a store, i.e. without a `MANIFEST` file, is refused), `estore daysums-drop --all --dir <persistence.path>` for every
community under the path (directories without a store are skipped and named in the output). `--all` handles every
store it can and exits with 1 if one of them failed. One community is needed after its rows were changed past
energystore (a restored backup, a copied store).

**Way back.** Normally switch the sums off (`daysums.enabled: false`), same version, no further step. Going back to
an energystore version without day sums: the older version neither reads nor drops them, so they would be stale
when this version runs again. Therefore:

1. stop energystore: scale the Deployment `eegfaktura-energystore-deployment` to 0;
2. run a one-off pod or Job with the image of **this** version (the older one has no such command), the PVC
   `eegfaktura-energystore-pvc` mounted at `/opt/energy/` like the Deployment, the same user (the image runs as
   uid/gid 1000; `securityContext.fsGroup: 1000` as in the Deployment) and
   `command: ["estore", "daysums-drop", "--all", "--dir", "/opt/energy/rawdata"]`. Read its output: every store
   has a line "Day sums of … deleted" or "Skipped … no store"; an error names the store, and the exit code is 1.
   Fix the reported store and run it again;
3. deploy and start the older version.

### Running the Service

```bash
go run server.go -configPath .
```

The root package holds two `func main` (`server.go`, `estore.go`), so each is built or run by its file name.

The service will be available at `http://localhost:8080`.

### Building

To build the service binary `energystore` and the `estore` CLI tool:

```bash
make build
```

## API Documentation

- **GraphQL**: `POST http://localhost:8080/query` with a bearer token (there is no playground).
- **REST**: Endpoints are defined in the `rest` package.

### Daily values: `POST /eeg/v2/{ecid}/daily`

Per metering point and local (Vienna) day: the value of every column with the number of quarter hours that arrived
and their merged quality, for any range of up to 366 days in one call. Contract between services (platform#289);
caller: eegfaktura-v3, for the **day level only**: it replaces the monthly `/report` calls and the zero-day `/raw`
check of `DailySums.kt` and the day values (`slots`, `qov`) of `energy_quality_daily`. Not the table, its MQTT
listener and recorder: v3's quality screens also need the hour values (`hour_slots`, `hour_qov`) and the quality of
every quarter hour (`qh_qov`), which `/daily` does not give. energystore-v2 has no `/daily`: for a v3 target on v2
the monthly loop stays. Same checks as `/report`: bearer token with the tenant (`tenant` header), a member names only its
own metering points and reads them only for the time they were its own (403 otherwise, 503 when the backend cannot
name them).

**Provisional contract** until eegfaktura-v3 connects: changes are additive only (new fields, never a removed or
renamed one or a changed meaning), and clients ignore fields they do not know.

```json
{"from": "2026-03-29", "to": "2026-03-30",
 "meters": [{"meterId": "AT0030000000000000000000000000001", "from": "2026-03-29", "until": "2026-03-30"},
            {"meterId": "AT0030000000000000000000000000002"}]}
```

- `from`, `to`: local days, both included, at most 366 days; otherwise 400.
- Size limits: a request body over 4 MB, more than 10,000 entries in `meters`, or more than 2,000,000 meter days
  (entries in `meters` × days from `from` to `to`, a bound on the CPU time) is refused with 400. The largest
  community (2,630 metering points) fits over a whole year; split larger requests, e.g. by month.
- `meters[].from`, `until`: the day window of the entry, local days (`yyyy-mm-dd`) as `from`/`to`, both included;
  missing, `""` or `null`: the range (`from`, `to`). Not a date: 400. The window is checked as in `/report`
  (the same day check, below). A metering point may be named more than once with different windows.
  A window of instants `[from, to)` (v3) maps to `from` = the local date of `from` and `until` = the local date of
  `to` minus one **calendar day** (not 24 hours: across a time change that lands on the wrong day).
- The default `until` is the last day of the range: like every `until` day, it is left out when its first row is not
  at 00:00 (known error 261130-mm1, see below). A caller that needs that day asks for one day more; the answer then
  also contains that extra day whenever it has a 00:00 row, so the caller trims the arrays by date.

The answer has one entry per entry of `meters`, **matched by position** (index `i` of the answer is entry `i` of
the request; not by `meterId`, `from` or `until`: a metering point may come twice, and a member's window is cut to
its participation). Each entry has the window used (`from`, `until`, local days), the `direction` of the metering
point (`CONSUMPTION` or `GENERATION` as in the energystore meta data, `null` without energy) and the days in a
compact form: per column three arrays, element `k` belongs to the local day `firstDate` + `k` days.

```json
{"from": "2026-03-29", "to": "2026-03-30",
 "meters": [{"meterId": "AT0030000000000000000000000000001", "from": "2026-03-29", "until": "2026-03-30",
   "direction": "CONSUMPTION", "firstDate": "2026-03-29",
   "columns": {"consumption": {"value": [12.345678, 10.5], "quarterHours": [92, 96], "qov": [1, 1]},
               "allocation":  {"value": [3.2, 0], "quarterHours": [92, 96], "qov": [2, 1]},
               "utilization": {"value": [2.9, 0], "quarterHours": [76, 96], "qov": [1, 1]}}},
   {"meterId": "AT0030000000000000000000000000002", "from": "2026-03-29", "until": "2026-03-30",
   "direction": "GENERATION", "firstDate": "2026-03-29",
   "columns": {"production": {"value": [40.5, 38], "quarterHours": [92, 96], "qov": [1, 1]},
               "allocation": {"value": [11.25, 9], "quarterHours": [92, 96], "qov": [3, 1]}}},
   {"meterId": "AT0030000000000000000000000000003", "from": "2026-03-29", "until": "2026-03-30",
   "direction": null, "firstDate": null, "columns": {}}]}
```

- Columns as the intermediate values of `/report`: a consumer has `consumption` (v3 `CONSUMED`), `allocation`
  (`SHARED`) and `utilization` (`COVERED`), a producer `production` (`PRODUCED`) and `allocation` (`SURPLUS`).
  All arrays of a meter have the same length.
- The days are the days `/report` with `YM` counts in the window: consecutive from `firstDate`, from the first day
  of the window (or `from`) on; the `until` day only with its 00:00 row (or on the 1st of a month), as in `/report`
  (known error energystore 261130-mm1; a fix changes both endpoints together). A day without rows is listed with
  0. Without such days `firstDate` is `null` and the arrays are empty (`[]`); a metering point or community without
  energy (no meta record, direction unknown) has `"direction": null` and `"columns": {}`. The endpoint checks that
  the days are consecutive and answers 500 rather than shifted values.
- `value` (kWh) is the value `/report` with `YM` gives for the day, bit for bit.
- `quarterHours`: the quarter hours of the column with quality 1, 2 or 3 in the rows: at most 92 on the spring
  change day, 96 on other days. **On the autumn change day the caller must expect 96, not 100:** v1 stores the
  doubled hour as one row (the second value added, the first quality kept). A caller counting 100 there (v3's
  `expectedSlots`/`complete()`) would mark every metering point incomplete on that day.
- A value with an unknown method (quality 0) counts as **not arrived** here; v3's own reader counts it as present
  with qov 0. Its energy is still in `value`, so a day can have `value` ≠ 0 and `quarterHours` 0 (e.g. older rows
  without quality). A client keeps a day when `quarterHours` > 0 **or** `value` ≠ 0, and judges completeness by
  `quarterHours` only.
- `qov`: v3's `mergeQov` over the quarter hours that arrived: 1 (measured) unless one is 2 (replaced) or 3
  (estimated), then the largest. `qov` 1 with `quarterHours` 0 means nothing arrived: judge completeness by
  `quarterHours`, never by `qov`.
- From the day sums (`daysums.enabled`), with the switch off computed from the rows; same answer. After the deploy
  of format 3 every stored sum is computed once more, so the first calls per community take as long as today.
- **Streamed:** every check (body, sizes, dates, meter ids, tenant and member rules) runs and the day sums are
  loaded before the first byte; then the answer is written meter by meter (gzipped like the other routes when the
  client accepts it). The memory holds the day sums of the requested metering points over the range (read one
  stored entry at a time, only the columns of the requested metering points kept), not the answer. Status 200 and the JSON can no
  longer change after the first byte: an error there (rare: a value that is not a number, a client gone) is logged
  (a client gone at warn) and the connection is dropped, so the client reads a **broken** body (an unexpected end
  of the transfer). An aborted answer is never valid JSON. With gzip the gzip stream itself may still end cleanly
  (the compressor is closed while the handler unwinds): a client must check that the JSON parses, not only that
  gzip did, and treat a read or parse error as a failed call.

## Development

- **Testing**: `make test` (`scripts/dev/test.sh`: every package except the root, with the race detector);
  `make check` runs gofmt and go vet (`scripts/dev/static-check.sh`). `go test ./...` fails on the root package.
  The race detector needs cgo (a C compiler); without one, run `go test $(bash scripts/dev/packages.sh)`.
- **Docker**: `docker build .` (the `Dockerfile` builds both binaries).

## Project Structure

- `calculation/`: Energy and EEG calculation logic.
- `cmd/`: CLI commands.
- `graph/`: GraphQL schema and resolvers.
- `middleware/`: HTTP middlewares for authentication and logging.
- `model/`: Data structures and models.
- `mqttclient/`: MQTT subscriber and dispatcher logic.
- `rest/`: REST API implementation.
- `store/`: Data persistence layer (BadgerDB/ebow).

## License

GNU Affero General Public License v3.0 (AGPL-3.0) — see [`LICENSE`](LICENSE).
