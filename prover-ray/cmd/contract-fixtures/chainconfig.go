package main

import "math/big"

// chainConfigurationParameter is the L1 verifier constructor's
// IPlonkVerifier.ChainConfigurationParameter.
type chainConfigurationParameter struct {
	Value hash32 `json:"value"`
	Name  string `json:"name"`
}

// parameters are the verifier's chain-configuration parameters: one 32-byte
// word per field, the two numbers then the seven addresses, in the order of
// rollup_spec block.ChainConfig.hash.
func (c ChainConfig) parameters() []chainConfigurationParameter {
	word := func(v uint64) hash32 {
		var w hash32
		new(big.Int).SetUint64(v).FillBytes(w[:])
		return w
	}
	addr := func(a address) hash32 {
		var w hash32
		copy(w[12:], a[:])
		return w
	}
	return []chainConfigurationParameter{
		{word(c.ChainID), "chainId"},
		{word(c.BaseFee), "baseFee"},
		{addr(c.Coinbase), "coinbase"},
		{addr(c.L2MessageService), "l2MessageServiceAddress"},
		{addr(c.Deposit), "deposit"},
		{addr(c.WithdrawalRequest), "withdrawalRequest"},
		{addr(c.ConsolidationRequest), "consolidationRequest"},
		{addr(c.BuilderDepositRequest), "builderDepositRequest"},
		{addr(c.BuilderExitRequest), "builderExitRequest"},
	}
}

// hash is rollup_spec block.ChainConfig.hash, the dynamicChainConfigHash the
// guests bind and the verifier computes from its parameters: keccak256 over
// the parameter words in order.
func (c ChainConfig) hash() hash32 {
	params := c.parameters()
	words := make([][]byte, len(params))
	for i := range params {
		words[i] = params[i].Value[:]
	}
	return keccak256(words...)
}
