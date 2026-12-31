#!/usr/bin/env bash
set -euo pipefail

DATA="/tmp/zlog_bench_200k.log"
NUM_LINES="${1:-200000}"

echo "==> Building release binary /tmp/zlog..."
go build -o /tmp/zlog .

echo "==> Generating $NUM_LINES mixed log lines at $DATA..."
python3 - "$DATA" "$NUM_LINES" <<'PY'
import sys
out, n = sys.argv[1], int(sys.argv[2])
templates = [
    '{"time":"2026-12-31T12:00:00Z","level":"info","msg":"request completed","req_id":%d,"trace_id":"550e8400-e29b-41d4-a716-446655440000","status":200}\n',
    '{"time":"2026-12-31T12:00:01Z","level":"warn","msg":"auth retry","req_id":%d,"client_ip":"192.168.10.15","email":"admin@example.org"}\n',
    '{"time":"2026-12-31T12:00:02Z","level":"error","msg":"redis timeout","req_id":%d,"host":"10.0.0.5"}\n',
    'ts=2026-12-31T12:00:03Z level=debug component=sync msg="heartbeat ok" req_id=%d peer=10.0.0.5\n',
    '10.24.0.1 - - [31/Dec/2026:12:00:04 +0200] "POST /api/v1/login HTTP/1.1" 401 182 "-" "curl/8.7.1" # %d\n',
]
with open(out, "w", buffering=1024*1024) as f:
    for i in range(n):
        f.write(templates[i % len(templates)] % i)
PY

ls -lh "$DATA"

run_bench() {
  local label="$1"
  shift
  printf "\n--- %s ---\n" "$label"
  /usr/bin/time -f "Elapsed: %es | User: %Us | Sys: %Ss | Max RSS: %M KB" "$@" > /dev/null
}

# 1. zlog plain filter (ERROR+ + regex)
run_bench "zlog -p -l error -s timeout (parse + filter)" /tmp/zlog -f "$DATA" -p -l error -s timeout

# 2. zlog plain + full 8-layer redaction
run_bench "zlog -p --redact -l error (redact + parse + filter)" /tmp/zlog -f "$DATA" -p --redact -l error

# 3. grep baseline (unparsed raw text search)
run_bench "grep -E (raw unparsed baseline)" grep -E "timeout" "$DATA"

# 4. ripgrep (if installed)
if command -v rg >/dev/null 2>&1; then
  run_bench "rg (raw unparsed baseline)" rg "timeout" "$DATA"
fi

# 5. jq (JSON-only filter — only on JSON lines; runs with -R try fromjson for mixed input)
if command -v jq >/dev/null 2>&1; then
  run_bench "jq (mixed input via fromjson?)" jq -Rr 'fromjson? | select(.level=="error") | .msg' "$DATA"
fi

# 6. lnav headless non-interactive filter (if installed)
if command -v lnav >/dev/null 2>&1; then
  run_bench "lnav -n (headless parse + filter)" lnav -n -c ":filter-in timeout" "$DATA"
fi
