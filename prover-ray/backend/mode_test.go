package backend

import (
	"context"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew_DevMock_NeedsNoArtifacts(t *testing.T) {
	// dev-mock must construct with neither a circuit nor a guest ELF.
	c, err := New(Config{Mode: ProverModeDevMock})
	require.NoError(t, err)
	require.NotNil(t, c)
	assert.Equal(t, ProverModeDevMock, c.mode)
	assert.Nil(t, c.driver, "dev-mock builds no driver")
}

func TestNew_InvalidMode(t *testing.T) {
	_, err := New(Config{Mode: "bogus"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid prover mode")
}

func TestNew_EmptyModeDefaultsToFull(t *testing.T) {
	// Empty mode resolves to full, which needs a guests folder.
	_, err := New(Config{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `prover mode "full"`)
}

func TestProve_DevMock_ReturnsPlaceholder(t *testing.T) {
	c, err := New(Config{Mode: ProverModeDevMock})
	require.NoError(t, err)

	result := c.Prove(context.Background(), Job{ID: "job-1", StartBlock: 10, EndBlock: 14})
	assert.Equal(t, ResultStatusOK, result.Status)
	assert.Equal(t, "job-1", result.JobID)
	require.NoError(t, result.Err)
	assert.Equal(t, []byte("dev-proof:dev-mock"), result.ProofBytes)
	assert.Nil(t, result.GuestOutput, "dev-mock runs no guest")
}

// TestProve_DevMock_AggregationEndBlock checks that dev-mock sets the end block
// of an aggregation job in the aggregation public inputs, which an aggregation
// response carries.
func TestProve_DevMock_AggregationEndBlock(t *testing.T) {
	c, err := New(Config{Mode: ProverModeDevMock})
	require.NoError(t, err)

	result := c.Prove(context.Background(),
		Job{ID: "aggregation", Type: ProofTypeRollupAggregation, StartBlock: 10, EndBlock: 18})
	require.NoError(t, result.Err)
	assert.Equal(t, AggregationPublicInputs{EndBlockNumber: 18}, result.AggregationPublicInputs,
		"only the end block is set; other public inputs stay zero")
}

func TestProve_DevMock_VerifierHash(t *testing.T) {
	c, err := New(Config{Mode: ProverModeDevMock})
	require.NoError(t, err)

	aggregation := c.Prove(context.Background(),
		Job{ID: "verifier-hash", Type: ProofTypeRollupAggregation, StartBlock: 10, EndBlock: 18})
	require.NoError(t, aggregation.Err)
	assert.Equal(t, "3237efc3aaad595f60e11f44d1c7316fd4c7281fd509045eecacf1cdf131ff46",
		hex.EncodeToString(aggregation.VerifierHash[:]), `keccak256("IntegrationTestTrueVerifier")`)

	execution := c.Prove(context.Background(), Job{ID: "execution", Type: ProofTypeL2Execution})
	require.NoError(t, execution.Err)
	assert.Zero(t, execution.VerifierHash, "only an aggregation proof is verified on L1")
}

func TestProverMode_Helpers(t *testing.T) {
	assert.True(t, ProverModeDevMock.IsDev())
	assert.True(t, ProverModeDevZkVM.IsDev())
	assert.False(t, ProverModeFull.IsDev())
	assert.True(t, ProverModeDevPartial.IsDev(), "dev-partial returns a devmode proof, not a real one")
	assert.Equal(t, "dev-partial", string(ProverModeDevPartial))
	assert.False(t, ProverMode("partial").Valid(), "partial is now dev-partial")

	assert.False(t, ProverModeDevMock.needsArtifacts())
	assert.True(t, ProverModeFull.needsArtifacts())

	assert.True(t, ProverModeFull.Valid())
	assert.False(t, ProverMode("nope").Valid())
}
