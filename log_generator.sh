rm -f /tmp/stress.log
i=0
while true; do
  i=$((i + 1))
  ts_iso=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
  ts_plain=$(date +"%Y-%m-%d %H:%M:%S")

  printf '{"time":"%s","level":"info","msg":"healthcheck ok","req_id":%d,"status":200}\n' "$ts_iso" "$i" >> /tmp/stress.log
  printf '{"time":"%s","level":"error","msg":"redis timeout","host":"10.0.0.5","req_id":%d}\n' "$ts_iso" "$i" >> /tmp/stress.log
  printf '    at internal/cache/redis.go:88\n' >> /tmp/stress.log
  printf '[%s] [WARN] - high latency on 10.0.0.5 (req=%d)\n' "$ts_plain" "$i" >> /tmp/stress.log
  printf '[%s] [DEBUG] - sql query executed in 12ms (req=%d)\n' "$ts_plain" "$i" >> /tmp/stress.log

  if [ $((i % 5)) -eq 0 ]; then
    printf '{"time":"%s","level":"fatal","msg":"payload overflow detected during serialization of upstream response body with extremely long diagnostic context that exceeds standard terminal width and checks whether viewport line wrapping pushes the status bar off screen or breaks layout alignment","req_id":%d,"node":"eu-west-1"}\n' "$ts_iso" "$i" >> /tmp/stress.log
  fi

  sleep 0.3
done
