package assets

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/sysinfo"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/gnark"
	"github.com/consensys/gnark/backend/plonk"
	"github.com/consensys/gnark/constraint"
)

// LoadedGnarkAssets holds the verified manifest and deserialized PLONK
// constraint system and proving key loaded from an assets directory.
type LoadedGnarkAssets struct {
	Manifest Manifest
	CCS      constraint.ConstraintSystem
	PK       plonk.ProvingKey
}

// VerifyGnarkDir validates `<assetsDir>/<mode>_gnark.json` (schema, mode,
// target, source, systemDigest, and non-unsafe SRS in full mode) and verifies
// the SHA-256 digests of `<mode>_gnark.ccs` and `<mode>_gnark.pk` on disk.
// Every error names the offending file path.
func VerifyGnarkDir(assetsDir, mode string) (Manifest, error) {
	prof, err := profile.ForMode(mode)
	if err != nil {
		return Manifest{}, err
	}
	return VerifyGnarkDirForProfile(assetsDir, prof)
}

// VerifyGnarkDirForProfile is the profile-parameterized variant of
// [VerifyGnarkDir] for Go callers and tests.
type resolvedGnarkManifest struct {
	manifest     Manifest
	manifestPath string
	ccsPath      string
	ccsHash      string
	pkPath       string
	pkHash       string
}

func VerifyGnarkDirForProfile(assetsDir string, prof profile.SystemProfile) (Manifest, error) {
	resolved, err := readAndValidateGnarkManifest(assetsDir, prof)
	if err != nil {
		return Manifest{}, err
	}
	if err := gnark.VerifyFileSHA256(resolved.ccsPath, resolved.ccsHash); err != nil {
		return Manifest{}, err
	}
	if err := gnark.VerifyFileSHA256(resolved.pkPath, resolved.pkHash); err != nil {
		return Manifest{}, err
	}
	return resolved.manifest, nil
}

// LoadGnarkDir validates `<assetsDir>/<mode>_gnark.json` and loads
// `<mode>_gnark.ccs` and `<mode>_gnark.pk` while checking their SHA-256
// digests in the same streaming read pass. Every error names the offending
// file path.
func LoadGnarkDir(assetsDir, mode string) (*LoadedGnarkAssets, error) {
	prof, err := profile.ForMode(mode)
	if err != nil {
		return nil, err
	}
	return LoadGnarkDirForProfile(assetsDir, prof)
}

// LoadGnarkDirForProfile is the profile-parameterized variant of
// [LoadGnarkDir] for Go callers and tests.
func LoadGnarkDirForProfile(assetsDir string, prof profile.SystemProfile) (*LoadedGnarkAssets, error) {
	resolved, err := readAndValidateGnarkManifest(assetsDir, prof)
	if err != nil {
		return nil, err
	}
	ccs, err := gnark.ReadCircuit(resolved.ccsPath, resolved.ccsHash)
	if err != nil {
		return nil, err
	}
	pk, err := gnark.ReadProvingKey(resolved.pkPath, resolved.pkHash)
	if err != nil {
		return nil, err
	}
	vk, err := gnark.VerifyingKeyFromProvingKey(pk)
	if err != nil {
		return nil, fmt.Errorf("extracting verifying key from %q: %w", resolved.pkPath, err)
	}
	if got := gnark.VerifyingKeyHash(vk); got != resolved.manifest.VerifyingKeyHash {
		return nil, fmt.Errorf(
			"asset manifest %q: verifyingKeyHash %q does not match proving key %q (%q)",
			resolved.manifestPath, resolved.manifest.VerifyingKeyHash, resolved.pkPath, got,
		)
	}
	return &LoadedGnarkAssets{
		Manifest: resolved.manifest,
		CCS:      ccs,
		PK:       pk,
	}, nil
}

func readAndValidateGnarkManifest(assetsDir string, prof profile.SystemProfile) (resolvedGnarkManifest, error) {
	if assetsDir == "" {
		return resolvedGnarkManifest{}, fmt.Errorf("assets directory must be set")
	}
	if err := prof.Validate(); err != nil {
		return resolvedGnarkManifest{}, fmt.Errorf("invalid system profile: %w", err)
	}

	manifestPath := filepath.Join(assetsDir, ManifestFileName(prof.Name, targets.Gnark))
	raw, err := os.ReadFile(manifestPath) //nolint:gosec // G703: caller-supplied assets dir
	if err != nil {
		return resolvedGnarkManifest{}, fmt.Errorf("reading asset manifest %q: %w", manifestPath, err)
	}
	var manifest Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return resolvedGnarkManifest{}, fmt.Errorf("parsing asset manifest %q: %w", manifestPath, err)
	}

	if manifest.Schema != Schema {
		return resolvedGnarkManifest{}, fmt.Errorf(
			"asset manifest %q: schema %q, want %q", manifestPath, manifest.Schema, Schema,
		)
	}
	if manifest.Mode != prof.Name {
		return resolvedGnarkManifest{}, fmt.Errorf(
			"asset manifest %q: mode %q, want %q", manifestPath, manifest.Mode, prof.Name,
		)
	}
	if manifest.Target != string(targets.Gnark) {
		return resolvedGnarkManifest{}, fmt.Errorf(
			"asset manifest %q: target %q, want %q", manifestPath, manifest.Target, targets.Gnark,
		)
	}
	if manifest.Source != SourceSetup {
		return resolvedGnarkManifest{}, fmt.Errorf(
			"asset manifest %q: source %q cannot be used for proving (want %q)",
			manifestPath, manifest.Source, SourceSetup,
		)
	}

	wantDigest, err := sysinfo.SystemDigestForProfile(prof)
	if err != nil {
		return resolvedGnarkManifest{}, err
	}
	if manifest.SystemDigest != wantDigest {
		return resolvedGnarkManifest{}, fmt.Errorf(
			"asset manifest %q: systemDigest %q does not match binary %q",
			manifestPath, manifest.SystemDigest, wantDigest,
		)
	}

	if err := validateVerifyingKeyHash(manifestPath, manifest.VerifyingKeyHash); err != nil {
		return resolvedGnarkManifest{}, err
	}

	if prof.Name == string(backend.ProverModeFull) && (manifest.SRS == nil || manifest.SRS.Unsafe) {
		return resolvedGnarkManifest{}, fmt.Errorf(
			"asset manifest %q: full mode refuses unsafe or missing SRS metadata", manifestPath,
		)
	}

	ccsName, pkName, _, _ := GnarkFileNames(prof.Name)
	byName := make(map[string]string, len(manifest.Files))
	for _, f := range manifest.Files {
		byName[f.Name] = f.SHA256
	}

	ccsHash, err := lookupAssetHash(manifestPath, byName, ccsName)
	if err != nil {
		return resolvedGnarkManifest{}, err
	}
	pkHash, err := lookupAssetHash(manifestPath, byName, pkName)
	if err != nil {
		return resolvedGnarkManifest{}, err
	}

	return resolvedGnarkManifest{
		manifest:     manifest,
		manifestPath: manifestPath,
		ccsPath:      filepath.Join(assetsDir, ccsName),
		ccsHash:      ccsHash,
		pkPath:       filepath.Join(assetsDir, pkName),
		pkHash:       pkHash,
	}, nil
}

func validateVerifyingKeyHash(manifestPath, raw string) error {
	if raw == "" {
		return fmt.Errorf("asset manifest %q: missing verifyingKeyHash", manifestPath)
	}
	hexPart, ok := strings.CutPrefix(raw, "0x")
	if !ok {
		return fmt.Errorf("asset manifest %q: invalid verifyingKeyHash %q: must start with 0x", manifestPath, raw)
	}
	norm, err := gnark.NormalizeSHA256Hex(hexPart)
	if err != nil || norm != hexPart {
		return fmt.Errorf(
			"asset manifest %q: invalid verifyingKeyHash %q: want 0x followed by 64 lowercase hex chars",
			manifestPath, raw,
		)
	}
	return nil
}

func lookupAssetHash(manifestPath string, byName map[string]string, fileName string) (string, error) {
	raw, ok := byName[fileName]
	if !ok || raw == "" {
		return "", fmt.Errorf("asset manifest %q: missing sha256 entry for %q", manifestPath, fileName)
	}
	norm, err := gnark.NormalizeSHA256Hex(raw)
	if err != nil {
		return "", fmt.Errorf("asset manifest %q: invalid sha256 for %q: %w", manifestPath, fileName, err)
	}
	return norm, nil
}
