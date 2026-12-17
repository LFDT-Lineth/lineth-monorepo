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

// GenerateOptions holds optional target-specific inputs for [Generate].
type GenerateOptions struct {
	// SRSPath and SRSSHA256 supply the canonical KZG SRS dump file and its
	// expected hex SHA-256 for `--target gnark --mode full`.
	SRSPath   string
	SRSSHA256 string

	// SRSLagrangePath and SRSLagrangeSHA256 optionally supply the precomputed
	// Lagrange KZG SRS dump file and its expected hex SHA-256. When omitted,
	// the Lagrange form is derived from the canonical SRS (`lagrangeDerived: true`).
	SRSLagrangePath   string
	SRSLagrangeSHA256 string

	// ProvingKeyPath supplies an existing PLONK proving key (e.g. a released
	// `full_gnark.pk`) to derive `.vk` and `_verifier.sol` without compiling
	// or running setup (`source: "proving-key"`).
	ProvingKeyPath string
}

func (o GenerateOptions) hasSRS() bool {
	return o.SRSPath != "" || o.SRSSHA256 != "" || o.SRSLagrangePath != "" || o.SRSLagrangeSHA256 != ""
}

func (o GenerateOptions) hasAny() bool {
	return o.hasSRS() || o.ProvingKeyPath != ""
}

// Generate writes the verifier assets and canonical asset manifest for
// (mode, target) into outputDir. Only `full` and `dev-partial` modes are
// accepted.
func Generate(mode string, target targets.Target, outputDir string, opts GenerateOptions) (Manifest, error) {
	if !target.Valid() {
		return Manifest{}, fmt.Errorf("unknown verifier target %q", target)
	}
	prof, err := profile.ForMode(mode)
	if err != nil {
		return Manifest{}, err
	}
	return GenerateForProfile(prof, target, outputDir, opts)
}

// GenerateForProfile writes the verifier assets and canonical asset manifest
// for prof and target into outputDir. It is intended for Go callers and tests
// (such as [profile.Test]); CLI entry points must use [Generate] so only `full`
// and `dev-partial` are reachable.
func GenerateForProfile(
	prof profile.SystemProfile,
	target targets.Target,
	outputDir string,
	opts GenerateOptions,
) (Manifest, error) {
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
		if opts.hasAny() {
			return Manifest{}, fmt.Errorf("SRS and proving-key options are only valid for --target gnark --mode full")
		}
		manifest, err = generateZig(prof, bi.Version, digest, outputDir)
	case targets.Gnark:
		manifest, err = generateGnark(prof, bi.Version, digest, outputDir, opts, nil)
	default:
		return Manifest{}, fmt.Errorf("unknown verifier target %q", target)
	}
	if err != nil {
		return Manifest{}, err
	}
	return writeManifest(manifest, outputDir, prof.Name, target)
}

func writeManifest(manifest Manifest, outputDir, mode string, target targets.Target) (Manifest, error) {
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
	manifestPath := filepath.Join(outputDir, ManifestFileName(mode, target))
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

func generateGnark(
	prof profile.SystemProfile,
	provingSystem, systemDigest, outputDir string,
	opts GenerateOptions,
	overrideSys *wiop.System,
) (Manifest, error) {
	if prof.Name == string(backend.ProverModeDevPartial) {
		if opts.hasAny() {
			return Manifest{}, fmt.Errorf("SRS and proving-key options are not accepted for --mode %s", prof.Name)
		}
		return generateDevPartialGnark(prof.Name, provingSystem, systemDigest, outputDir)
	}
	return generateFullGnark(prof, provingSystem, systemDigest, outputDir, opts, overrideSys)
}

func generateDevPartialGnark(mode, provingSystem, systemDigest, outputDir string) (Manifest, error) {
	ccs, pk, vk, err := devmode.GnarkSetup()
	if err != nil {
		return Manifest{}, fmt.Errorf("devmode gnark setup: %w", err)
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return Manifest{}, fmt.Errorf("creating %q: %w", outputDir, err)
	}

	ccsName, pkName, vkName, solName := GnarkFileNames(mode)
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
		Mode:             mode,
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

func generateFullGnark(
	prof profile.SystemProfile,
	provingSystem, systemDigest, outputDir string,
	opts GenerateOptions,
	overrideSys *wiop.System,
) (Manifest, error) {
	hasSRS := opts.hasSRS()
	hasPK := opts.ProvingKeyPath != ""
	if hasSRS && hasPK {
		return Manifest{}, fmt.Errorf("--srs and --proving-key are mutually exclusive")
	}
	if !hasSRS && !hasPK {
		return Manifest{}, fmt.Errorf("--srs or --proving-key is required for --target gnark --mode %s", prof.Name)
	}
	if hasPK {
		return generateGnarkFromProvingKey(prof.Name, provingSystem, systemDigest, outputDir, opts.ProvingKeyPath)
	}

	if opts.SRSPath == "" || opts.SRSSHA256 == "" {
		return Manifest{}, fmt.Errorf("--srs and --srs-sha256 must both be set")
	}
	if (opts.SRSLagrangePath == "") != (opts.SRSLagrangeSHA256 == "") {
		return Manifest{}, fmt.Errorf("--srs-lagrange and --srs-lagrange-sha256 must be set together")
	}

	canonicalSHA, err := gnark.NormalizeSHA256Hex(opts.SRSSHA256)
	if err != nil {
		return Manifest{}, fmt.Errorf("invalid --srs-sha256: %w", err)
	}
	if err := gnark.VerifyFileSHA256(opts.SRSPath, canonicalSHA); err != nil {
		return Manifest{}, err
	}

	var lagrangeSHA string
	if opts.SRSLagrangePath != "" {
		lagrangeSHA, err = gnark.NormalizeSHA256Hex(opts.SRSLagrangeSHA256)
		if err != nil {
			return Manifest{}, fmt.Errorf("invalid --srs-lagrange-sha256: %w", err)
		}
		if err := gnark.VerifyFileSHA256(opts.SRSLagrangePath, lagrangeSHA); err != nil {
			return Manifest{}, err
		}
	}

	sys := overrideSys
	if sys == nil {
		sys, err = backend.BuildRootSystem(prof, targets.Gnark)
		if err != nil {
			return Manifest{}, err
		}
	}
	ccs, err := gnark.Compile(sys)
	if err != nil {
		return Manifest{}, err
	}
	srs, srsLagrange, err := gnark.LoadSRS(ccs, opts.SRSPath, opts.SRSLagrangePath)
	if err != nil {
		return Manifest{}, err
	}
	w, err := gnark.Setup(sys, ccs, srs, srsLagrange)
	if err != nil {
		return Manifest{}, err
	}

	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return Manifest{}, fmt.Errorf("creating %q: %w", outputDir, err)
	}
	ccsName, pkName, vkName, solName := GnarkFileNames(prof.Name)
	ccsHash, err := gnark.WriteCircuit(filepath.Join(outputDir, ccsName), w.CCS())
	if err != nil {
		return Manifest{}, err
	}
	pkHash, err := gnark.WriteProvingKey(filepath.Join(outputDir, pkName), w.ProvingKey())
	if err != nil {
		return Manifest{}, err
	}
	vk, err := gnark.VerifyingKeyFromProvingKey(w.ProvingKey())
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

	lagrangeDerived := opts.SRSLagrangePath == ""
	return Manifest{
		Schema:           Schema,
		ProvingSystem:    provingSystem,
		Mode:             prof.Name,
		Target:           string(targets.Gnark),
		Source:           SourceSetup,
		SystemDigest:     systemDigest,
		VerifyingKeyHash: gnark.VerifyingKeyHash(vk),
		SRS: &SRSInfo{
			CanonicalSHA256: canonicalSHA,
			LagrangeSHA256:  lagrangeSHA,
			LagrangeDerived: &lagrangeDerived,
			Unsafe:          false,
		},
		Files: []FileEntry{
			{Name: ccsName, SHA256: ccsHash},
			{Name: pkName, SHA256: pkHash},
			{Name: vkName, SHA256: vkHash},
			{Name: solName, SHA256: solHash},
		},
	}, nil
}

func generateGnarkFromProvingKey(mode, provingSystem, systemDigest, outputDir, pkPath string) (Manifest, error) {
	pk, err := gnark.ReadProvingKey(pkPath, "")
	if err != nil {
		return Manifest{}, err
	}
	vk, err := gnark.VerifyingKeyFromProvingKey(pk)
	if err != nil {
		return Manifest{}, err
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return Manifest{}, fmt.Errorf("creating %q: %w", outputDir, err)
	}
	_, _, vkName, solName := GnarkFileNames(mode)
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
		Mode:             mode,
		Target:           string(targets.Gnark),
		Source:           SourceProvingKey,
		SystemDigest:     systemDigest,
		VerifyingKeyHash: gnark.VerifyingKeyHash(vk),
		Files: []FileEntry{
			{Name: vkName, SHA256: vkHash},
			{Name: solName, SHA256: solHash},
		},
	}, nil
}
