#!/usr/bin/env bash
#
# Prints the block a proxy contract was deployed in: the block of its first event, emitted by its initializer
# (`Initialized`, role grants) in the deployment transaction.
#
# Usage: l2-contract-deployment-block.sh <rpc-url> <contract-address>
#
# Uses eth_getLogs, which unlike eth_getCode does not depend on the node keeping the state of past blocks.
# Written for bash 3.2 so it also runs on stock macOS.

set -euo pipefail

rpc_url="${1:?usage: $0 <rpc-url> <contract-address>}"
address="${2:?usage: $0 <rpc-url> <contract-address>}"

response="$(curl -sf -m 30 -X POST -H 'content-type: application/json' \
  --data "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"eth_getLogs\",\"params\":[{\"address\":\"$address\",\"fromBlock\":\"0x0\",\"toBlock\":\"latest\"}]}" \
  "$rpc_url")" || { echo "eth_getLogs request to $rpc_url failed" >&2; exit 1; }

case "$response" in
  *'"result":['*) ;;
  *) echo "eth_getLogs failed: $response" >&2; exit 1 ;;
esac
case "$response" in
  *'"blockNumber":"0x'*) ;;
  *) echo "no events from $address yet: is it deployed?" >&2; exit 1 ;;
esac

# Logs are returned in block order: the first one is from the deployment.
first="${response#*\"blockNumber\":\"}"
echo $((${first%%\"*}))
