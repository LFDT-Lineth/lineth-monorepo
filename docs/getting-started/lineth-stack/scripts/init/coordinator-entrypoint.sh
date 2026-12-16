#!/bin/sh
set -eu

raw_da_mode="${LINETH_COORDINATOR_DATA_AVAILABILITY:-}"
override_da_mode="${config__override__l1_submission__data_availability:-}"

if [ -n "$raw_da_mode" ] && [ "$raw_da_mode" != "ROLLUP" ]; then
  echo "[coordinator] FATAL: data availability mode '$raw_da_mode' is not supported by this quickstart; use ROLLUP" >&2
  exit 1
fi

if [ -n "$override_da_mode" ] && [ "$override_da_mode" != "ROLLUP" ]; then
  echo "[coordinator] FATAL: data availability mode '$override_da_mode' is not supported by this quickstart; use ROLLUP" >&2
  exit 1
fi

exec java \
  -Dvertx.configurationFile=/var/lib/coordinator/vertx-options.json \
  -Dlog4j2.configurationFile=/var/lib/coordinator/log4j2-dev.xml \
  -jar "${LINETH_APP_JAR:-/opt/lineth/coordinator/libs/coordinator.jar}" \
  --traces-limits-v5 /opt/lineth/coordinator/config/traces-limits-v5.toml \
  --gas-price-cap-time-of-day-multipliers /opt/lineth/coordinator/config/gas-price-cap-time-of-day-multipliers.toml \
  /rendered/coordinator-config.toml
