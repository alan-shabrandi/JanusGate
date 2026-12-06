
#!/usr/bin/env bash
# Reproducible JanusGate benchmark.
#
# Compares direct upstream requests with requests through JanusGate.
# Features:
#   - Endpoint health checks
#   - Warm-up runs
#   - Alternating paired samples
#   - HTTP and socket error validation
#   - Latency and throughput validation
#   - Runtime overrun detection
#   - CSV, raw output, and console log reports
#   - Hardware, Git, Go, and config metadata
#   - Median, range, and paired comparison statistics
#
# Prerequisites:
#   - wrk
#   - curl
#   - Go
#   - Mock upstream on :8081
#   - JanusGate started with config.bench.yaml
#
# Start:
#   go run ./cmd/mockserver
#   go run ./cmd/gateway -config=config.bench.yaml
#
# Usage:
#   ./scripts/bench.sh
#   RUNS=3 DURATION=5s ./scripts/bench.sh
#
# Optional:
#   GATEWAY_URL=http://localhost:8080/api/v1/users
#   BASELINE_URL=http://localhost:8081/
#   REPORT_DIR=bench-results
#   CONFIG_FILE=config.bench.yaml

set -euo pipefail
export LC_ALL=C

GATEWAY_URL="${GATEWAY_URL:-http://localhost:8080/api/v1/users}"
BASELINE_URL="${BASELINE_URL:-http://localhost:8081/}"
CONFIG_FILE="${CONFIG_FILE:-config.bench.yaml}"

DURATION="${DURATION:-10s}"
WARMUP="${WARMUP:-3s}"
RUNS="${RUNS:-5}"

REPORT_DIR="${REPORT_DIR:-bench-results}"
OVERRUN_FACTOR="1.10"

die() {
    echo "ERROR: $*" >&2
    exit 1
}

# -------------------------------------------------------------------
# Duration conversion
# -------------------------------------------------------------------

duration_to_seconds() {
    local value="$1"
    local number="${value%?}"
    local unit="${value: -1}"
    local multiplier

    case "$unit" in
        s) multiplier=1 ;;
        m) multiplier=60 ;;
        h) multiplier=3600 ;;
        *) die "Unsupported duration unit: $unit" ;;
    esac

    awk -v n="$number" -v m="$multiplier" \
        'BEGIN {printf "%.0f", n*m}'
}

# -------------------------------------------------------------------
# Prerequisites and input validation
# -------------------------------------------------------------------

for command in wrk curl awk sort grep tee date mkdir; do
    command -v "$command" >/dev/null 2>&1 ||
        die "$command is not installed."
done

[[ "$RUNS" =~ ^[1-9][0-9]*$ ]] ||
    die "RUNS must be a positive integer."

(( RUNS <= 100 )) ||
    die "RUNS cannot exceed 100."

[[ "$DURATION" =~ ^[1-9][0-9]*(s|m|h)$ ]] ||
    die "Invalid DURATION. Use values such as 10s, 1m or 1h."

[[ "$WARMUP" =~ ^[1-9][0-9]*(s|m|h)$ ]] ||
    die "Invalid WARMUP. Use values such as 3s or 10s."

REQUESTED_DURATION_SECONDS="$(
    duration_to_seconds "$DURATION"
)"

WARMUP_SECONDS="$(duration_to_seconds "$WARMUP")"

if (( REQUESTED_DURATION_SECONDS <= 0 || WARMUP_SECONDS <= 0 )); then
    die "Duration values must be greater than zero."
fi

if (( RUNS < 3 )); then
    echo "WARNING: RUNS < 3. Smoke-test results are not statistically reliable." >&2
fi

# -------------------------------------------------------------------
# Endpoint checks
# -------------------------------------------------------------------

check_endpoint() {
    local label="$1"
    local url="$2"
    local status

    status="$(
        curl -sS -o /dev/null -w '%{http_code}' \
            --max-time 5 "$url"
    )" || die "$label is not reachable: $url"

    [[ "$status" =~ ^2[0-9][0-9]$ ]] ||
        die "$label returned HTTP $status: $url"

    echo "$label: HTTP $status ($url)"
}

echo "== Endpoint checks =="

check_endpoint "Gateway" "$GATEWAY_URL"
check_endpoint "Baseline" "$BASELINE_URL"

# -------------------------------------------------------------------
# Report files
# -------------------------------------------------------------------

mkdir -p "$REPORT_DIR"

REPORT_STAMP="$(date '+%Y%m%d-%H%M%S')"
REPORT_PREFIX="${REPORT_PREFIX:-janusgate-${REPORT_STAMP}}"

LOG_FILE="$REPORT_DIR/${REPORT_PREFIX}.log"
CSV_FILE="$REPORT_DIR/${REPORT_PREFIX}.csv"
RAW_FILE="$REPORT_DIR/${REPORT_PREFIX}-raw.txt"

for file in "$LOG_FILE" "$CSV_FILE" "$RAW_FILE"; do
    [[ ! -e "$file" ]] ||
        die "Report file already exists: $file"
done

# Save console output while keeping it visible.
exec > >(tee "$LOG_FILE") 2>&1

# -------------------------------------------------------------------
# Hardware and environment information
# -------------------------------------------------------------------

echo
echo "== Benchmark environment =="

cpu_model="unknown"

if command -v lscpu >/dev/null 2>&1; then
    cpu_model="$(
        lscpu 2>/dev/null |
        awk -F': *' '/Model name/ {print $2; exit}'
    )"
elif command -v sysctl >/dev/null 2>&1; then
    cpu_model="$(
        sysctl -n machdep.cpu.brand_string 2>/dev/null || true
    )"
fi

[[ -n "$cpu_model" ]] || cpu_model="unknown"

cores="$(
    getconf _NPROCESSORS_ONLN 2>/dev/null ||
    nproc 2>/dev/null ||
    sysctl -n hw.logicalcpu 2>/dev/null ||
    echo unknown
)"

ram="unknown"

if command -v free >/dev/null 2>&1; then
    ram="$(free -h | awk '/^Mem:/ {print $2; exit}')"
elif command -v sysctl >/dev/null 2>&1; then
    ram_bytes="$(sysctl -n hw.memsize 2>/dev/null || true)"

    if [[ "$ram_bytes" =~ ^[0-9]+$ ]]; then
        ram="$(
            awk -v b="$ram_bytes" \
                'BEGIN {printf "%.1f GB", b/1073741824}'
        )"
    fi
fi

os_name="$(uname -s)"

if [[ -r /etc/os-release ]]; then
    . /etc/os-release
    os_name="${PRETTY_NAME:-$os_name}"
elif command -v sw_vers >/dev/null 2>&1; then
    os_name="macOS $(sw_vers -productVersion)"
fi

go_version="$(go version 2>/dev/null || echo n/a)"
wrk_version="$(wrk --version 2>&1 | head -n 1 || true)"

git_commit="unknown"
git_dirty="unknown"

if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    git_commit="$(git rev-parse --short HEAD)"

    if [[ -n "$(git status --porcelain)" ]]; then
        git_dirty="yes"
    else
        git_dirty="no"
    fi
fi

config_hash="not-found"

if [[ -f "$CONFIG_FILE" ]]; then
    if command -v sha256sum >/dev/null 2>&1; then
        config_hash="$(
            sha256sum "$CONFIG_FILE" | awk '{print $1}'
        )"
    elif command -v shasum >/dev/null 2>&1; then
        config_hash="$(
            shasum -a 256 "$CONFIG_FILE" | awk '{print $1}'
        )"
    fi
fi

echo "Date:              $(date '+%Y-%m-%d %H:%M:%S %z')"
echo "Hostname:          $(hostname)"
echo "CPU:               $cpu_model"
echo "Cores:             $cores"
echo "RAM:               $ram"
echo "OS:                $os_name ($(uname -r))"
echo "Go:                $go_version"
echo "wrk:               $wrk_version"
echo "Git commit:        $git_commit"
echo "Git dirty:         $git_dirty"
echo "Config file:       $CONFIG_FILE"
echo "Config SHA256:     $config_hash"
echo "Gateway URL:       $GATEWAY_URL"
echo "Baseline URL:      $BASELINE_URL"

echo
echo "Runs:              $RUNS"
echo "Duration:          $DURATION"
echo "Warm-up:           $WARMUP"
echo "Overrun threshold: ${OVERRUN_FACTOR}x requested duration"

echo
echo "Reports:"
echo "  Log: $LOG_FILE"
echo "  CSV: $CSV_FILE"
echo "  Raw: $RAW_FILE"

echo
echo "WARNING: Git dirty status records repository modifications."
echo "Make sure the running Gateway uses the reported configuration."

# -------------------------------------------------------------------
# CSV initialization
# -------------------------------------------------------------------

echo \
"timestamp,scenario,run,order,endpoint,url,threads,connections,requests,elapsed_seconds,requested_duration_seconds,sample_status,requests_per_sec,p50_ms,p99_ms" \
    > "$CSV_FILE"

csv_quote() {
    local value="${1//\"/\"\"}"
    printf '"%s"' "$value"
}

# -------------------------------------------------------------------
# Statistics helpers
# -------------------------------------------------------------------

to_ms() {
    local value="$1"
    local number
    local unit

    if [[ "$value" =~ ^([0-9]+([.][0-9]+)?)(us|ms|s)$ ]]; then
        number="${BASH_REMATCH[1]}"
        unit="${BASH_REMATCH[3]}"
    else
        die "Cannot parse latency value: '$value'"
    fi

    case "$unit" in
        us)
            awk -v n="$number" \
                'BEGIN {printf "%.3f", n/1000}'
            ;;
        ms)
            awk -v n="$number" \
                'BEGIN {printf "%.3f", n}'
            ;;
        s)
            awk -v n="$number" \
                'BEGIN {printf "%.3f", n*1000}'
            ;;
    esac
}

median() {
    printf '%s\n' "$@" |
        sort -n |
        awk '
            NF {a[++n] = $1}
            END {
                if (n == 0) exit 1

                if (n % 2)
                    printf "%.3f", a[(n+1)/2]
                else
                    printf "%.3f", (a[n/2] + a[n/2+1])/2
            }
        '
}

minmax() {
    printf '%s\n' "$@" |
        awk '
            NF {
                if (n == 0 || $1 < lo) lo = $1
                if (n == 0 || $1 > hi) hi = $1
                n++
            }
            END {
                if (n == 0) exit 1
                printf "%.3f %.3f", lo, hi
            }
        '
}

# -------------------------------------------------------------------
# Execute and validate one wrk run
# -------------------------------------------------------------------

run_wrk() {
    local label="$1"
    local url="$2"
    local threads="$3"
    local conns="$4"
    local duration="$5"

    local output
    local wrk_status=0

    output="$(
        wrk -t"$threads" -c"$conns" \
            -d"$duration" --latency "$url" 2>&1
    )" || wrk_status=$?

    # Preserve raw output even when wrk fails.
    {
        echo
        echo "========== $label =========="
        printf '%s\n' "$output"
    } >> "$RAW_FILE"

    if (( wrk_status != 0 )); then
        echo "wrk failed for $label (exit code $wrk_status):" >&2
        echo "$output" >&2
        return 1
    fi

    # Reject non-2xx and 3xx responses when reported by wrk.
    if grep -Eq \
        'Non-2xx or 3xx responses:[[:space:]]*[1-9][0-9]*' \
        <<< "$output"; then

        echo "Invalid run: non-2xx/3xx responses for $label." >&2
        echo "$output" >&2
        return 1
    fi

    # Validate socket errors when the wrk version reports them.
    if ! awk '
        /Socket errors:/ {
            seen = 1

            for (i = 1; i <= NF; i++) {
                key = $i
                gsub(/[:,]/, "", key)

                if (key == "connect" ||
                    key == "read" ||
                    key == "write" ||
                    key == "timeout") {

                    value = $(i+1)
                    gsub(/,/, "", value)

                    found++

                    if (value !~ /^[0-9]+$/ || value + 0 > 0)
                        bad = 1
                }
            }
        }

        END {
            if (bad || (seen && found != 4))
                exit 1
        }
    ' <<< "$output"; then

        echo "Invalid run: socket errors for $label." >&2
        echo "$output" >&2
        return 1
    fi

    printf '%s\n' "$output"
}

# -------------------------------------------------------------------
# Collect and validate one measured sample
# -------------------------------------------------------------------

sample() {
    local scenario="$1"
    local run_number="$2"
    local endpoint="$3"
    local url="$4"
    local threads="$5"
    local conns="$6"
    local order="$7"

    local output
    local rps
    local p50_raw
    local p99_raw
    local p50
    local p99
    local requests
    local elapsed
    local sample_status="OK"

    if ! output="$(
        run_wrk \
            "$endpoint $scenario run $run_number" \
            "$url" "$threads" "$conns" "$DURATION"
    )"; then
        die "Measurement failed: $endpoint, run $run_number"
    fi

    rps="$(
        awk '/Requests\/sec:/ {print $2; exit}' <<< "$output"
    )"

    p50_raw="$(
        awk '$1 == "50%" {print $2; exit}' <<< "$output"
    )"

    p99_raw="$(
        awk '$1 == "99%" {print $2; exit}' <<< "$output"
    )"

    read -r requests elapsed <<< "$(
        awk '
            /requests in/ {
                elapsed = $4
                sub(/,/, "", elapsed)
                sub(/s$/, "", elapsed)
                print $1, elapsed
                exit
            }
        ' <<< "$output"
    )"

    [[ "$rps" =~ ^[0-9]+([.][0-9]+)?$ ]] ||
        die "Invalid Requests/sec for $endpoint"

    [[ "$requests" =~ ^[1-9][0-9]*$ ]] ||
        die "Invalid request count for $endpoint"

    [[ "$elapsed" =~ ^[0-9]+([.][0-9]+)?$ ]] ||
        die "Invalid elapsed time for $endpoint"

    [[ -n "$p50_raw" && -n "$p99_raw" ]] ||
        die "Missing latency percentiles for $endpoint"

    awk -v n="$rps" 'BEGIN {exit !(n > 0)}' ||
        die "Requests/sec must be greater than zero"

    awk -v n="$elapsed" 'BEGIN {exit !(n > 0)}' ||
        die "Elapsed time must be greater than zero"

    p50="$(to_ms "$p50_raw")"
    p99="$(to_ms "$p99_raw")"

    awk -v a="$p50" -v b="$p99" \
        'BEGIN {exit !(a > 0 && b > 0 && a <= b)}' ||
        die "Invalid percentile order for $endpoint"

    # Mark runs that substantially exceed requested duration.
    # These samples are retained in the report but excluded from
    # clean paired comparisons.
    if awk -v actual="$elapsed" \
        -v requested="$REQUESTED_DURATION_SECONDS" \
        -v factor="$OVERRUN_FACTOR" \
        'BEGIN {exit !(actual > requested * factor)}'; then

        sample_status="OVERRUN"

        echo "WARNING: $endpoint run $run_number exceeded expected duration: ${elapsed}s (requested ${REQUESTED_DURATION_SECONDS}s)." >&2
    fi

    # Persist one sample in CSV.
    printf '%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s\n' \
        "$(csv_quote "$(date '+%Y-%m-%dT%H:%M:%S%z')")" \
        "$(csv_quote "$scenario")" \
        "$run_number" \
        "$order" \
        "$(csv_quote "$endpoint")" \
        "$(csv_quote "$url")" \
        "$threads" \
        "$conns" \
        "$requests" \
        "$elapsed" \
        "$REQUESTED_DURATION_SECONDS" \
        "$sample_status" \
        "$rps" \
        "$p50" \
        "$p99" \
        >> "$CSV_FILE"

    printf '%s %s %s %s %s %s\n' \
        "$requests" "$elapsed" "$rps" "$p50" "$p99" "$sample_status"
}

# -------------------------------------------------------------------
# Display endpoint summary
# -------------------------------------------------------------------

print_row() {
    local label="$1"
    local threads="$2"
    local conns="$3"

    shift 3

    local -a all=("$@")
    local -a requests_values=()
    local -a elapsed_values=()
    local -a rps_values=()
    local -a p50_values=()
    local -a p99_values=()
    local -a status_values=()

    local i
    local requests rps p50 p99 elapsed
    local requests_lo requests_hi
    local elapsed_lo elapsed_hi
    local rps_lo rps_hi
    local p50_lo p50_hi
    local p99_lo p99_hi
    local overrun_count=0

    for ((i = 0; i < RUNS; i++)); do
        requests_values+=("${all[i]}")
        elapsed_values+=("${all[RUNS+i]}")
        rps_values+=("${all[2*RUNS+i]}")
        p50_values+=("${all[3*RUNS+i]}")
        p99_values+=("${all[4*RUNS+i]}")
        status_values+=("${all[5*RUNS+i]}")

        if [[ "${all[5*RUNS+i]}" == "OVERRUN" ]]; then
            ((overrun_count += 1))
        fi
    done

    requests="$(median "${requests_values[@]}")"
    elapsed="$(median "${elapsed_values[@]}")"
    rps="$(median "${rps_values[@]}")"
    p50="$(median "${p50_values[@]}")"
    p99="$(median "${p99_values[@]}")"

    read -r requests_lo requests_hi <<< "$(minmax "${requests_values[@]}")"
    read -r elapsed_lo elapsed_hi <<< "$(minmax "${elapsed_values[@]}")"
    read -r rps_lo rps_hi <<< "$(minmax "${rps_values[@]}")"
    read -r p50_lo p50_hi <<< "$(minmax "${p50_values[@]}")"
    read -r p99_lo p99_hi <<< "$(minmax "${p99_values[@]}")"

    awk \
        -v label="$label" \
        -v t="$threads" \
        -v c="$conns" \
        -v req="$requests" \
        -v reqlo="$requests_lo" \
        -v reqhi="$requests_hi" \
        -v elapsed="$elapsed" \
        -v elo="$elapsed_lo" \
        -v ehi="$elapsed_hi" \
        -v r="$rps" \
        -v rlo="$rps_lo" \
        -v rhi="$rps_hi" \
        -v p50="$p50" \
        -v p50lo="$p50_lo" \
        -v p50hi="$p50_hi" \
        -v p99="$p99" \
        -v p99lo="$p99_lo" \
        -v p99hi="$p99_hi" \
        -v overrun="$overrun_count" \
        'BEGIN {
            printf "| %s | %s | %s | %.0f (%.0f-%.0f) | %.0f (%.0f-%.0f) | %.3f (%.3f-%.3f) | %.3f (%.3f-%.3f) | %.2f (%.2f-%.2f) | %d |\n",
                label, t, c,
                r, rlo, rhi,
                req, reqlo, reqhi,
                p50, p50lo, p50hi,
                p99, p99lo, p99hi,
                elapsed, elo, ehi,
                overrun
        }'
}

# -------------------------------------------------------------------
# Paired benchmark scenario
# -------------------------------------------------------------------

benchmark_pair() {
    local threads="$1"
    local conns="$2"
    local scenario="$3"

    local -a base_requests=()
    local -a base_elapsed=()
    local -a base_rps=()
    local -a base_p50=()
    local -a base_p99=()
    local -a base_status=()

    local -a gate_requests=()
    local -a gate_elapsed=()
    local -a gate_rps=()
    local -a gate_p50=()
    local -a gate_p99=()
    local -a gate_status=()

    local -a rps_changes=()
    local -a p50_deltas=()
    local -a p99_deltas=()

    local i order
    local metrics
    local requests elapsed rps p50 p99 sample_status
    local clean_pairs=0
    local excluded_pairs=0

    echo
    echo "========== Scenario: $scenario =========="
    echo "Threads: $threads | Connections: $conns"

    # Warm up both endpoints before measuring.
    run_wrk "Baseline warm-up $scenario" \
        "$BASELINE_URL" "$threads" "$conns" "$WARMUP" >/dev/null

    run_wrk "Gateway warm-up $scenario" \
        "$GATEWAY_URL" "$threads" "$conns" "$WARMUP" >/dev/null

    for ((i = 1; i <= RUNS; i++)); do
        if ((i % 2 == 1)); then
            # Odd samples: Baseline first.
            order=1

            metrics="$(
                sample "$scenario" "$i" "Direct upstream" \
                    "$BASELINE_URL" "$threads" "$conns" "$order"
            )"

            read -r requests elapsed rps p50 p99 sample_status <<< "$metrics"

            base_requests+=("$requests")
            base_elapsed+=("$elapsed")
            base_rps+=("$rps")
            base_p50+=("$p50")
            base_p99+=("$p99")
            base_status+=("$sample_status")

            order=2

            metrics="$(
                sample "$scenario" "$i" "Through JanusGate" \
                    "$GATEWAY_URL" "$threads" "$conns" "$order"
            )"

            read -r requests elapsed rps p50 p99 sample_status <<< "$metrics"

            gate_requests+=("$requests")
            gate_elapsed+=("$elapsed")
            gate_rps+=("$rps")
            gate_p50+=("$p50")
            gate_p99+=("$p99")
            gate_status+=("$sample_status")

        else
            # Even samples: Gateway first.
            order=1

            metrics="$(
                sample "$scenario" "$i" "Through JanusGate" \
                    "$GATEWAY_URL" "$threads" "$conns" "$order"
            )"

            read -r requests elapsed rps p50 p99 sample_status <<< "$metrics"

            gate_requests+=("$requests")
            gate_elapsed+=("$elapsed")
            gate_rps+=("$rps")
            gate_p50+=("$p50")
            gate_p99+=("$p99")
            gate_status+=("$sample_status")

            order=2

            metrics="$(
                sample "$scenario" "$i" "Direct upstream" \
                    "$BASELINE_URL" "$threads" "$conns" "$order"
            )"

            read -r requests elapsed rps p50 p99 sample_status <<< "$metrics"

            base_requests+=("$requests")
            base_elapsed+=("$elapsed")
            base_rps+=("$rps")
            base_p50+=("$p50")
            base_p99+=("$p99")
            base_status+=("$sample_status")
        fi

        # Do not include pairs where either endpoint exceeded
        # the allowed actual-duration threshold.
        if [[ "${base_status[i-1]}" != "OK" ||
              "${gate_status[i-1]}" != "OK" ]]; then

            ((excluded_pairs += 1))

            echo "Pair $i excluded from paired comparison because at least one sample was marked OVERRUN."
            continue
        fi

        ((clean_pairs += 1))

        rps_changes+=("$(
            awk -v b="${base_rps[i-1]}" -v g="${gate_rps[i-1]}" \
                'BEGIN {printf "%.3f", (g/b-1)*100}'
        )")

        p50_deltas+=("$(
            awk -v b="${base_p50[i-1]}" -v g="${gate_p50[i-1]}" \
                'BEGIN {printf "%.3f", g-b}'
        )")

        p99_deltas+=("$(
            awk -v b="${base_p99[i-1]}" -v g="${gate_p99[i-1]}" \
                'BEGIN {printf "%.3f", g-b}'
        )")
    done

    echo
    echo "| Path | Threads | Connections | Requests/s median (range) | Requests median (range) | p50 ms median (range) | p99 ms median (range) | Actual seconds median (range) | Overruns |"
    echo "| --- | --- | --- | --- | --- | --- | --- | --- | --- |"

    print_row "Direct upstream" "$threads" "$conns" \
        "${base_requests[@]}" \
        "${base_elapsed[@]}" \
        "${base_rps[@]}" \
        "${base_p50[@]}" \
        "${base_p99[@]}" \
        "${base_status[@]}"

    print_row "Through JanusGate" "$threads" "$conns" \
        "${gate_requests[@]}" \
        "${gate_elapsed[@]}" \
        "${gate_rps[@]}" \
        "${gate_p50[@]}" \
        "${gate_p99[@]}" \
        "${gate_status[@]}"

    echo
    echo "Paired comparison: Gateway relative to direct upstream"
    echo "Clean pairs: $clean_pairs"
    echo "Excluded pairs due to overrun: $excluded_pairs"

    if ((clean_pairs > 0)); then
        if ((clean_pairs < 3)); then
            echo "WARNING: Fewer than 3 clean pairs. Paired statistics are preliminary."
        fi

        printf "Median paired Throughput change: %+0.2f%%\n" \
            "$(median "${rps_changes[@]}")"

        printf "Median paired p50 latency delta: %+0.3f ms\n" \
            "$(median "${p50_deltas[@]}")"

        printf "Median paired p99 latency delta: %+0.3f ms\n" \
            "$(median "${p99_deltas[@]}")"
    else
        echo "No clean pairs available. Paired comparison was not calculated."
    fi
}

# -------------------------------------------------------------------
# Main benchmark
# -------------------------------------------------------------------

echo
echo "Each scenario uses $RUNS measured pairs."
echo "Execution order alternates within each pair."
echo "Overrun samples are retained but excluded from clean paired deltas."

benchmark_pair 4 64 "higher-concurrency"
benchmark_pair 2 8 "light-load"

echo
echo "Benchmark completed successfully."
echo "Log report: $LOG_FILE"
echo "CSV report: $CSV_FILE"
echo "Raw wrk output: $RAW_FILE"
