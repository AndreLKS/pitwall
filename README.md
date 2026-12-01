# PitWall — Real-Time Motorsport Telemetry Platform

A low-latency motorsport telemetry platform (60Hz–100Hz) built around real trackside engineering principles: zero-allocation 64-byte binary UDP ingestion, **NATS JetStream** messaging, **Hot/Cold Path** separation, **distance-indexed** lap comparison (5-meter buckets), millisecond-accurate **Live Delta Time**, batched time-series persistence in **QuestDB**, and a 20Hz **Pit Wall UI**.

![PitWall Live Telemetry Demo — 2023 Interlagos Qualifying (20 Cars @ 20Hz)](docs/pitwall-demo.gif)

<sub>Full-resolution static capture also available at <a href="docs/pitwall-dashboard.png"><code>docs/pitwall-dashboard.png</code></a>.</sub>

---

## Architecture

```mermaid
flowchart LR
    SRC["Simulator / UDP Replayer<br/>(20 cars · 60Hz–100Hz)"]
    ING["UDP Ingestor (Go)<br/>sync.Pool · Zero-Alloc · Non-Blocking"]
    NATS["NATS JetStream<br/>telemetry.&lt;session&gt;.&lt;car_id&gt;"]
    ENG["Track Engine (Go · Hot Path)<br/>Laps · 5m Buckets · Live Delta · 20Hz"]
    UI["Pit Wall UI<br/>React + Canvas 2D + ECharts<br/>(:5173 via Nginx /ws)"]
    COLD["Cold Writer (Go · Cold Path)<br/>Durable Pull · Batch ILP HTTP"]
    QDB["QuestDB (WAL)<br/>race_telemetry (100% Raw)"]
    OBS["Prometheus (:9090)<br/>Grafana (:3000)"]

    SRC -- "UDP 64B Little-Endian" --> ING
    ING -- "PublishAsync" --> NATS
    NATS -- "Core Sub (sub-ms)" --> ENG
    ENG -- "WebSocket ~20Hz" --> UI
    NATS -- "Durable Pull (AckExplicit)" --> COLD
    COLD -- "Batch 1000 rows / 250ms" --> QDB
    ING -. "/metrics :9101" .-> OBS
    ENG -. "/metrics :9102" .-> OBS
    COLD -. "/metrics :9103" .-> OBS
    QDB -. "/metrics :9003" .-> OBS
```

### Key Engineering Concepts

- **Hot Path vs. Cold Path Separation:** `track-engine` subscribes directly on NATS for sub-millisecond delivery and downsamples 60Hz–100Hz streams to **20Hz** over WebSockets for fluid browser rendering. In parallel, `cold-writer` runs a durable JetStream pull consumer (`AckExplicitPolicy`) that batch-inserts **100% of raw telemetry** into **QuestDB** (`race_telemetry` WAL table) via HTTP ILP `/write`—acknowledging messages only after commit confirmation so zero rows are lost even across writer restarts.
- **Distance-Indexed Telemetry (5m Buckets):** Both session-best and per-car **Reference Laps** are stored in memory in **5-meter distance buckets**. For every incoming sample at track distance $D$, the engine linearly interpolates $T_{\text{ref}}(D)$ and computes $\Delta(D) = T_{\text{current}}(D) - T_{\text{ref}}(D)$ in milliseconds, powering distance-aligned Speed, Throttle, and Brake overlay charts.
- **Zero-Allocation Critical Path:** The UDP ingestor reuses datagram buffers via `sync.Pool`, encodes/decodes the 64-byte Little-Endian contract without reflection or heap allocations, and formats hierarchical NATS subjects (`telemetry.<session_id>.<car_id>`) with zero allocations.

---

## UDP Binary Packet Contract (64 Bytes · 1 CPU Cache Line)

Fixed **Little-Endian** wire layout with natural memory alignment (`unsafe.Sizeof(TelemetryPacket{}) == 64`, zero implicit compiler padding). Ingestion is extensible via the `protocol.Decoder` interface for direct simulator adapters (*Assetto Corsa Competizione*, *Automobilista 2*):

| Offset | Size | Field | Type | Description |
| :---: | :---: | :--- | :---: | :--- |
| `0..7` | 8 B | `SessionTimestampMs` | `uint64` | Session timestamp in milliseconds |
| `8..9` | 2 B | `CarID` | `uint16` | Car number / identifier |
| `10..11` | 2 B | `LapNumber` | `uint16` | Current lap number |
| `12..15` | 4 B | `LapDistanceMeters` | `float32` | Distance covered in current lap (m) |
| `16..19` | 4 B | `SpeedKmh` | `float32` | Vehicle speed (km/h) |
| `20..21` | 2 B | `RPM` | `uint16` | Engine RPM |
| `22` | 1 B | `Gear` | `int8` | Gear (`-1` = R, `0` = N, `1..8`) |
| `23` | 1 B | `Throttle` | `uint8` | Throttle percentage (`0..100`) |
| `24` | 1 B | `Brake` | `uint8` | Brake percentage (`0..100`) |
| `25` | 1 B | `Flags` | `uint8` | Source ID (bits `0..3`), `InPitLane` (bit 4), `DRS` (bit 5) |
| `26..27` | 2 B | `Reserved` | `[2]byte` | Protocol version & natural 4-byte alignment |
| `28..31` | 4 B | `SteeringAngle` | `float32` | Steering wheel angle (rad) |
| `32..47` | 16 B | `TireTempFL/FR/RL/RR` | `4 × float32` | Four-corner tire temperatures (°C) |
| `48..55` | 8 B | `PosX`, `PosY` | `2 × float32` | 2D track world coordinates (m) |
| `56..63` | 8 B | `Padding` | `[8]byte` | Reserved for future expansion |

---

## Benchmarks

### 1. Protocol Microbenchmarks (`internal/protocol`)
Measured on `Intel Core i5-9400F @ 2.90GHz` (`go test -bench=. -benchmem ./internal/protocol/...`):

| Benchmark | Time / Op | Bytes / Op | Allocs / Op |
| :--- | :---: | :---: | :---: |
| `BenchmarkEncode` (64B) | **6.54 ns/op** | **0 B/op** | **0 allocs/op** |
| `BenchmarkDecode` (64B) | **6.23 ns/op** | **0 B/op** | **0 allocs/op** |

### 2. End-to-End Hot Path Load Test (`cmd/pitwall-bench`)
Sustained load of **20 cars × 100Hz = 2,000.6 pkt/s** for **30 seconds** (**60,000 packets**), measuring single-clock wall latency end-to-end from `UDP Write` through `udp-ingestor`, **NATS JetStream**, `track-engine`, and **Nginx `/ws`** to the WebSocket client:

| Metric | Measured Result | Target | Status |
| :--- | :---: | :---: | :---: |
| **Sustained Throughput** | **2,000.6 pkt/s** (60,000 pkts / 29.99s) | ≥ 2,000 pkt/s | PASS |
| **UDP / Ingestor Drop Rate** | **0.0000%** (60,000 / 60,000) | < 0.1% | PASS |
| **Cold Path Parity (QuestDB)** | **60,000 / 60,000 (100%)** | 100% raw persistence | PASS |
| **Hot Path Latency — Min / Avg** | **0.42 ms / 9.69 ms** | — | — |
| **Hot Path Latency — p50 / p95** | **10.11 ms / 10.88 ms** | — | — |
| **Hot Path Latency — p99** | **11.29 ms** (11,220 samples @ 20.0 Hz) | **< 50.00 ms** | **PASS (4.4× better)** |
| **Hot Path Latency — Max** | **14.67 ms** | — | — |
| **Post-Load Memory (Go services)** | Ingestor `9.9 MiB` · Engine `9.8 MiB` · Cold `10.9 MiB` | No memory leak | PASS |

### 3. Real Session Validation (2023 São Paulo GP — Interlagos Qualifying)
- **Dataset:** 20 F1 cars, 2 complete timed laps each (**170,909 packets** at 60Hz, peak speed **338.9 km/h**).
- **QuestDB (`race_telemetry`):** **170,909 / 170,909 rows persisted (100%)** across 171 ILP batches (~6.2 ms/batch, ~162,000 rows/s), `0` errors.
- **Track Engine:** **1.85 µs** average processing time per packet, 20 lap completions detected, Reference Lap recorded for **Lando Norris `#4` (`1:10.623`, 849 5m buckets, 425 2D track outline points)**.

---

## Quickstart

### Prerequisites
- **Docker** & **Docker Compose** (runs the entire stack including the Python telemetry fetcher, NATS, QuestDB, Go services, React/Nginx UI, Prometheus, and Grafana)
- **Go 1.24+** (optional, for running `udp-replayer` or unit tests directly on the host)

### 1. Start the Full Stack (Single Command)

```bash
docker compose -f deploy/docker-compose.yml up -d --build
# or: make up
```

| Service | Local URL | Purpose |
| :--- | :--- | :--- |
| **Pit Wall UI** | http://localhost:5173 | Live dashboard (2D Track Map, Live Delta, Tires, ECharts) |
| **Grafana** | http://localhost:3000 | Pre-provisioned engineering dashboards (`admin` / `pitwall`) |
| **QuestDB Console** | http://localhost:9000 | SQL queries on `race_telemetry` |
| **Prometheus** | http://localhost:9090 | Live metrics scrape (`:9101`, `:9102`, `:9103`, `:9003`) |
| **Track Engine API** | http://localhost:8080/api/state | Session snapshot JSON, Reference Lap & WebSocket `/ws` |
| **NATS Monitoring** | http://localhost:8222/jsz?streams=true | JetStream `TELEMETRY` stream inspection |

### 2. Fetch a Real F1 Session (Interlagos or Any 2023+ GP)

The `fastf1-fetcher` container runs in `--source auto` mode: it uses **FastF1** when `F1_USERNAME` and `F1_PASSWORD` (F1 TV account) are set, or automatically falls back to **OpenF1** (official F1 historical telemetry with no authentication required) with local caching in `.fastf1-cache/`:

```bash
docker compose -f deploy/docker-compose.yml --profile tools run --rm --build --no-deps fastf1-fetcher \
  --year 2023 --gp "Sao Paulo" --session Q --hz 60 --max-cars 20 --max-laps 2 \
  --output /data/interlagos_2023_q_60hz.csv
```

*(Also supports `.parquet` output by changing the `--output` extension.)*

### 3. Stream Live Telemetry (20 Cars @ 60Hz)

Open http://localhost:5173 in your browser and start the UDP replayer:

```bash
go run ./cmd/udp-replayer --file data/interlagos_2023_q_60hz.csv --target 127.0.0.1:20777 --cars 20 --loop
```

Useful flags: `--speed 2.0` (2× playback speed), `--rate 2000` (fixed aggregate pkt/s), `--duration 30s`.

### 4. Run Tests & End-to-End Load Benchmark

```bash
# Unit tests across protocol, track-engine, ingestor, replayer, and cold-writer
go test -v ./internal/... ./cmd/...

# Zero-alloc binary protocol benchmarks
go test -bench=. -benchmem ./internal/protocol/...

# Official 30s end-to-end load test (20 cars × 100Hz = 2,000 pkt/s inside Docker network)
docker compose -f deploy/docker-compose.yml --profile tools run --rm --build pitwall-bench
```

---

## Repository Structure

```text
PitWall/
├── cmd/
│   ├── udp-replayer/        # Reads .csv/.parquet (FastF1/OpenF1) and streams 60Hz–100Hz UDP packets
│   ├── udp-ingestor/        # Non-blocking UDP collector (sync.Pool) -> NATS JetStream + Prometheus
│   ├── track-engine/        # In-memory track engine, 20Hz downsampling, WebSocket Hub & REST API
│   ├── cold-writer/         # Durable JetStream pull consumer -> QuestDB HTTP ILP batch writer
│   └── pitwall-bench/       # End-to-end Hot Path load & latency benchmark (UDP -> WebSocket)
├── internal/
│   ├── protocol/            # 64-byte zero-alloc binary contract + extensible Decoder (ACC/AMS2)
│   └── engine/              # Lap/sector detection, 5m-bucket Reference Lap & Live Delta Time
├── scripts/
│   ├── fetch_f1_session.py  # Real F1 telemetry exporter (FastF1/OpenF1) resampled to 60Hz–100Hz
│   └── Dockerfile.fastf1    # Isolated Python container for session downloads
├── web/                     # Pit Wall UI (React + TypeScript + Canvas 2D + ECharts + Nginx)
├── deploy/
│   ├── docker-compose.yml   # Full stack (NATS, QuestDB, Go services, UI, Prometheus, Grafana)
│   ├── Dockerfile.service   # Shared multi-stage Dockerfile for all Go services
│   ├── prometheus/          # Scrape configuration for all 4 targets
│   └── grafana/             # Auto-provisioned Prometheus datasource & pipeline dashboard
├── docs/
│   ├── pitwall-demo.gif     # 12s live capture (20 cars on Interlagos @ 20Hz)
│   └── pitwall-dashboard.png
└── Makefile
```
