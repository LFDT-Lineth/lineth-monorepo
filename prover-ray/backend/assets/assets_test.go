package assets

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/sysinfo"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/gnark"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerate_DevPartialZig_DeterministicAndValid(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()

	m1, err := Generate(string(backend.ProverModeDevPartial), targets.Zig, dir1)
	require.NoError(t, err)
	m2, err := Generate(string(backend.ProverModeDevPartial), targets.Zig, dir2)
	require.NoError(t, err)
	assert.Equal(t, m1, m2)

	assertDirsIdentical(t, dir1, dir2)
	assertManifestMatchesDisk(t, dir1, m1)

	wantDigest, err := sysinfo.SystemDigest(string(backend.ProverModeDevPartial))
	require.NoError(t, err)
	assert.Equal(t, Schema, m1.Schema)
	assert.Equal(t, string(backend.ProverModeDevPartial), m1.Mode)
	assert.Equal(t, string(targets.Zig), m1.Target)
	assert.Empty(t, m1.Source)
	assert.Nil(t, m1.SRS)
	assert.Equal(t, wantDigest, m1.SystemDigest)
	require.Len(t, m1.Files, 1)
	assert.Equal(t, "dev-partial_zig.zig", m1.Files[0].Name)

	// Verify line 1 of the generated .zig file carries provingSystem and systemDigest.
	zigBytes, err := os.ReadFile(filepath.Join(dir1, m1.Files[0].Name))
	require.NoError(t, err)
	firstLine, _, _ := strings.Cut(string(zigBytes), "\n")
	assert.True(t, strings.HasPrefix(firstLine, "//"), "first line must be a Zig comment")
	assert.Contains(t, firstLine, m1.ProvingSystem)
	assert.Contains(t, firstLine, m1.SystemDigest)

	// Verify the JSON omits source, srs, and verifyingKeyHash for zig.
	rawJSON, err := os.ReadFile(filepath.Join(dir1, ManifestFileName(m1.Mode, targets.Zig)))
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(rawJSON, &doc))
	assert.NotContains(t, doc, "source")
	assert.NotContains(t, doc, "srs")
	assert.NotContains(t, doc, "verifyingKeyHash")
}

func TestGenerate_DevPartialGnark_DeterministicAndValid(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()

	m1, err := Generate(string(backend.ProverModeDevPartial), targets.Gnark, dir1)
	require.NoError(t, err)
	m2, err := Generate(string(backend.ProverModeDevPartial), targets.Gnark, dir2)
	require.NoError(t, err)
	assert.Equal(t, m1, m2)

	assertDirsIdentical(t, dir1, dir2)
	assertManifestMatchesDisk(t, dir1, m1)

	wantDigest, err := sysinfo.SystemDigest(string(backend.ProverModeDevPartial))
	require.NoError(t, err)
	assert.Equal(t, Schema, m1.Schema)
	assert.Equal(t, string(backend.ProverModeDevPartial), m1.Mode)
	assert.Equal(t, string(targets.Gnark), m1.Target)
	assert.Equal(t, SourceSetup, m1.Source)
	assert.Equal(t, wantDigest, m1.SystemDigest)
	require.NotNil(t, m1.SRS)
	assert.Equal(t, &SRSInfo{Unsafe: true}, m1.SRS)

	// JSON srs object has only {"unsafe": true}.
	rawJSON, err := os.ReadFile(filepath.Join(dir1, ManifestFileName(m1.Mode, targets.Gnark)))
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(rawJSON, &doc))
	assert.Equal(t, map[string]any{"unsafe": true}, doc["srs"])

	// All four files exist and deserialize cleanly with their manifest SHA-256s.
	require.Len(t, m1.Files, 4)
	byName := map[string]string{}
	for _, f := range m1.Files {
		byName[f.Name] = f.SHA256
	}
	ccsName, pkName, vkName, solName := GnarkFileNames(m1.Mode)
	_, err = gnark.ReadCircuit(filepath.Join(dir1, ccsName), byName[ccsName])
	require.NoError(t, err)
	_, err = gnark.ReadProvingKey(filepath.Join(dir1, pkName), byName[pkName])
	require.NoError(t, err)
	vk, err := gnark.ReadVerifyingKey(filepath.Join(dir1, vkName), byName[vkName])
	require.NoError(t, err)
	assert.Equal(t, gnark.VerifyingKeyHash(vk), m1.VerifyingKeyHash)
	assert.True(t, strings.HasPrefix(m1.VerifyingKeyHash, "0x"))
	assert.Len(t, m1.VerifyingKeyHash, 2+64)
	solBytes, err := os.ReadFile(filepath.Join(dir1, solName))
	require.NoError(t, err)
	assert.Contains(t, string(solBytes), "contract PlonkVerifier")
	assert.Contains(t, string(solBytes), "bytes32 public constant VERIFIER_HASH = "+m1.VerifyingKeyHash+";")
}

// TestGenerateForProfile_TestZig_Deterministic generates the zig assets of the
// real recursion root under profile.Test() twice into two temporary folders
// and compares every file byte-for-byte.
func TestGenerateForProfile_TestZig_Deterministic(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()

	m1, err := GenerateForProfile(profile.Test(), targets.Zig, dir1)
	require.NoError(t, err)
	m2, err := GenerateForProfile(profile.Test(), targets.Zig, dir2)
	require.NoError(t, err)
	assert.Equal(t, m1, m2)

	assertDirsIdentical(t, dir1, dir2)
	assertManifestMatchesDisk(t, dir1, m1)

	zigBytes, err := os.ReadFile(filepath.Join(dir1, ZigSystemFileName(profile.NameTest)))
	require.NoError(t, err)
	firstLine, _, _ := strings.Cut(string(zigBytes), "\n")
	assert.Contains(t, firstLine, m1.ProvingSystem)
	assert.Contains(t, firstLine, m1.SystemDigest)
	assert.Contains(t, string(zigBytes), "pub const system_0_spec")
}

func TestGenerate_FullGnark_NotImplemented(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "should-not-be-created")
	_, err := Generate(string(backend.ProverModeFull), targets.Gnark, dir)
	require.ErrorIs(t, err, backend.ErrNotImplemented)
	_, statErr := os.Stat(dir)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "a not-implemented call must not create the output dir")
}

func TestGenerate_RejectsInvalidInputs(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"", "test", "dev-mock", "dev-zkvm", "bogus"} {
		_, err := Generate(mode, targets.Zig, dir)
		require.Error(t, err, "mode %q must be rejected", mode)
	}
	_, err := Generate(string(backend.ProverModeDevPartial), targets.Target("unknown"), dir)
	require.Error(t, err)
	_, err = Generate(string(backend.ProverModeDevPartial), targets.Zig, "")
	require.Error(t, err)
}

func assertDirsIdentical(t *testing.T, dir1, dir2 string) {
	t.Helper()
	e1, err := os.ReadDir(dir1)
	require.NoError(t, err)
	e2, err := os.ReadDir(dir2)
	require.NoError(t, err)
	require.Len(t, e1, len(e2), "directories must contain the same number of files")
	for i := range e1 {
		require.Equal(t, e1[i].Name(), e2[i].Name())
		b1, err := os.ReadFile(filepath.Join(dir1, e1[i].Name()))
		require.NoError(t, err)
		b2, err := os.ReadFile(filepath.Join(dir2, e2[i].Name()))
		require.NoError(t, err)
		assert.Equal(t, b1, b2, "file %s must be byte-identical across runs", e1[i].Name())
	}
}

func assertManifestMatchesDisk(t *testing.T, dir string, m Manifest) {
	t.Helper()
	manifestName := ManifestFileName(m.Mode, targets.Target(m.Target))
	raw, err := os.ReadFile(filepath.Join(dir, manifestName))
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(string(raw), "\n"), "manifest JSON must end with LF")
	assert.NotContains(t, string(raw), "\r", "manifest JSON must use LF only")

	var decoded Manifest
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, m, decoded)

	for _, f := range m.Files {
		b, err := os.ReadFile(filepath.Join(dir, f.Name))
		require.NoError(t, err)
		sum := sha256.Sum256(b)
		assert.Equal(t, hex.EncodeToString(sum[:]), f.SHA256, "manifest sha256 must match %s", f.Name)
	}
}
