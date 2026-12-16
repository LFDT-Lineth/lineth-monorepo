# Smart Contracts

> Solidity contracts for the Lineth rollup, messaging, and bridging protocols.

> **Diagram:** [Contracts Architecture](../diagrams/contracts-architecture.mmd) (Mermaid source)

## Overview

The contracts directory contains all Solidity smart contracts for:
- L1 Rollup (submission, finalization, verification)
- Cross-chain messaging (L1 ↔ L2)
- Token bridging (ERC20 bridging)
- Security and governance

## Contract Architecture

```
┌────────────────────────────────────────────────────────────────────────┐
│                            L1 (ETHEREUM)                               │
│                                                                        │
│  ┌──────────────────────────────────────────────────────────────────┐  │
│  │                         LinethRollup                              │  │
│  │                                                                  │  │
│  │  ┌─────────────┐  ┌─────────────┐  ┌─────────────────────────┐   │  │
│  │  │ ZkEvmV2     │  │ L1Message   │  │ LinethRollupYield        │   │  │
│  │  │             │  │  Service    │  │  Extension              │   │  │
│  │  │ - Submit    │  │             │  │                         │   │  │
│  │  │   blobs     │  │ - Send msg  │  │ - Native ETH yield      │   │  │
│  │  │ - Finalize  │  │ - Anchor    │  │                         │   │  │
│  │  │   blocks    │  │   roots     │  │                         │   │  │
│  │  └─────────────┘  └─────────────┘  └─────────────────────────┘   │  │
│  │                                                                  │  │
│  │  ┌─────────────┐  ┌─────────────┐  ┌─────────────────────────┐   │  │
│  │  │ Eip4844Blob │  │ LivenessRe  │  │ ClaimMessageV1          │   │  │
│  │  │  Acceptor   │  │  covery     │  │                         │   │  │
│  │  └─────────────┘  └─────────────┘  └─────────────────────────┘   │  │
│  └──────────────────────────────────────────────────────────────────┘  │
│                           │                                            │
│  ┌────────────────────────▼─────────────────────────────────────────┐  │
│  │                      PlonkVerifier                               │  │
│  │                                                                  │  │
│  │  Verifies aggregated ZK proofs on-chain                          │  │
│  └──────────────────────────────────────────────────────────────────┘  │
│                                                                        │
│  ┌──────────────────────────────────────────────────────────────────┐  │
│  │                     TokenBridge (L1)                             │  │
│  │                                                                  │  │
│  │  - Bridge ERC20 tokens to L2                                     │  │
│  │  - Claim tokens bridged from L2                                  │  │
│  │  - Deploy BridgedToken contracts                                 │  │
│  └──────────────────────────────────────────────────────────────────┘  │
│                                                                        │
└────────────────────────────────────────────────────────────────────────┘

┌────────────────────────────────────────────────────────────────────────┐
│                             L2 (LINEA)                                 │
│                                                                        │
│  ┌──────────────────────────────────────────────────────────────────┐  │
│  │                     L2MessageService                             │  │
│  │                                                                  │  │
│  │  - Send messages to L1                                           │  │
│  │  - Anchor L1→L2 message hashes                                   │  │
│  │  - Claim messages from L1                                        │  │
│  │  - Rolling hash for L2→L1 Merkle tree                            │  │
│  └──────────────────────────────────────────────────────────────────┘  │
│                                                                        │
│  ┌──────────────────────────────────────────────────────────────────┐  │
│  │                     TokenBridge (L2)                             │  │
│  │                                                                  │  │
│  │  - Bridge tokens to L1                                           │  │
│  │  - Claim tokens bridged from L1                                  │  │
│  │  - Mint/burn bridged token representations                       │  │
│  └──────────────────────────────────────────────────────────────────┘  │
│                                                                        │
│  ┌──────────────────────────────────────────────────────────────────┐  │
│  │                      Predeploy Contracts                         │  │
│  │                                                                  │  │
│  │  - WithdrawalQueue                                               │  │
│  │  - ConsolidationQueue                                            │  │
│  │  - BeaconChainDeposit                                            │  │
│  └──────────────────────────────────────────────────────────────────┘  │
│                                                                        │
└────────────────────────────────────────────────────────────────────────┘
```

## Directory Structure

```
contracts/
├── src/
│   ├── rollup/                 # L1 Rollup contracts
│   │   ├── LinethRollup.sol     # Main rollup contract
│   │   ├── LinethRollupBase.sol # Base rollup logic
│   │   └── ZkEvmV2.sol         # ZK verification logic
│   │
│   ├── messaging/              # Message service contracts
│   │   ├── l1/
│   │   │   └── L1MessageService.sol
│   │   └── l2/
│   │       └── L2MessageService.sol
│   │
│   ├── bridging/               # Token bridge contracts
│   │   └── token/
│   │       ├── TokenBridge.sol
│   │       ├── TokenBridgeBase.sol
│   │       └── BridgedToken.sol
│   │
│   ├── verifiers/              # ZK Plonk verifier contracts (implementations are gnark-generated where noted)
│   │   ├── interfaces/
│   │   │   └── IPlonkVerifier.sol
│   │   ├── PlonkVerifierDev.sol                 # Smaller verifier for local / integration testing
│   │   ├── PlonkVerifierForDataAggregation.sol # Aggregation proof verification (deployed via VERIFIER_CONTRACT_NAME)
│   │   └── PlonkVerifierFull.sol                # Full-circuit verifier (generated; do not edit)
│   │
│   ├── security/               # Security utilities
│   │   ├── access/             # Access control
│   │   ├── limiting/           # Rate limiting
│   │   ├── pausing/            # Pause functionality
│   │   └── reentrancy/         # Reentrancy protection
│   │
│   ├── governance/             # Governance contracts
│   │   └── TimeLock.sol
│   │
│   ├── yield/                  # Native yield contracts
│   │   ├── YieldManager.sol
│   │   ├── interfaces/         # Yield interfaces
│   │   └── libs/               # Yield libraries
│   │
│   ├── recovery/               # Recovery utilities
│   │   └── RecoverFunds.sol
│   │
│   ├── proxies/                # Proxy contracts
│   │   └── CallForwardingProxy.sol
│   │
│   ├── operational/            # Operational contracts
│   │   ├── RollupRevenueVault.sol
│   │   ├── L1LineaTokenBurner.sol
│   │   └── LineaSequencerUptimeFeed.sol
│   │
│   └── predeploy/              # L2 system contracts
│       ├── UpgradeableWithdrawalQueuePredeploy.sol
│       ├── UpgradeableConsolidationQueuePredeploy.sol
│       └── UpgradeableBeaconChainDepositPredeploy.sol
│
├── test/
│   └── hardhat/                # TypeScript tests
│       ├── rollup/
│       ├── messaging/
│       ├── bridging/
│       └── security/
│
├── deploy/                     # Deployment scripts
│   ├── 01_deploy_PlonkVerifier.ts
│   ├── 02_deploy_Timelock.ts
│   ├── 03_deploy_LinethRollup.ts
│   ├── 04_deploy_L2MessageService.ts
│   ├── 05_deploy_BridgedToken.ts
│   └── 06_deploy_TokenBridge.ts
│
└── local-deployments-artifacts/ # Local deployment scripts
    ├── deployPlonkVerifierAndLinethRollupV6.ts
    ├── deployL2MessageServiceV1.ts
    └── deployBridgedTokenAndTokenBridgeV1_1.ts
```

## Core Contracts

### LinethRollup (L1)

The main L1 contract managing state submissions and finalization (ABI `"9.0"`). Continuity is anchored on `blockHashes`; shnarf is `keccak256(parentShnarf, finalBlockHash, dataHash)`.

**Key Functions:**

```solidity
// Submit EIP-4844 blobs (final L2 block hash per blob; no L1 KZG point-eval)
function submitBlobs(
    bytes32[] calldata _blobFinalBlockHashes,
    bytes32 _parentShnarf,
    bytes32 _finalBlobShnarf
) public whenTypeAndGeneralNotPaused(PauseType.STATE_DATA_SUBMISSION) onlyRole(OPERATOR_ROLE);

// Finalize state with ZK proof
function finalizeBlocks(
    bytes calldata _aggregatedProof,
    bytes32 _verifierHash,
    FinalizationDataV5 calldata _finalizationData
) public whenTypeAndGeneralNotPaused(PauseType.FINALIZATION) onlyRole(OPERATOR_ROLE);
// - The finalized state is three uint64 public variables (currentFinalizedTimestamp, currentFinalizedL1RollingHashMessageNumber,
//   currentFinalizedForcedTransactionNumber) auto-packed into one slot; meaningless until the first finalization after an upgrade.
// - FinalizationDataV5 carries only the previous timestamp, message number and forced transaction number;
//   the L1 / forced transaction rolling hashes are looked up from storage by number (message number 0 = no transition, no lookup).
// - Temporary migration branch: while the slot's upper 64 bits are non-zero it holds the legacy 5-field keccak state,
//   which is then checked instead (until the first finalization on this version); removed afterwards.

// Send message to L2
function sendMessage(
    address _to,
    uint256 _fee,
    bytes calldata _calldata
) external payable;

// Claim message from L2 (requires Merkle proof from Shomei)
function claimMessageWithProof(
    ClaimMessageWithProofParams calldata _params
) external;

// ClaimMessageWithProofParams struct:
// - bytes32[] proof      - Merkle proof from L2 state
// - uint256 messageNumber - Message nonce
// - uint32 leafIndex     - Leaf index in Merkle tree
// - address from         - Original sender on L2
// - address to           - Recipient on L1
// - uint256 fee          - Fee for claiming
// - uint256 value        - ETH value to transfer
// - address feeRecipient - Address to receive the fee
// - bytes32 merkleRoot   - L2 Merkle root (anchored on L1)
// - bytes data           - Calldata to execute
```

**Events:**

```solidity
event DataSubmittedV4(
    bytes32 parentShnarf,
    bytes32 indexed shnarf,
    bytes32 finalBlockHash
);

event DataFinalizedV4(
    uint256 indexed startBlockNumber,
    uint256 indexed endBlockNumber,
    bytes32 indexed shnarf,
    bytes32 parentBlockHash,
    bytes32 finalBlockHash
);

event MessageSent(
    address indexed _from,
    address indexed _to,
    uint256 _fee,
    uint256 _value,
    uint256 _nonce,
    bytes _calldata,
    bytes32 indexed _messageHash
);
```

### L2MessageService (L2)

L2 message service for cross-chain communication.

**Key Functions:**

```solidity
// Send message to L1
function sendMessage(
    address _to,
    uint256 _fee,
    bytes calldata _calldata
) external payable;

// Claim message from L1
function claimMessage(
    address _from,
    address _to,
    uint256 _fee,
    uint256 _value,
    address payable _feeRecipient,
    bytes calldata _calldata,
    uint256 _nonce
) external;

// Anchor L1 message hashes (called by L1_L2_MESSAGE_SETTER)
function anchorL1L2MessageHashes(
    bytes32[] calldata _messageHashes,
    uint256 _startingMessageNumber,
    uint256 _finalMessageNumber,
    bytes32 _finalRollingHash
) external;
```

### TokenBridge (L1 & L2)

ERC20 token bridging with beacon proxy pattern.

**Key Functions:**

```solidity
// Bridge token to other chain
function bridgeToken(
    address _token,
    uint256 _amount,
    address _recipient
) external payable;

// Bridge token with permit
function bridgeTokenWithPermit(
    address _token,
    uint256 _amount,
    address _recipient,
    PermitData calldata _permitData
) external payable;

// Complete bridging (called via message service)
function completeBridging(
    address _nativeToken,
    uint256 _amount,
    address _recipient,
    uint256 _chainId,
    bytes calldata _tokenMetadata
) external;
```

### PlonkVerifier

On-chain ZK proof verification.

```solidity
interface IPlonkVerifier {
    function verify(
        bytes calldata _proof,
        uint256[] calldata _publicInputs
    ) external view returns (bool);
}
```

## Deployment

Hardhat scripts live under `contracts/deploy/`. The canonical parameter and tag reference is **[contracts/docs/deployment/README.md](../../../contracts/docs/deployment/README.md)** in this repository.

**Optional browser signing:** set `HARDHAT_SIGNER_UI=true` to approve transactions in a local Next.js UI instead of putting `DEPLOYER_PRIVATE_KEY` in the environment. See [contracts/signer-ui/README.md](../../../contracts/signer-ui/README.md) and the “Browser wallet signing” section in the deployment README. To remove that stack entirely, see [contracts/docs/deployment/signer-ui-removal.md](../../../contracts/docs/deployment/signer-ui-removal.md).

### Local Development

```bash
# Deploy all contracts
make deploy-contracts

# Deploy L1 rollup only
make deploy-lineth-rollup-v6

# Deploy L2 message service
make deploy-l2messageservice

# Deploy token bridge (L1)
make deploy-token-bridge-l1

# Deploy token bridge (L2)
make deploy-token-bridge-l2
```

### Environment Variables

```bash
# L1 Deployment
DEPLOYER_PRIVATE_KEY=0x...
RPC_URL=http://localhost:8445
VERIFIER_CONTRACT_NAME=IntegrationTestTrueVerifier
INITIAL_L2_STATE_ROOT_HASH=0x...
L1_SECURITY_COUNCIL=0x...
LINETH_ROLLUP_OPERATORS=0x...,0x...

# L2 Deployment
PRIVATE_KEY=0x...
RPC_URL=http://localhost:8545
L2MSGSERVICE_SECURITY_COUNCIL=0x...
L2MSGSERVICE_L1L2_MESSAGE_SETTER=0x...
```

## Testing

```bash
cd contracts

# Compile
pnpm exec hardhat compile

# Run all tests
pnpm exec hardhat test

# Run specific test file
pnpm exec hardhat test test/hardhat/rollup/LinethRollup.ts

# Coverage
pnpm exec hardhat coverage
```

## Security Features

### Access Control

```solidity
// Role-based access
bytes32 public constant OPERATOR_ROLE = keccak256("OPERATOR_ROLE");
bytes32 public constant VERIFIER_SETTER_ROLE = keccak256("VERIFIER_SETTER_ROLE");
bytes32 public constant RATE_LIMIT_SETTER_ROLE = keccak256("RATE_LIMIT_SETTER_ROLE");
```

### Pause Functionality

```solidity
enum PauseType {
    UNUSED,
    GENERAL,
    L1_L2,
    L2_L1,
    BLOB_SUBMISSION,        // deprecated
    CALLDATA_SUBMISSION,    // deprecated
    FINALIZATION,
    INITIATE_TOKEN_BRIDGING,
    COMPLETE_TOKEN_BRIDGING,
    NATIVE_YIELD_STAKING,
    NATIVE_YIELD_UNSTAKING,
    NATIVE_YIELD_PERMISSIONLESS_ACTIONS,
    NATIVE_YIELD_REPORTING,
    STATE_DATA_SUBMISSION
}

function pauseByType(PauseType _pauseType) external;
function unPauseByType(PauseType _pauseType) external;
```

### Rate Limiting

```solidity
// Limit value transfer per period
uint256 public periodInSeconds = 86400; // 24 hours
uint256 public limitInWei;

function _addUsedAmount(uint256 _usedAmount) internal;
function _resetAmountUsedInPeriod() internal;
```

## Upgrade Pattern

All major contracts use OpenZeppelin's **Transparent Upgradeable Proxy** pattern:

```
┌──────────────────────────────────────────────────────────────────────┐
│                    TRANSPARENT PROXY PATTERN                         │
│                                                                      │
│  ┌──────────────────┐    ┌──────────────────┐    ┌───────────────┐  │
│  │ TransparentProxy │───▶│   ProxyAdmin     │───▶│   TimeLock    │  │
│  │                  │    │                  │    │               │  │
│  │  - delegatecall  │    │  - upgrade()     │    │  - schedule() │  │
│  │  - fallback()    │    │  - changeAdmin() │    │  - execute()  │  │
│  └────────┬─────────┘    └──────────────────┘    └───────────────┘  │
│           │                                                          │
│           │  delegatecall                                            │
│           ▼                                                          │
│  ┌──────────────────┐                                                │
│  │  Implementation  │                                                │
│  │  (LinethRollup)   │                                                │
│  │                  │                                                │
│  │  - Business logic│                                                │
│  │  - No upgrade fn │                                                │
│  └──────────────────┘                                                │
│                                                                      │
└──────────────────────────────────────────────────────────────────────┘
```

**Key characteristics:**
- **Admin separation**: Only the ProxyAdmin can call upgrade functions; regular users interact with the implementation
- **No upgrade logic in implementation**: Unlike UUPS, the upgrade logic lives in the proxy itself
- **TimeLock governance**: Upgrades are protected by a timelock for security

## Contract Addresses

### Mainnet

| Contract | Address |
|----------|---------|
| LinethRollup | `0xd19d4B5d358258f05D7B411E21A1460D11B0876F` |
| L2MessageService | `0x508Ca82Df566dCD1B0DE8296e70a96332cD644ec` |
| TokenBridge (L1) | `0x051F1D88f0aF5763fB888eC4378b4D8B29ea3319` |
| TokenBridge (L2) | `0x353012dc4a9A6cF55c941bADC267f82004A8ceB9` |

### Sepolia (Testnet)

| Contract | Address |
|----------|---------|
| LinethRollup | `0xb218f8a4bc926cf1ca7b3423c154a0d627bdb7e5` |
| L2MessageService | `0x971e727e956690b9957be6d51ec16e73acac83a7` |
