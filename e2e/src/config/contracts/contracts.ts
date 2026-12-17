import { type Abi, type Address, type Client, type Transport, type Chain, type Account, getContract } from "viem";

import {
  BridgedTokenAbi,
  DummyContractAbi,
  ForcedTransactionGatewayMimcAbi,
  L2MessageServiceV1Abi,
  LinethRollupV8Abi,
  LinethRollupV9Abi,
  LineaSequencerUptimeFeedAbi,
  OpcodeTesterAbi,
  ProxyAdminAbi,
  SparseMerkleProofAbi,
  TestContractAbi,
  TestERC20Abi,
  TokenBridgeV1_1Abi,
} from "../../generated";

function createContractGetter<const TAbi extends Abi>(abi: TAbi) {
  return <
    transport extends Transport = Transport,
    chain extends Chain | undefined = Chain | undefined,
    account extends Account | undefined = Account | undefined,
  >(
    client: Client<transport, chain, account>,
    address: Address,
  ) => getContract({ abi, address, client });
}

export const getLinethRollupContract = createContractGetter(LinethRollupV8Abi);
// The RISC-V stack deploys LinethRollup V9, which finalizes L2 block hashes.
export const getLinethRollupV9Contract = createContractGetter(LinethRollupV9Abi);
export const getLinethRollupProxyAdminContract = createContractGetter(ProxyAdminAbi);
export const getTestERC20Contract = createContractGetter(TestERC20Abi);
export const getTokenBridgeContract = createContractGetter(TokenBridgeV1_1Abi);
export const getDummyContract = createContractGetter(DummyContractAbi);
export const getL2MessageServiceContract = createContractGetter(L2MessageServiceV1Abi);
export const getSparseMerkleProofContract = createContractGetter(SparseMerkleProofAbi);
export const getLineaSequencerUpTimeFeedContract = createContractGetter(LineaSequencerUptimeFeedAbi);
export const getOpcodeTesterContract = createContractGetter(OpcodeTesterAbi);
export const getTestContract = createContractGetter(TestContractAbi);
export const getBridgedTokenContract = createContractGetter(BridgedTokenAbi);
// The e2e stack deploys the V8 contracts (deploy-lineth-rollup-v8), whose gateway is the legacy Mimc-linked build:
// its transaction struct carries an access list. Switch to ForcedTransactionGatewayAbi (10-field struct, no access
// list) together with the stack's move to LinethRollup V9.
export const getForcedTransactionGatewayContract = createContractGetter(ForcedTransactionGatewayMimcAbi);
