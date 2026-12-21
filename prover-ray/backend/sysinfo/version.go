// Package sysinfo reports the prover's compiled-in proving system descriptor,
// build metadata, and host machine capabilities.
package sysinfo

import (
	"maps"
	"runtime/debug"
	"sync"

	// Ensure arithmetization is in debug.ReadBuildInfo().Deps for any binary
	// that imports sysinfo (even without importing backend/core).
	_ "github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/predecoding"
)

const defaultDevVersion = "(devel)"

// trackedDependencies maps the short names emitted in system-info JSON to their
// Go module paths in go.mod.
var trackedDependencies = map[string]string{
	"arithmetization": "github.com/LFDT-Lineth/lineth-monorepo/arithmetization",
	"gnark":           "github.com/consensys/gnark",
	"gnark-crypto":    "github.com/consensys/gnark-crypto",
	"zkc":             "github.com/LFDT-Lineth/zkc",
}

// BuildInfo describes the prover binary's stamped or embedded version, commit,
// and circuit-shaping dependency versions.
type BuildInfo struct {
	Version      string
	Commit       string
	Dependencies map[string]string
}

var (
	buildInfoMu    sync.RWMutex
	stampedVersion string
	stampedCommit  string
)

// SetBuildInfo records the version and commit stamped into main via -ldflags.
// Empty values fall back to Go's embedded build info in [CurrentBuildInfo].
func SetBuildInfo(version, commit string) {
	buildInfoMu.Lock()
	defer buildInfoMu.Unlock()
	stampedVersion = version
	stampedCommit = commit
}

// CurrentBuildInfo returns the effective version, commit, and tracked
// dependency versions for the running binary.
//
// When [SetBuildInfo] was not given a version or commit, Version falls back to
// debug.ReadBuildInfo().Main.Version (e.g. a Go pseudo-version when installed
// via `go install ...@<commit>`, or "(devel)" for a local `go build`) and
// Commit falls back to the vcs.revision build setting.
func CurrentBuildInfo() BuildInfo {
	buildInfoMu.RLock()
	ver := stampedVersion
	commit := stampedCommit
	buildInfoMu.RUnlock()

	info, _ := debug.ReadBuildInfo()
	return buildInfoFrom(ver, commit, info)
}

func buildInfoFrom(ver, commit string, info *debug.BuildInfo) BuildInfo {
	deps := make(map[string]string, len(trackedDependencies))
	if info != nil {
		if ver == "" && info.Main.Version != "" {
			ver = info.Main.Version
		}
		if commit == "" {
			for _, s := range info.Settings {
				if s.Key == "vcs.revision" {
					commit = s.Value
					break
				}
			}
		}
		byPath := make(map[string]string, len(trackedDependencies))
		for short, path := range trackedDependencies {
			byPath[path] = short
		}
		for _, dep := range info.Deps {
			short, tracked := byPath[dep.Path]
			if !tracked {
				continue
			}
			v := dep.Version
			if dep.Replace != nil && dep.Replace.Version != "" {
				v = dep.Replace.Version
			}
			deps[short] = v
		}
	}
	if ver == "" {
		ver = defaultDevVersion
	}
	return BuildInfo{
		Version:      ver,
		Commit:       commit,
		Dependencies: maps.Clone(deps),
	}
}
