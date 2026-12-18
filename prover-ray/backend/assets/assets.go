// Package assets generates and describes verifier assets emitted by
// `prover generate-verifier-assets`.
package assets

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/sysinfo"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/gnark"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/zig"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
)

// Schema is the canonical manifest schema identifier (`lineth.prover.assets/v1`).
const Schema = "lineth.prover.assets/v1"

// Source values recorded in gnark asset manifests.
const (
	SourceSetup      = "setup"
	SourceProvingKey = "proving-key"
)

// Manifest is the canonical JSON document (`<mode>_<target>.json`) describing
// the verifier assets produced for one (mode, target) pair.
type Manifest struct {
	Schema           string      `json:"schema"`
	ProvingSystem    string      `json:"provingSystem"`
	Mode             string      `json:"mode"`
	Target           string      `json:"target"`
	Source           string      `json:"source,omitempty"`
	SystemDigest     string      `json:"systemDigest"`
	VerifyingKeyHash string      `json:"verifyingKeyHash,omitempty"`
	SRS              *SRSInfo    `json:"srs,omitempty"`
	Files            []FileEntry `json:"files"`
}

// SRSInfo records the KZG SRS provenance for gnark assets.
type SRSInfo struct {
	CanonicalSHA256 string `json:"canonicalSha256,omitempty"`
	LagrangeSHA256  string `json:"lagrangeSha256,omitempty"`
	LagrangeDerived *bool  `json:"lagrangeDerived,omitempty"`
	Unsafe          bool   `json:"unsafe"`
}

// FileEntry records one generated asset file and its lowercase hex SHA-256
// over the exact bytes written to disk.
type FileEntry struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

// ManifestFileName returns `<mode>_<target>.json`.
func ManifestFileName(mode string, target targets.Target) string {
	return fmt.Sprintf("%s_%s.json", mode, target)
}

// ZigSystemFileName returns `<mode>_zig.zig`.
func ZigSystemFileName(mode string) string {
	return fmt.Sprintf("%s_%s.zig", mode, targets.Zig)
}

// GnarkFileNames returns the four gnark asset file names for mode:
// `<mode>_gnark.ccs`, `<mode>_gnark.pk`, `<mode>_gnark.vk`, and
// `<mode>_gnark_verifier.sol`.
func GnarkFileNames(mode string) (ccs, pk, vk, verifier string) {
	prefix := fmt.Sprintf("%s_%s", mode, targets.Gnark)
	return prefix + ".ccs", prefix + ".pk", prefix + ".vk", prefix + "_verifier.sol"
}

// Generate writes the verifier assets and canonical asset manifest for
// (mode, target) into outputDir. Only `full` and `dev-partial` modes are
// accepted.
func Generate(mode string, target targets.Target, outputDir string) (Manifest, error) {
	if !target.Valid() {
		return Manifest{}, fmt.Errorf("unknown verifier target %q", target)
	}
	prof, err := profile.ForMode(mode)
	if err != nil {
		return Manifest{}, err
	}
	return GenerateForProfile(prof, target, outputDir)
}

// GenerateForProfile writes the verifier assets and canonical asset manifest
// for prof and target into outputDir. It is intended for Go callers and tests
// (such as [profile.Test]); CLI entry points must use [Generate] so only `full`
// and `dev-partial` are reachable.
func GenerateForProfile(prof profile.SystemProfile, target targets.Target, outputDir string) (Manifest, error) {
	if !target.Valid() {
		return Manifest{}, fmt.Errorf("unknown verifier target %q", target)
	}
	if err := prof.Validate(); err != nil {
		return Manifest{}, fmt.Errorf("invalid system profile: %w", err)
	}
	if outputDir == "" {
		return Manifest{}, fmt.Errorf("output directory must be set")
	}

	bi := sysinfo.CurrentBuildInfo()
	digest, err := sysinfo.SystemDigestForProfile(prof)
	if err != nil {
		return Manifest{}, err
	}

	var manifest Manifest
	switch target {
	case targets.Zig:
		manifest, err = generateZig(prof, bi.Version, digest, outputDir)
	case targets.Gnark:
		manifest, err = generateGnark(prof, bi.Version, digest, outputDir)
	default:
		return Manifest{}, fmt.Errorf("unknown verifier target %q", target)
	}
	if err != nil {
		return Manifest{}, err
	}

	slices.SortFunc(manifest.Files, func(a, b FileEntry) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		default:
			return 0
		}
	})

	manifestBytes, err := sysinfo.MarshalCanonicalJSON(manifest)
	if err != nil {
		return Manifest{}, fmt.Errorf("encoding asset manifest: %w", err)
	}
	manifestPath := filepath.Join(outputDir, ManifestFileName(prof.Name, target))
	//nolint:gosec // G306: generated verifier assets are public, not secret
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		return Manifest{}, fmt.Errorf("writing %q: %w", manifestPath, err)
	}
	return manifest, nil
}

func generateZig(prof profile.SystemProfile, provingSystem, systemDigest, outputDir string) (Manifest, error) {
	var (
		sys *wiop.System
		err error
	)
	if prof.Name == string(backend.ProverModeDevPartial) {
		var opts []compilers.Option
		if pcsOpts := prof.Roots[targets.Zig]; len(pcsOpts) > 0 {
			opts = []compilers.Option{compilers.ConfigurePCS(pcsOpts...)}
		}
		sys, err = devmode.NewSystem(opts...)
	} else {
		sys, err = backend.BuildRootSystem(prof, targets.Zig)
	}
	if err != nil {
		return Manifest{}, err
	}

	generatedBy := fmt.Sprintf("prover generate-verifier-assets (%s, %s)", provingSystem, systemDigest)
	src, err := zig.EmitSystem(sys, generatedBy)
	if err != nil {
		return Manifest{}, fmt.Errorf("emitting zig verifier system: %w", err)
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return Manifest{}, fmt.Errorf("creating %q: %w", outputDir, err)
	}

	name := ZigSystemFileName(prof.Name)
	path := filepath.Join(outputDir, name)
	//nolint:gosec // G306: generated verifier assets are public, not secret
	if err := os.WriteFile(path, src, 0o644); err != nil {
		return Manifest{}, fmt.Errorf("writing %q: %w", path, err)
	}
	sum := sha256.Sum256(src)
	return Manifest{
		Schema:        Schema,
		ProvingSystem: provingSystem,
		Mode:          prof.Name,
		Target:        string(targets.Zig),
		SystemDigest:  systemDigest,
		Files: []FileEntry{
			{Name: name, SHA256: hex.EncodeToString(sum[:])},
		},
	}, nil
}

func generateGnark(prof profile.SystemProfile, provingSystem, systemDigest, outputDir string) (Manifest, error) {
	if prof.Name != string(backend.ProverModeDevPartial) {
		return Manifest{}, fmt.Errorf("gnark verifier asset generation for mode %q: %w", prof.Name, backend.ErrNotImplemented)
	}

	ccs, pk, vk, err := devmode.GnarkSetup()
	if err != nil {
		return Manifest{}, fmt.Errorf("devmode gnark setup: %w", err)
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return Manifest{}, fmt.Errorf("creating %q: %w", outputDir, err)
	}

	ccsName, pkName, vkName, solName := GnarkFileNames(prof.Name)
	ccsHash, err := gnark.WriteCircuit(filepath.Join(outputDir, ccsName), ccs)
	if err != nil {
		return Manifest{}, err
	}
	pkHash, err := gnark.WriteProvingKey(filepath.Join(outputDir, pkName), pk)
	if err != nil {
		return Manifest{}, err
	}
	vkHash, err := gnark.WriteVerifyingKey(filepath.Join(outputDir, vkName), vk)
	if err != nil {
		return Manifest{}, err
	}
	solHash, err := gnark.WriteSolidityVerifier(filepath.Join(outputDir, solName), vk)
	if err != nil {
		return Manifest{}, err
	}

	return Manifest{
		Schema:           Schema,
		ProvingSystem:    provingSystem,
		Mode:             prof.Name,
		Target:           string(targets.Gnark),
		Source:           SourceSetup,
		SystemDigest:     systemDigest,
		VerifyingKeyHash: gnark.VerifyingKeyHash(vk),
		SRS:              &SRSInfo{Unsafe: true},
		Files: []FileEntry{
			{Name: ccsName, SHA256: ccsHash},
			{Name: pkName, SHA256: pkHash},
			{Name: vkName, SHA256: vkHash},
			{Name: solName, SHA256: solHash},
		},
	}, nil
}
