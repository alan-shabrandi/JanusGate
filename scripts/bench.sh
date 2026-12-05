#!/usr/bin/env bash
# Reproducible JanusGate benchmark (wrk).
#
# Runs two scenarios, each directly against an upstream (baseline) and through
# the gateway. Every row is run RUNS times (default 5) and the MEDIAN is
# reported, so a single stall on the machine does not distort the result.
# The p99 range shows how noisy the environment was.
#
# Prerequisites:
#   - wrk installed (apt install wrk / brew install wrk)
#   - docker compose up -d
#   - go run ./cmd/mockserver &   (upstreams on :8081-:8084)
#   - go run ./cmd/gateway &      (gateway on :8080, route /api/v1/users public,
#                                  rate limit disabled in config.yaml)
#
# Usage:
#   ./scripts/bench.sh
#   RUNS=3 DURATION=5s ./scripts/bench.sh

set -euo pipefail

GATEWAY_URL="${GATEWAY_URL:-http://localhost:8080/api/v1/users}"
BASELINE_URL="${BASELINE_URL:-http://localhost:8081/}"
DURATION="${DURATION:-10s}"
WARMUP="${WARMUP:-3s}"
RUNS="${RUNS:-5}"

command -v wrk >/dev/null 2>&1 || { echo "wrk is not installed." >&2; exit 1; }
curl -fsS "${GATEWAY_URL}" >/dev/null || { echo "Gateway is not reachable at ${GATEWAY_URL}" >&2; exit 1; }
curl -fsS "${BASELINE_URL}" >/dev/null || { echo "Baseline upstream is not reachable at ${BASELINE_URL}" >&2; exit 1; }

echo "== Hardware =="
echo "CPU:   $(lscpu | awk -F': *' '/Model name/ {print $2; exit}')"
echo "Cores: $(nproc) threads"
echo "RAM:   $(free -g | awk '/Mem:/ {print $2}') GB"
echo "OS:    $(. /etc/os-release && echo "$PRETTY_NAME") ($(uname -r))"
echo "Go:    $(go version 2>/dev/null || echo n/a)"
echo "wrk:   $(wrk --version 2>&1 | head -1)"
echo
echo "Each row: ${RUNS} runs of ${DURATION} after a ${WARMUP} warm-up; values are medians."
echo

# Convert a wrk latency value (e.g. 646.00us, 2.06ms, 1.2s) to milliseconds.
to_ms() {
  awk -v v="$1" 'BEGIN {
    if (v ~ /us$/)      { sub(/us$/, "", v); printf "%.3f", v / 1000 }
    else if (v ~ /ms$/) { sub(/ms$/, "", v); printf "%.3f", v }
    else if (v ~ /s$/)  { sub(/s$/,  "", v); printf "%.3f", v * 1000 }
    else                { printf "%.3f", v }
  }'
}

# Median of the numbers on stdin.
median() {
  sort -g | awk 'NF { a[++n] = $1 } END {
    if (n % 2) printf "%.3f", a[(n + 1) / 2];
    else       printf "%.3f", (a[n / 2] + a[n / 2 + 1]) / 2
  }'
}

row() { # label url threads connections
  local label="$1" url="$2" threads="$3" conns="$4"
  local rps_list="" p50_list="" p99_list="" out i

  wrk -t"$threads" -c"$conns" -d"$WARMUP" "$url" >/dev/null

  for ((i = 1; i <= RUNS; i++)); do
    out="$(wrk -t"$threads" -c"$conns" -d"$DURATION" --latency "$url")"
    if grep -q "Non-2xx" <<<"$out"; then
      echo "WARNING: non-2xx responses for ${label}; these numbers are not valid." >&2
    fi
    rps_list+="$(awk '/Requests\/sec/ {print $2}' <<<"$out")"$'\n'
    p50_list+="$(to_ms "$(awk '$1=="50%" {print $2}' <<<"$out")")"$'\n'
    p99_list+="$(to_ms "$(awk '$1=="99%" {print $2}' <<<"$out")")"$'\n'
  done

  local rps p50 p99 lo hi
  rps="$(printf '%s' "$rps_list" | median)"
  p50="$(printf '%s' "$p50_list" | median)"
  p99="$(printf '%s' "$p99_list" | median)"
  lo="$(printf '%s' "$p99_list" | sort -g | awk 'NF { print $1; exit }')"
  hi="$(printf '%s' "$p99_list" | sort -g | awk 'NF { v = $1 } END { print v }')"

  awk -v l="$label" -v t="$threads" -v c="$conns" -v rps="$rps" -v p50="$p50" -v p99="$p99" -v lo="$lo" -v hi="$hi" 'BEGIN {
    printf "| %s | %s | %s | %.0f | %.2f ms | %.2f ms | %.2f to %.2f ms |\n", l, t, c, rps, p50, p99, lo, hi
  }'
}

echo "| Path | Threads | Connections | Requests/sec | p50 | p99 | p99 min to max |"
echo "| --- | --- | --- | --- | --- | --- | --- |"
row "Direct to upstream (saturation)" "$BASELINE_URL" 4 64
row "Through JanusGate (saturation)"  "$GATEWAY_URL"  4 64
row "Direct to upstream (light load)" "$BASELINE_URL" 2 8
row "Through JanusGate (light load)"  "$GATEWAY_URL"  2 8
echo
echo "Gateway overhead under light load = (through JanusGate) - (direct to upstream), per percentile."
