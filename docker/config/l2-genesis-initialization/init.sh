#!/bin/zsh
echo "Initialization of timestamp in genesis files for Maru, Besu, and config file for coordinator"
date
cd initialization || exit
cp -T "genesis-maru.json.template" "genesis-maru.json"
cp -T "genesis-besu.json.template" "genesis-besu.json"

fork_timestamp=$(($(date +%s) + 60))

# RISC-V proves Amsterdam blocks from genesis.
if [ "$L2_GENESIS_MODE" = "riscv" ]; then
  fork_timestamp=$(date +%s)
  sed -i 's/"Osaka"/"Amsterdam"/' genesis-maru.json
  sed -i \
    -e '/"osakaTime": 0,/a\
    "amsterdamTime": 0,\
    "builderDepositRequestContractAddress": "0x0000000000000000000000000000000000009999",\
    "builderExitRequestContractAddress": "0x0000000000000000000000000000000000009999",' \
    -e '/"alloc": {/a\
    "0x0000000000000000000000000000000000009999": {"balance": "0", "code": "00"},' \
    genesis-besu.json
fi

# Osaka (pre-RISC-V) from genesis, Amsterdam (RISC-V) from RISCV_CUTOVER_TIMESTAMP.
if [ "$L2_GENESIS_MODE" = "riscv-transition" ]; then
  fork_timestamp=$(date +%s)
  if [ -z "$RISCV_CUTOVER_TIMESTAMP" ] || [ "$RISCV_CUTOVER_TIMESTAMP" -le "$fork_timestamp" ]; then
    echo "RISCV_CUTOVER_TIMESTAMP=$RISCV_CUTOVER_TIMESTAMP must be after genesis $fork_timestamp"
    exit 1
  fi
  sed -i \
    -e "/\"osakaTime\": 0,/a\\
    \"amsterdamTime\": $RISCV_CUTOVER_TIMESTAMP,\\
    \"builderDepositRequestContractAddress\": \"0x0000000000000000000000000000000000009999\",\\
    \"builderExitRequestContractAddress\": \"0x0000000000000000000000000000000000009999\"," \
    -e '/"alloc": {/a\
    "0x0000000000000000000000000000000000009999": {"balance": "0", "code": "00"},' \
    genesis-besu.json
  cat > genesis-maru.json <<EOF
{
  "chainId": 1337,
  "config": {
    "0": {
      "type": "qbft",
      "validatorSet": ["0x083e11f14b68d5ebeb4be3e3e0237ebbc5675ab5"],
      "blockTimeSeconds": 1,
      "elFork": "Osaka"
    },
    "$RISCV_CUTOVER_TIMESTAMP": {
      "type": "qbft",
      "validatorSet": ["0x083e11f14b68d5ebeb4be3e3e0237ebbc5675ab5"],
      "blockTimeSeconds": 1,
      "elFork": "Amsterdam"
    }
  }
}
EOF
  echo "RISC-V cutover timestamp: $RISCV_CUTOVER_TIMESTAMP"
fi

echo "Fork Timestamp: $fork_timestamp"
sed -i "s/%FORK_TIME%/$fork_timestamp/g" genesis-maru.json
sed -i "s/%FORK_TIME%/$fork_timestamp/g" genesis-besu.json

echo $fork_timestamp > /initialization/fork-timestamp.txt
# Right now only Osaka is supported by the tracer, so no need to override forks
#cp -T "/coordinator/coordinator-config-v2.toml" "coordinator-config-v2-hardforks.toml"
#sed -i'' "s/^\(timestamp-based-hard-forks[ ]*=[ ]*\).*/\1[${fork_timestamp}]/" coordinator-config-v2-hardforks.toml
