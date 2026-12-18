package sysinfo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
)

// SystemInfoSchema is the schema identifier emitted by [SystemInfo].
const SystemInfoSchema = "lineth.prover.system/v1"

type systemInfoDocument struct {
	Schema        string                `json:"schema"`
	ProvingSystem string                `json:"provingSystem"`
	Commit        string                `json:"commit"`
	Mode          string                `json:"mode"`
	Dependencies  map[string]string     `json:"dependencies"`
	Profile       profile.SystemProfile `json:"profile"`
}

// SystemInfo returns the canonical JSON descriptor (`lineth.prover.system/v1`)
// for the proving system compiled into this binary for mode (`full` or
// `dev-partial`).
//
// The output is deterministic across runs and hosts: strictly sorted JSON keys
// at every nesting depth, 2-space indentation, LF line endings, trailing LF,
// and no timestamps or host details.
func SystemInfo(mode string) ([]byte, error) {
	return systemInfoFor(mode, CurrentBuildInfo())
}

func systemInfoFor(mode string, bi BuildInfo) ([]byte, error) {
	prof, err := profile.ForMode(mode)
	if err != nil {
		return nil, err
	}

	var missing []string
	for name := range trackedDependencies {
		if bi.Dependencies[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("missing dependency versions in Go build info: %v", missing)
	}

	doc := systemInfoDocument{
		Schema:        SystemInfoSchema,
		ProvingSystem: bi.Version,
		Commit:        bi.Commit,
		Mode:          mode,
		Dependencies:  bi.Dependencies,
		Profile:       prof,
	}
	return marshalCanonicalJSON(doc)
}

// marshalCanonicalJSON encodes v as deterministic JSON with every object's keys
// sorted lexicographically at every nesting depth, 2-space indentation, LF line
// endings, a trailing LF, and HTML escaping disabled.
func marshalCanonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(generic); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
