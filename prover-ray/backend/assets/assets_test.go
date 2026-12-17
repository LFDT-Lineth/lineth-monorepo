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
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/sysinfo"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/gnark"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/consensys/gnark-crypto/ecc/bn254/kzg"
	"github.com/consensys/gnark/test/unsafekzg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerate_DevPartialZig_DeterministicAndValid(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()

	m1, err := Generate(string(backend.ProverModeDevPartial), targets.Zig, dir1, GenerateOptions{})
	require.NoError(t, err)
	m2, err := Generate(string(backend.ProverModeDevPartial), targets.Zig, dir2, GenerateOptions{})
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

	m1, err := Generate(string(backend.ProverModeDevPartial), targets.Gnark, dir1, GenerateOptions{})
	require.NoError(t, err)
	m2, err := Generate(string(backend.ProverModeDevPartial), targets.Gnark, dir2, GenerateOptions{})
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

	m1, err := GenerateForProfile(profile.Test(), targets.Zig, dir1, GenerateOptions{})
	require.NoError(t, err)
	m2, err := GenerateForProfile(profile.Test(), targets.Zig, dir2, GenerateOptions{})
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

func TestGenerate_FullGnark_FlagValidation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "should-not-be-created")
	dummyFile := filepath.Join(t.TempDir(), "dummy.srs")
	require.NoError(t, os.WriteFile(dummyFile, []byte("not-a-real-srs"), 0o600))
	sum := sha256.Sum256([]byte("not-a-real-srs"))
	goodHash := hex.EncodeToString(sum[:])
	badHash := strings.Repeat("0", 64)

	cases := map[string]struct {
		mode   string
		target targets.Target
		opts   GenerateOptions
		want   string
	}{
		"missing srs and proving-key": {
			mode: string(backend.ProverModeFull), target: targets.Gnark,
			want: "--srs or --proving-key is required",
		},
		"both srs and proving-key": {
			mode: string(backend.ProverModeFull), target: targets.Gnark,
			opts: GenerateOptions{SRSPath: dummyFile, SRSSHA256: goodHash, ProvingKeyPath: dummyFile},
			want: "mutually exclusive",
		},
		"srs without sha256": {
			mode: string(backend.ProverModeFull), target: targets.Gnark,
			opts: GenerateOptions{SRSPath: dummyFile},
			want: "--srs and --srs-sha256 must both be set",
		},
		"lagrange without sha256": {
			mode: string(backend.ProverModeFull), target: targets.Gnark,
			opts: GenerateOptions{SRSPath: dummyFile, SRSSHA256: goodHash, SRSLagrangePath: dummyFile},
			want: "--srs-lagrange and --srs-lagrange-sha256 must be set together",
		},
		"canonical srs sha256 mismatch before use": {
			mode: string(backend.ProverModeFull), target: targets.Gnark,
			opts: GenerateOptions{SRSPath: dummyFile, SRSSHA256: badHash},
			want: "sha256 mismatch",
		},
		"lagrange srs sha256 mismatch before use": {
			mode: string(backend.ProverModeFull), target: targets.Gnark,
			opts: GenerateOptions{SRSPath: dummyFile, SRSSHA256: goodHash, SRSLagrangePath: dummyFile, SRSLagrangeSHA256: badHash},
			want: "sha256 mismatch",
		},
		"srs rejected for zig": {
			mode: string(backend.ProverModeFull), target: targets.Zig,
			opts: GenerateOptions{SRSPath: dummyFile, SRSSHA256: goodHash},
			want: "only valid for --target gnark --mode full",
		},
		"srs rejected for dev-partial gnark": {
			mode: string(backend.ProverModeDevPartial), target: targets.Gnark,
			opts: GenerateOptions{SRSPath: dummyFile, SRSSHA256: goodHash},
			want: "not accepted for --mode dev-partial",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Generate(tc.mode, tc.target, dir, tc.opts)
			require.ErrorContains(t, err, tc.want)
			_, statErr := os.Stat(dir)
			assert.ErrorIs(t, statErr, os.ErrNotExist, "a failed call must not create the output dir")
		})
	}
}

func TestGenerate_FullGnark_FromProvingKey(t *testing.T) {
	// Generate a valid proving key (devmode circuit is a valid BN254 PLONK PK)
	// and feed it to --proving-key for mode full: only .vk and _verifier.sol
	// must be emitted, with source="proving-key" and no srs field.
	srcDir := t.TempDir()
	srcManifest, err := Generate(string(backend.ProverModeDevPartial), targets.Gnark, srcDir, GenerateOptions{})
	require.NoError(t, err)
	_, srcPKName, srcVKName, srcSolName := GnarkFileNames(string(backend.ProverModeDevPartial))

	outDir1, outDir2 := t.TempDir(), t.TempDir()
	opts := GenerateOptions{ProvingKeyPath: filepath.Join(srcDir, srcPKName)}
	m1, err := Generate(string(backend.ProverModeFull), targets.Gnark, outDir1, opts)
	require.NoError(t, err)
	m2, err := Generate(string(backend.ProverModeFull), targets.Gnark, outDir2, opts)
	require.NoError(t, err)
	assert.Equal(t, m1, m2)
	assertDirsIdentical(t, outDir1, outDir2)
	assertManifestMatchesDisk(t, outDir1, m1)

	assert.Equal(t, SourceProvingKey, m1.Source)
	assert.Equal(t, srcManifest.VerifyingKeyHash, m1.VerifyingKeyHash)
	assert.Nil(t, m1.SRS)
	require.Len(t, m1.Files, 2)
	_, _, fullVKName, fullSolName := GnarkFileNames(string(backend.ProverModeFull))
	assert.Equal(t, fullVKName, m1.Files[0].Name)
	assert.Equal(t, fullSolName, m1.Files[1].Name)

	// Derived .vk and _verifier.sol must match the original setup's bytes.
	wantVK, err := os.ReadFile(filepath.Join(srcDir, srcVKName))
	require.NoError(t, err)
	gotVK, err := os.ReadFile(filepath.Join(outDir1, fullVKName))
	require.NoError(t, err)
	assert.Equal(t, wantVK, gotVK)

	wantSol, err := os.ReadFile(filepath.Join(srcDir, srcSolName))
	require.NoError(t, err)
	gotSol, err := os.ReadFile(filepath.Join(outDir1, fullSolName))
	require.NoError(t, err)
	assert.Equal(t, wantSol, gotSol)
	assert.Contains(t, string(gotSol), "bytes32 public constant VERIFIER_HASH = "+m1.VerifyingKeyHash+";")

	// Confirm the manifest JSON omits "srs".
	rawJSON, err := os.ReadFile(filepath.Join(outDir1, ManifestFileName(string(backend.ProverModeFull), targets.Gnark)))
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(rawJSON, &doc))
	assert.NotContains(t, doc, "srs")
	assert.Equal(t, SourceProvingKey, doc["source"])
}

func TestGenerate_FullGnark_WithSRS_BothAndDerivedLagrange(t *testing.T) {
	if testing.Short() {
		t.Skip("PLONK wrapper setup on stand-in system")
	}
	sys, err := devmode.NewSystem(compilers.ConfigurePCS(
		pcs.WithFRINumQueries(1),
		pcs.WithOptimalMerkleCap(),
	))
	require.NoError(t, err)
	ccs, err := gnark.Compile(sys)
	require.NoError(t, err)
	srs, srsLagrange, err := unsafekzg.NewSRS(ccs, unsafekzg.WithToxicSeed([]byte("assets-full-gnark-test")))
	require.NoError(t, err)

	srsDir := t.TempDir()
	canPath := filepath.Join(srsDir, "canonical.srs")
	lagPath := filepath.Join(srsDir, "lagrange.srs")
	canHash := writeSRSDump(t, canPath, srs.(*kzg.SRS))
	lagHash := writeSRSDump(t, lagPath, srsLagrange.(*kzg.SRS))

	prof := profile.Test()
	bi := sysinfo.CurrentBuildInfo()
	digest, err := sysinfo.SystemDigestForProfile(prof)
	require.NoError(t, err)

	// 1. Canonical + Lagrange supplied.
	bothDir := t.TempDir()
	mBoth, err := generateFullGnark(prof, bi.Version, digest, bothDir, GenerateOptions{
		SRSPath:           canPath,
		SRSSHA256:         canHash,
		SRSLagrangePath:   lagPath,
		SRSLagrangeSHA256: lagHash,
	}, sys)
	require.NoError(t, err)
	mBoth, err = writeManifest(mBoth, bothDir, prof.Name, targets.Gnark)
	require.NoError(t, err)
	assertManifestMatchesDisk(t, bothDir, mBoth)
	require.NotNil(t, mBoth.SRS)
	require.NotNil(t, mBoth.SRS.LagrangeDerived)
	assert.False(t, *mBoth.SRS.LagrangeDerived)
	assert.False(t, mBoth.SRS.Unsafe)
	assert.Equal(t, canHash, mBoth.SRS.CanonicalSHA256)
	assert.Equal(t, lagHash, mBoth.SRS.LagrangeSHA256)

	// 2. Canonical only (Lagrange derived).
	derivedDir := t.TempDir()
	mDerived, err := generateFullGnark(prof, bi.Version, digest, derivedDir, GenerateOptions{
		SRSPath:   canPath,
		SRSSHA256: canHash,
	}, sys)
	require.NoError(t, err)
	mDerived, err = writeManifest(mDerived, derivedDir, prof.Name, targets.Gnark)
	require.NoError(t, err)
	assertManifestMatchesDisk(t, derivedDir, mDerived)
	require.NotNil(t, mDerived.SRS)
	require.NotNil(t, mDerived.SRS.LagrangeDerived)
	assert.True(t, *mDerived.SRS.LagrangeDerived)
	assert.False(t, mDerived.SRS.Unsafe)
	assert.Equal(t, canHash, mDerived.SRS.CanonicalSHA256)
	assert.Empty(t, mDerived.SRS.LagrangeSHA256)

	// Both produce byte-identical .ccs, .pk, .vk, _verifier.sol, and verifyingKeyHash.
	assert.Equal(t, mBoth.Files, mDerived.Files)
	assert.Equal(t, mBoth.VerifyingKeyHash, mDerived.VerifyingKeyHash)
	assert.True(t, strings.HasPrefix(mBoth.VerifyingKeyHash, "0x"))
	assert.Len(t, mBoth.VerifyingKeyHash, 2+64)
	_, _, _, testSolName := GnarkFileNames(prof.Name)
	solBytes, err := os.ReadFile(filepath.Join(bothDir, testSolName))
	require.NoError(t, err)
	assert.Contains(t, string(solBytes), "bytes32 public constant VERIFIER_HASH = "+mBoth.VerifyingKeyHash+";")

	// And VerifyGnarkDirForProfile / LoadGnarkDirForProfile succeed on both.
	_, err = VerifyGnarkDirForProfile(bothDir, prof)
	require.NoError(t, err)
	loaded, err := LoadGnarkDirForProfile(derivedDir, prof)
	require.NoError(t, err)
	assert.NotNil(t, loaded.CCS)
	assert.NotNil(t, loaded.PK)
}

func writeSRSDump(t *testing.T, path string, srs *kzg.SRS) string {
	t.Helper()
	f, err := os.Create(path) //nolint:gosec // test path
	require.NoError(t, err)
	require.NoError(t, srs.WriteDump(f))
	require.NoError(t, f.Close())
	b, err := os.ReadFile(path) //nolint:gosec // test path
	require.NoError(t, err)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestGenerate_RejectsInvalidInputs(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"", "test", "dev-mock", "dev-zkvm", "bogus"} {
		_, err := Generate(mode, targets.Zig, dir, GenerateOptions{})
		require.Error(t, err, "mode %q must be rejected", mode)
	}
	_, err := Generate(string(backend.ProverModeDevPartial), targets.Target("unknown"), dir, GenerateOptions{})
	require.Error(t, err)
	_, err = Generate(string(backend.ProverModeDevPartial), targets.Zig, "", GenerateOptions{})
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
