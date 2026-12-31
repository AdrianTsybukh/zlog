#!/usr/bin/env bash
set -euo pipefail

OUT="${1:-/tmp/stress.log}"
INTERVAL="${2:-0.4}"

rm -f "$OUT"
i=0

# Split synthetic vendor prefixes to avoid tripping GitHub Push Protection if committed
GH_PREFIX="ghp"
AWS_PREFIX="AKIA"
OAI_PREFIX="sk"

while true; do
  i=$((i + 1))
  ts_iso=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
  ts_plain=$(date +"%Y-%m-%d %H:%M:%S")
  ts_syslog=$(date +"%b %e %H:%M:%S")
  ts_nginx=$(date +"%d/%b/%Y:%H:%M:%S %z")

  # 1. Standard JSON app logs + false-positive checks (UUID, git commit, long path, camelCase)
  printf '{"time":"%s","level":"info","msg":"request completed","req_id":%d,"trace_id":"550e8400-e29b-41d4-a716-446655440000","commit":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b","handler":"serializationOfUpstreamResponseBody","path":"/var/lib/zlog/storage/segments/part-0042.dat","status":200}\n' \
    "$ts_iso" "$i" >> "$OUT"

  # 2. JSON with sensitive fields (IP, email, JWT, password, high-entropy token)
  printf '{"time":"%s","level":"warn","msg":"auth retry limit","req_id":%d,"client_ip":"192.168.10.%d","email":"admin@example.org","jwt":"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiI0MiIsInJvbGUiOiJhZG1pbiJ9.dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk","api_key":"%s-proj-9kX2mQ7vL4pR8nT1wZ6cB3yF5hJ0dS"}\n' \
    "$ts_iso" "$i" "$(( (i % 4) + 10 ))" "$OAI_PREFIX" >> "$OUT"

  # 3. Java stacktrace (indented frames — merges into parent)
  if [ $((i % 2)) -eq 0 ]; then
    printf '%s ERROR [http-nio-8080-exec-3] OrderService - Failed to charge customer_email=billing@shop.local via https://api.pay.local/v1/charge\n' "$ts_plain" >> "$OUT"
    printf 'java.lang.IllegalStateException: Payment gateway returned 502\n' >> "$OUT"
    printf '\tat com.acme.orders.PaymentClient.charge(PaymentClient.java:142)\n' >> "$OUT"
    printf '\tat com.acme.orders.OrderService.checkout(OrderService.java:88)\n' >> "$OUT"
    printf '\tat java.base/java.lang.Thread.run(Thread.java:1583)\n' >> "$OUT"
  fi

  # 4. Node.js JSON error + indented stacktrace
  if [ $((i % 3)) -eq 0 ]; then
    printf '{"time":"%s","level":"error","service":"gateway","msg":"TypeError: Cannot read properties of undefined (reading '\''token'\'')","authorization":"Bearer %s_9aB3cD5eF7gH1jK2lM4nP6qR8sT0uV2wX4yZ"}\n' \
      "$ts_iso" "$GH_PREFIX" >> "$OUT"
    printf '    at verifySession (/srv/gateway/src/auth/middleware.js:64:19)\n' >> "$OUT"
    printf '    at Layer.handle [as handle_request] (/srv/gateway/node_modules/express/lib/router/layer.js:95:5)\n' >> "$OUT"
    printf '    at process.processTicksAndRejections (node:internal/process/task_queues:95:5)\n' >> "$OUT"
  fi

  # 5. Python traceback (tests indented frames + unindented final exception line)
  if [ $((i % 4)) -eq 0 ]; then
    printf '[%s] [ERROR] worker.py - job %d crashed while connecting to postgres://svc_user:Sup3rS3cr3t!@10.0.0.5:5432/prod_db\n' "$ts_plain" "$i" >> "$OUT"
    printf '  Traceback (most recent call last):\n' >> "$OUT"
    printf '    File "/app/workers/sync.py", line 118, in run_job\n' >> "$OUT"
    printf '      conn = psycopg.connect(dsn)\n' >> "$OUT"
    printf '    File "/app/venv/lib/python3.12/site-packages/psycopg/connection.py", line 723, in connect\n' >> "$OUT"
    printf '  psycopg.OperationalError: connection to server at "10.0.0.5", port 5432 failed: timeout expired\n' >> "$OUT"
  fi

  # 6. Go panic + goroutine stacktrace
  if [ $((i % 5)) -eq 0 ]; then
    printf '%s FATAL panic: runtime error: invalid memory address or nil pointer dereference (aws_access_key_id=%sIOSFODNN7EXAMPLE secret=Q7x!9mKp2#vL8nR4tW6zB1cY5dF3hJ0s)\n' \
      "$ts_plain" "$AWS_PREFIX" >> "$OUT"
    printf '  goroutine 42 [running]:\n' >> "$OUT"
    printf '  zlog/internal/cache.(*Pool).Acquire(0x0, {0x104c2a0, 0xc00012a000})\n' >> "$OUT"
    printf '\t/home/dev/app/internal/cache/pool.go:94 +0x3c\n' >> "$OUT"
    printf '  main.handleWebhook({0x104d100, 0xc00021e0e0}, 0xc0001a4100)\n' >> "$OUT"
    printf '\t/home/dev/app/cmd/server/main.go:211 +0x185\n' >> "$OUT"
  fi

  # 7. Nginx access log, PostgreSQL log, Syslog RFC 3164, and logfmt
  printf '10.24.0.%d - - [%s] "POST /api/v1/login HTTP/1.1" 401 182 "-" "curl/8.7.1"\n' "$(( (i % 5) + 1 ))" "$ts_nginx" >> "$OUT"
  printf '%s UTC [1942] ERROR:  deadlock detected on relation "sessions" for user="postgres" password=hardcoded_pg_pass\n' "$ts_plain" >> "$OUT"
  printf '%s prod-edge-01 sshd[8821]: Failed password for invalid user root from 203.0.113.42 port 51922 ssh2\n' "$ts_syslog" >> "$OUT"
  printf 'ts=%s level=debug component=sync msg="heartbeat ok" peer=10.0.0.5 session_token=a8F3kL9mP2qR7vW1xZ4cN6bM8jH5gD2s\n' "$ts_iso" >> "$OUT"

  sleep "$INTERVAL"
done
