#!/usr/bin/env bash
# Run the whole thing WITHOUT Docker: 4 mock models + the gateway with an
# embedded Redis. Needs only Go. Ctrl+C stops everything.
#   ./scripts/run-local.sh            mock models
#   GROQ_API_KEY=... PROVIDERS_FILE=config/providers.cloud.json ./scripts/run-local.sh   real models
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p bin
go build -o bin/gateway ./cmd/gateway
go build -o bin/mockllm ./cmd/mockllm
pids=()
trap 'kill "${pids[@]}" 2>/dev/null' EXIT
if [[ "${PROVIDERS_FILE:-config/providers.local.json}" == config/providers.local.json ]]; then
  i=1
  for spec in "tiny-1b 60 1" "tiny-3b-coder 90 2" "big-70b 400 6" "big-405b 700 10"; do
    read -r name lat verb <<<"$spec"
    LISTEN_ADDR=":900$i" MODEL_NAME=$name LATENCY_MS=$lat VERBOSITY=$verb bin/mockllm & pids+=($!)
    i=$((i+1))
  done
fi
PROVIDERS_FILE=${PROVIDERS_FILE:-config/providers.local.json} TENANTS_FILE=${TENANTS_FILE:-config/tenants.json} \
  bin/gateway & pids+=($!)
sleep 1
echo
echo "Gateway running: open http://localhost:8080 and use API key sk-alpha-demo"
wait
