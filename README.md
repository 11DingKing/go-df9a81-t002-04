# evanalysis — European passenger-car EV penetration tool

`evanalysis` is a local, offline scientific-computing tool written in Go. It
ingests heterogeneous monthly/semiannual passenger-car registration and
production datasets from national statistical agencies (France, Germany, Spain,
Italy in the bundled example), cleans them into a single consistent caliber
(vehicle counts and proportions on a common time window), and computes
pure-electric (BEV) penetration, year-over-year growth, market share and
pairwise two-proportion significance tests for a user-selected set of
countries, time window and confidence level.

The tool is deterministic (same input → byte-identical output), resumable from
the last completed stage after an interruption, and never overwrites the
original input data. It has no third-party dependencies (standard library only)
and does not contact any network data source.

## Project layout

| Path | Role |
| --- | --- |
| `cmd/evanalysis` | CLI entry point; orchestrates ingest → clean → stats → report with resume + cancellation |
| `internal/model` | Core domain types, period parsing, deterministic ordering, located errors |
| `internal/config` | JSON configuration: cleaning rules, conversion factors, stats params, validation |
| `internal/ingest` | Multi-format CSV parsing with native column aliases and located row errors |
| `internal/clean` | Dedup, missing-value handling, unit conversion, percent→volume resolution, time alignment, caliber checks |
| `internal/stats` | Penetration, YoY growth, market share, two-proportion z-test (normal CDF/inverse from stdlib) |
| `internal/report` | CSV/JSON comparison tables, SVG bar chart, cleaning-events log, manifest, config snapshot |
| `internal/checkpoint` | Atomic checkpoint state, input hashing, intermediate persistence for resume |
| `examples/data` | Bundled reproducible sample datasets (mixed units and granularities) |
| `config.example.json` | Example configuration |

## Build

```
go build ./...
go build -o evanalysis ./cmd/evanalysis
```

## Usage

```
evanalysis [-config FILE] [-data PATH] [-out DIR] [-resume]
           [-confidence 0.95] [-countries France,Germany]
           [-start 2023-H1] [-end 2024-H2] [-target semiannual|monthly]
```

Run the bundled example (defaults read `examples/data` and write to `out`):

```
go run ./cmd/evanalysis -data examples/data -out out
```

Resume an interrupted run (only unfinished stages are recomputed):

```
go run ./cmd/evanalysis -data examples/data -out out -resume
```

### Inputs

One or more CSV files (or a directory of `*.csv`). Each row must provide
`country, period, freq, metric, powertrain, value, unit` under any of the
native column aliases (`pays/land`, `zeitraum/periode`, `antrieb`, `wert`,
`einheit`, …). `period` is `YYYY-MM` (monthly) or `YYYY-H1`/`YYYY-H2`
(semiannual). `unit` is one of `units`, `thousands`, `k`, `million`,
`percent`. A `percent` value is converted to a vehicle count using the
same-period volume `total`; if none exists the row is a located error.

### Outputs (written to `-out`)

- `penetration.csv` / `tables.json` — BEV penetration per country and period
- `yoy_growth.csv` — year-over-year BEV volume growth
- `market_share.csv` — each country's share of combined BEV volume
- `significance.csv` — pairwise two-proportion z-tests with p-values
- `penetration_chart.svg` — grouped bar chart of BEV penetration
- `cleaning_events.txt` — every non-fatal cleaning decision
- `manifest.json`, `config.json` — run metadata and the exact config used
- `checkpoint.json` plus `.*` intermediate files for resume

### Failure handling

Missing columns, unrecognized units, percent records without an anchor total,
conflicting duplicates and insufficient samples all raise located errors
(source file + row number) and abort the run; nothing is silently skipped.
The failing stage is not marked, so `-resume` retries exactly that stage.

## Testing

```
go test -timeout=120s -count=1 ./...
```

Tests cover the normal path, error paths (bad unit, missing column, percent
without total, conflicting duplicate, insufficient sample), state transitions
and resume, concurrent checkpoint marking, and result determinism/idempotency.
No test depends on a running external service.

## Docker

The Dockerfile uses a pinned `golang:1.26` build stage (no `latest`) and a
distroless runtime that contains only the binary and example data, runs as
non-root, and exposes no port (this is a CLI, not a service). It supports
amd64 and arm64 via `buildx`.

Build for the host architecture:

```
docker build -t evanalysis .
```

Run the bundled example inside the container (results land in
`/workout/out`, owned by the non-root runtime user):

```
docker run --rm evanalysis
# extract the produced artefacts from a named container if needed:
docker create --name eva evanalysis
docker cp eva:/workout/out ./out
docker rm eva
```

Build for both architectures:

```
docker buildx build --platform linux/amd64,linux/arm64 -t evanalysis .
```
