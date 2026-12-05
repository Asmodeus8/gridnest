# gridnest

[![ci](https://github.com/Asmodeus8/gridnest/actions/workflows/ci.yml/badge.svg)](https://github.com/Asmodeus8/gridnest/actions/workflows/ci.yml)

Home energy management for houses that switch between grid, inverter and generator several times a day.

A Raspberry Pi runs the hub: an embedded MQTT broker, a load-shedding rules engine, SQLite history and a live dashboard, all in one Go binary. ESP32 nodes, written in C on ESP-IDF, sit in the distribution board. Each node meters its circuits with PZEM-004T modules, switches them through relays or contactors, and senses which supply is live. When the house drops to inverter or generator, the hub turns off the loads that supply can't carry, in priority order, and brings them back once there is headroom again.

![dashboard](docs/dashboard.png)

## What it does

- **Source-aware shedding.** Each supply has its own capacity (say 7 kW grid, 4.2 kW inverter, 3.5 kW generator). Above 90% of the active limit, the hub sheds heavy loads first, then comfort loads, largest first. Essential loads (fridge, freezer, lights, router) are never shed. A shed load only returns after a hold time, and only if it fits under 75% of the limit, so loads don't flap.
- **Battery protection.** On inverter, heavy loads go off below 60% state of charge and comfort loads below 35%. A 5% hysteresis band stops them cycling on and off at the threshold.
- **Generator rules.** Heavy loads can be blocked on generator outright, so a 3.5 kVA set never sees the water heater.
- **Schedules and overrides.** Per-load daily windows (overnight windows work, e.g. 22:00–06:00), plus manual on/off overrides that expire on their own. Overrides beat schedules and battery rules, but not overload protection.
- **History.** Per-load minute averages, energy and naira cost per day, time on each supply source, and an activity log of every shed, restore, source change, trip and OTA.
- **Firmware updates from the hub.** Upload a `.bin` to the hub and push it to a node. The node streams it into the spare OTA slot, checks the SHA-256 against the hub's, reboots, and confirms the new image only after it reconnects. If the new image fails to come up, the bootloader rolls back.

## How it fits together

```mermaid
flowchart LR
  subgraph Pi["Raspberry Pi · gridnest hub (Go)"]
    B[MQTT broker<br/>per-node ACLs] --> H[hub state + rules engine]
    H --> S[(SQLite WAL)]
    H --> A[REST + SSE API]
    A --> W[dashboard]
  end
  N1[ESP32 node-kitchen<br/>PZEM ×3 · relays] <-->|MQTT| B
  N2[ESP32 node-living] <-->|MQTT| B
  N3[ESP32 node-utility<br/>+ grid/gen sense] <-->|MQTT| B
  INV[inverter bridge] -->|gridnest/site/soc| B
```

Topics, per node:

| Topic | Direction | Payload |
|---|---|---|
| `gridnest/<node>/status` | node → hub, retained, LWT | `{"online":true,"fw":"1.0.0","rssi":-61,...}` |
| `gridnest/<node>/ch/<n>/meter` | node → hub, every 5 s | `{"v":229.9,"a":0.655,"w":145.6,"wh":98765,"hz":50.0,"pf":0.92,"trip":false}` |
| `gridnest/<node>/ch/<n>/state` | node → hub, retained | `1` / `0` |
| `gridnest/<node>/ch/<n>/set` | hub → node | `1` / `0` |
| `gridnest/<node>/config` | hub → node, retained | `{"channels":4,"failsafe":[1,0,0,1],"trip_w":[0,0,2200,0]}` |
| `gridnest/<node>/source` | node → hub | `{"grid":true,"gen":false}` |
| `gridnest/<node>/ota` | hub → node | `{"url":"http://...","sha256":"..."}` |
| `gridnest/site/soc` | inverter bridge → hub | `57.5` |

Every node logs in as its own MQTT user and can only publish and subscribe under `gridnest/<its-id>/#`. A compromised socket can't switch the neighbour's circuits or fake the battery level.

## The node firmware

`firmware/node` is an ESP-IDF 6.0 project for the ESP32.

![wiring](docs/node-wiring.svg)

- `components/pzem`: PZEM-004T v3 Modbus-RTU driver. Frame builder, CRC-16, response parser with range checks, plus energy reset and address assignment so four meters can share one UART.
- `components/proto`: JSON encoding and a small allocation-free parser for the hub's messages. No cJSON, no heap.
- `components/guard`: the safety logic that must work without the hub. Per-channel trip limits (two readings over the limit opens the relay, so motor inrush doesn't trip it). The failsafe pattern is applied at boot and after 60 s without the hub. AC opto inputs are debounced into grid/generator presence.
- `main/`: Wi-Fi with backoff, MQTT link with last will, a meter task, the streamed OTA, a task watchdog on every loop, and a serial console (`set wifi_ssid ...`, `show`) for commissioning without reflashing.

The failsafe pattern comes from the hub and is stored in NVS. A node that boots with no hub still keeps the fridge and router on and the AC off.

## Testing without hardware

None of this has been on a real distribution board yet, so the test setup carries the weight:

- **Hub:** Go tests for the rules engine (schedules, overnight windows, hysteresis, overload shed order, restore headroom), the store, the hub state machine, and the broker ACLs over a real MQTT connection. An end-to-end test runs the hub against the embedded broker with a paho client. Writing it caught a real deadlock: the hub published while holding its lock, and the broker delivered back to it on the same goroutine.
- **Firmware, on the host:** the pure-C components compile with gcc under ASan and UBSan and run 21 Unity tests. The PZEM request frames are checked byte for byte against the datasheet examples.
- **Firmware, in QEMU:** the real firmware image is built with OpenCores Ethernet and simulated meters, booted in Espressif's QEMU, and pointed at a real hub container. `test/qemu/run.sh` checks that the node joins, receives its config, reports supply source and streams power. It checks that hub commands switch its relays and that a manual override turns the device's relay off. Then it runs a full OTA (upload, download, hash check, reboot into the second slot, confirm) and a bad download that must be rejected. QEMU doesn't reset the timer peripheral on a software reset, so the script power-cycles the emulator on each reboot, the way a real reset clears it.
- **Simulator:** `cmd/nodesim` plays a Lagos house: grid in 2–8 hour blocks, evening generator runs, a 10 kWh battery, and appliances with realistic duty cycles. It backfills a week of history through the same rules engine and then runs live nodes over MQTT.

All four run in CI.

## Run it

```sh
docker compose --profile demo run --rm backfill
docker compose --profile demo up -d hub sim
```

Open http://localhost:8080.

On a Pi (64-bit Raspberry Pi OS):

```sh
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -C hub -o ../gridnest-linux-arm64 ./cmd/gridnest
scp gridnest-linux-arm64 deploy/pi/* hub/gridnest.example.yaml pi@raspberrypi.local:
sudo ./install.sh gridnest-linux-arm64
```

Tagged releases attach arm64, armv7 and amd64 hub binaries, plus a full-flash image and an OTA image for the node.

Flashing a node:

```sh
cd firmware/node
idf.py set-target esp32 && idf.py build flash monitor
gridnest> set node node-kitchen
gridnest> set wifi_ssid MyHouse
gridnest> set wifi_pass ********
gridnest> set mqtt_uri mqtt://gridnest.local:1883
gridnest> set mqtt_pass ********
gridnest> restart
```

## Layout

```
hub/                 Go hub: cmd/gridnest, cmd/nodesim, internal/{rules,hub,broker,store,api,config,sim}, web/
firmware/node/       ESP-IDF node: components/{pzem,proto,guard}, main/, test/host, test/qemu
deploy/pi/           systemd unit and installer
docs/                screenshots and wiring
```

## More screenshots

| | |
|---|---|
| ![power by load](docs/power-chart.png) | ![load drawer](docs/load-drawer.png) |
| ![mobile](docs/mobile-light.png) | ![full page](docs/dashboard-full.png) |

MIT licensed.
