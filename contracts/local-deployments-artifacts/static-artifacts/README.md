This folder contains smart contract build artifacts for non-upgradeable contracts used in E2E tests, hence the naming 'static'

`ForcedTransactionGateway.json` is the current gateway, deployed with LinethRollup V9 and kept identical to the compiled source. `ForcedTransactionGatewayMimc.json` is the frozen legacy gateway deployed with LinethRollup V8 and earlier: its `submitForcedTransaction` struct carries an access list, so the two artifacts have different ABIs and must not be mixed.
