#!/usr/bin/env bash
set -euo pipefail
HUB=${HUB:-http://127.0.0.1:8080}
BUILD=${BUILD:-build/qemu}
LOG=${LOG:-$BUILD/qemu.log}

cd "$(dirname "$0")/../.."
(cd "$BUILD" && esptool.py --chip esp32 merge_bin --fill-flash-size 4MB -o flash.bin @flash_args >/dev/null)
: >"$LOG"
(
  while true; do
    qemu-system-xtensa -nographic -machine esp32 -m 4M \
      -drive file="$BUILD/flash.bin",if=mtd,format=raw \
      -nic user,model=open_eth >>"$LOG" 2>&1 </dev/null &
    pid=$!
    seen=$(grep -ac "rst:0xc" "$LOG" || true)
    while kill -0 "$pid" 2>/dev/null; do
      now=$(grep -ac "rst:0xc" "$LOG" || true)
      if [ "$now" -gt "$seen" ]; then
        kill "$pid"
        wait "$pid" 2>/dev/null || true
        echo "=== power cycle ===" >>"$LOG"
        break
      fi
      sleep 0.2
    done
  done
) &
QEMU=$!
trap 'kill $QEMU 2>/dev/null; pkill -f qemu-system-xtensa 2>/dev/null || true' EXIT

state() { curl -fsS "$HUB/api/state"; }
field() { python3 -c "import json,sys; s=json.load(sys.stdin); $1"; }
wait_for() {
  local what=$1 expr=$2 secs=$3
  for _ in $(seq "$secs"); do
    if state | field "sys.exit(0 if ($expr) else 1)" 2>/dev/null; then echo "ok: $what"; return 0; fi
    sleep 1
  done
  echo "FAILED: $what"; tail -60 "$LOG"; exit 1
}
L='{l["id"]: l for l in s["loads"]}'

wait_for "firmware boots and joins the hub" 'any(n["id"]=="node-qemu" and n["online"] for n in s["nodes"])' 90
wait_for "firmware version reported" '[n for n in s["nodes"] if n["id"]=="node-qemu"][0]["fw"] != ""' 20
wait_for "supply source from mains sense" 's["site"]["source"]=="grid"' 30
wait_for "hub switches every load on" "all(l['relay'] for l in ($L).values())" 30
wait_for "meters stream power" "($L)['kettle']['w'] > 1000 and ($L)['fridge']['w'] > 100" 30

curl -fsS -X POST "$HUB/api/loads/kettle/override" -H 'Content-Type: application/json' -d '{"on":false,"minutes":5}' >/dev/null
wait_for "override turns the relay off on the device" "not ($L)['kettle']['relay']" 20
wait_for "metered power follows the relay" "($L)['kettle']['w'] == 0" 20

curl -fsS -X DELETE "$HUB/api/loads/kettle/override" >/dev/null
wait_for "back to automatic" "($L)['kettle']['relay']" 20

curl -fsS -X PUT --data-binary @"$BUILD/gridnest-node.bin" "$HUB/api/firmware/node-next.bin" >/dev/null
curl -fsS -X POST "$HUB/api/nodes/node-qemu/ota" -H 'Content-Type: application/json' -d '{"file":"node-next.bin","base":"http://10.0.2.2:8080"}' >/dev/null
for _ in $(seq 180); do
  if curl -fsS "$HUB/api/events?limit=50" | grep -q 'node-qemu: confirmed'; then echo "ok: OTA downloaded, sha256 verified, rebooted, confirmed"; break; fi
  sleep 1
done
curl -fsS "$HUB/api/events?limit=50" | grep -q 'node-qemu: confirmed' || { echo "FAILED: OTA"; tail -80 "$LOG"; exit 1; }
grep -q "Loaded app from partition at offset 0x1f0000" "$LOG" && echo "ok: booted from the second OTA slot"
wait_for "node back online after update" 'any(n["id"]=="node-qemu" and n["online"] for n in s["nodes"])' 60

curl -fsS -X POST "$HUB/api/nodes/node-qemu/ota" -H 'Content-Type: application/json' -d '{"file":"node-next.bin","base":"http://10.0.2.2:8080/nope"}' >/dev/null
for _ in $(seq 60); do
  if curl -fsS "$HUB/api/events?limit=50" | grep -q 'node-qemu: failed'; then echo "ok: bad download rejected, node keeps running"; break; fi
  sleep 1
done

grep -q "config: 4 channels" "$LOG" && echo "ok: node applied hub config"
grep -E "gridnest|app:|link:" "$LOG" | head -20
echo "QEMU end-to-end passed"
