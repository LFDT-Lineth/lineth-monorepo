package assets

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/sysinfo"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyAndLoadGnarkDir_DevPartial_HappyPath(t *testing.T) {
	dir := t.TempDir()
	mode := string(backend.ProverModeDevPartial)
	want, err := Generate(mode, targets.Gnark, dir, GenerateOptions{})
	require.NoError(t, err)

	got, err := VerifyGnarkDir(dir, mode)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	loaded, err := LoadGnarkDir(dir, mode)
	require.NoError(t, err)
	assert.Equal(t, want, loaded.Manifest)
	assert.NotNil(t, loaded.CCS)
	assert.NotNil(t, loaded.PK)
}

func TestVerifyAndLoadGnarkDir_FailureCasesNameOffendingFile(t *testing.T) {
	mode := string(backend.ProverModeDevPartial)
	manifestName := ManifestFileName(mode, targets.Gnark)
	ccsName, pkName, _, _ := GnarkFileNames(mode)

	setupCopy := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		_, err := Generate(mode, targets.Gnark, dir, GenerateOptions{})
		require.NoError(t, err)
		return dir
	}

	editManifest := func(t *testing.T, dir string, fn func(*Manifest)) string {
		t.Helper()
		p := filepath.Join(dir, manifestName)
		raw, err := os.ReadFile(p)
		require.NoError(t, err)
		var m Manifest
		require.NoError(t, json.Unmarshal(raw, &m))
		fn(&m)
		out, err := json.Marshal(m)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p, out, 0o600))
		return p
	}

	t.Run("missing manifest", func(t *testing.T) {
		dir := t.TempDir()
		wantPath := filepath.Join(dir, manifestName)
		_, err := VerifyGnarkDir(dir, mode)
		require.ErrorContains(t, err, wantPath)
		_, err = LoadGnarkDir(dir, mode)
		require.ErrorContains(t, err, wantPath)
	})

	t.Run("corrupt manifest json", func(t *testing.T) {
		dir := setupCopy(t)
		p := filepath.Join(dir, manifestName)
		require.NoError(t, os.WriteFile(p, []byte("{bad-json"), 0o600))
		_, err := VerifyGnarkDir(dir, mode)
		require.ErrorContains(t, err, p)
		_, err = LoadGnarkDir(dir, mode)
		require.ErrorContains(t, err, p)
	})

	t.Run("wrong systemDigest", func(t *testing.T) {
		dir := setupCopy(t)
		p := editManifest(t, dir, func(m *Manifest) {
			m.SystemDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
		})
		_, err := VerifyGnarkDir(dir, mode)
		require.ErrorContains(t, err, p)
		require.ErrorContains(t, err, "systemDigest")
		_, err = LoadGnarkDir(dir, mode)
		require.ErrorContains(t, err, p)
	})

	t.Run("proving-key manifest rejected for proving", func(t *testing.T) {
		dir := setupCopy(t)
		p := editManifest(t, dir, func(m *Manifest) {
			m.Source = SourceProvingKey
		})
		_, err := VerifyGnarkDir(dir, mode)
		require.ErrorContains(t, err, p)
		require.ErrorContains(t, err, SourceProvingKey)
	})

	t.Run("full mode rejects unsafe SRS manifest", func(t *testing.T) {
		dir := t.TempDir()
		fullMode := string(backend.ProverModeFull)
		// Create a dev-partial asset set, then rewrite as full_gnark.json with unsafe SRS.
		_, err := Generate(mode, targets.Gnark, dir, GenerateOptions{})
		require.NoError(t, err)
		raw, err := os.ReadFile(filepath.Join(dir, manifestName))
		require.NoError(t, err)
		var m Manifest
		require.NoError(t, json.Unmarshal(raw, &m))
		m.Mode = fullMode
		// Give it full's real systemDigest so the unsafe-SRS check specifically triggers.
		fullProf := profile.Full()
		fullManifestPath := filepath.Join(dir, ManifestFileName(fullMode, targets.Gnark))
		// Reuse VerifyGnarkDirForProfile's digest check by fetching full digest.
		m.SystemDigest = mustSystemDigest(t, fullProf)
		out, err := json.Marshal(m)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(fullManifestPath, out, 0o600))

		_, err = VerifyGnarkDir(dir, fullMode)
		require.ErrorContains(t, err, fullManifestPath)
		require.ErrorContains(t, err, "unsafe")
	})

	t.Run("tampered ccs file names ccs path", func(t *testing.T) {
		dir := setupCopy(t)
		ccsPath := filepath.Join(dir, ccsName)
		raw, err := os.ReadFile(ccsPath)
		require.NoError(t, err)
		raw[0] ^= 0xff
		require.NoError(t, os.WriteFile(ccsPath, raw, 0o600)) //nolint:gosec // G703: test-controlled path

		_, err = VerifyGnarkDir(dir, mode)
		require.ErrorContains(t, err, ccsPath)
		require.ErrorContains(t, err, "sha256 mismatch")

		_, err = LoadGnarkDir(dir, mode)
		require.ErrorContains(t, err, ccsPath)
		require.ErrorContains(t, err, "sha256 mismatch")
	})

	t.Run("tampered pk file names pk path", func(t *testing.T) {
		dir := setupCopy(t)
		pkPath := filepath.Join(dir, pkName)
		raw, err := os.ReadFile(pkPath)
		require.NoError(t, err)
		raw[len(raw)-1] ^= 0xff
		require.NoError(t, os.WriteFile(pkPath, raw, 0o600)) //nolint:gosec // G703: test-controlled path

		_, err = VerifyGnarkDir(dir, mode)
		require.ErrorContains(t, err, pkPath)
		require.ErrorContains(t, err, "sha256 mismatch")

		_, err = LoadGnarkDir(dir, mode)
		require.ErrorContains(t, err, pkPath)
		require.ErrorContains(t, err, "sha256 mismatch")
	})

	t.Run("missing pk file names pk path", func(t *testing.T) {
		dir := setupCopy(t)
		pkPath := filepath.Join(dir, pkName)
		require.NoError(t, os.Remove(pkPath))

		_, err := VerifyGnarkDir(dir, mode)
		require.ErrorContains(t, err, pkPath)
		_, err = LoadGnarkDir(dir, mode)
		require.ErrorContains(t, err, pkPath)
	})

	t.Run("missing or malformed verifyingKeyHash rejected", func(t *testing.T) {
		dir := setupCopy(t)
		p := editManifest(t, dir, func(m *Manifest) {
			m.VerifyingKeyHash = ""
		})
		_, err := VerifyGnarkDir(dir, mode)
		require.ErrorContains(t, err, p)
		require.ErrorContains(t, err, "verifyingKeyHash")

		p = editManifest(t, dir, func(m *Manifest) {
			m.VerifyingKeyHash = "0xABCDEF"
		})
		_, err = VerifyGnarkDir(dir, mode)
		require.ErrorContains(t, err, p)
		require.ErrorContains(t, err, "verifyingKeyHash")
	})

	t.Run("mismatched verifyingKeyHash rejected on load", func(t *testing.T) {
		dir := setupCopy(t)
		pkPath := filepath.Join(dir, pkName)
		p := editManifest(t, dir, func(m *Manifest) {
			m.VerifyingKeyHash = "0x0000000000000000000000000000000000000000000000000000000000000000"
		})
		_, err := LoadGnarkDir(dir, mode)
		require.ErrorContains(t, err, p)
		require.ErrorContains(t, err, pkPath)
		require.ErrorContains(t, err, "verifyingKeyHash")
	})
}

func mustSystemDigest(t *testing.T, prof profile.SystemProfile) string {
	t.Helper()
	d, err := sysinfo.SystemDigestForProfile(prof)
	require.NoError(t, err)
	return d
}
