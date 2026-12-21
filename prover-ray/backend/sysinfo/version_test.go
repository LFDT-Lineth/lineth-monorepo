package sysinfo

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	testRel180         = "releases/prover-ray/v1.8.0"
	testPseudoVer      = "v0.0.0-20261211093000-6cbb860476ab"
	testKeyZKC         = "zkc"
	testKeyArith       = "arithmetization"
	testKeyGnark       = "gnark"
	testKeyGnarkCrypto = "gnark-crypto"
	testDepZKC         = "v1.2.38"
	testDepArith       = "v0.0.0-20261202135753-0649f1b0280a"
	testDepGnark       = "v0.16.5"
	testDepGnarkCrypto = "v0.22.1"
	testVCSRevKey      = "vcs.revision"
)

func TestBuildInfoFrom_StampedOverridesFallback(t *testing.T) {
	gnarkCryptoPath := trackedDependencies[testKeyGnarkCrypto]
	info := &debug.BuildInfo{
		Main: debug.Module{Version: testPseudoVer},
		Settings: []debug.BuildSetting{
			{Key: testVCSRevKey, Value: "1111111111111111111111111111111111111111"},
		},
		Deps: []*debug.Module{
			{Path: trackedDependencies[testKeyZKC], Version: testDepZKC},
			{Path: trackedDependencies[testKeyArith], Version: testDepArith},
			{Path: trackedDependencies[testKeyGnark], Version: testDepGnark},
			{
				Path:    gnarkCryptoPath,
				Version: "v0.22.0",
				Replace: &debug.Module{Path: gnarkCryptoPath, Version: "v0.22.1-custom"},
			},
			{Path: "github.com/unrelated/pkg", Version: "v9.9.9"},
		},
	}
	const wantCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	got := buildInfoFrom(testRel180, wantCommit, info)
	assert.Equal(t, testRel180, got.Version)
	assert.Equal(t, wantCommit, got.Commit)
	assert.Equal(t, map[string]string{
		testKeyZKC:         testDepZKC,
		testKeyArith:       testDepArith,
		testKeyGnark:       testDepGnark,
		testKeyGnarkCrypto: "v0.22.1-custom",
	}, got.Dependencies)
}

func TestBuildInfoFrom_FallbackToGoBuildInfo(t *testing.T) {
	const dirtyPseudo = testPseudoVer + "+dirty"
	const rev = "6cbb860476ab0000000000000000000000000000"

	t.Run("pseudo-version and vcs revision", func(t *testing.T) {
		info := &debug.BuildInfo{
			Main: debug.Module{Version: dirtyPseudo},
			Settings: []debug.BuildSetting{
				{Key: testVCSRevKey, Value: rev},
			},
		}
		got := buildInfoFrom("", "", info)
		assert.Equal(t, dirtyPseudo, got.Version)
		assert.Equal(t, rev, got.Commit)
	})

	t.Run("devel with vcs revision", func(t *testing.T) {
		info := &debug.BuildInfo{
			Main: debug.Module{Version: defaultDevVersion},
			Settings: []debug.BuildSetting{
				{Key: testVCSRevKey, Value: rev},
			},
		}
		got := buildInfoFrom("", "", info)
		assert.Equal(t, defaultDevVersion, got.Version)
		assert.Equal(t, rev, got.Commit)
	})

	t.Run("no build info defaults to (devel)", func(t *testing.T) {
		got := buildInfoFrom("", "", nil)
		assert.Equal(t, defaultDevVersion, got.Version)
		assert.Empty(t, got.Commit)
		assert.Empty(t, got.Dependencies)
	})
}

func TestCurrentBuildInfo_ResolvesRealModuleDependencies(t *testing.T) {
	got := CurrentBuildInfo()
	assert.NotEmpty(t, got.Version)
	for short := range trackedDependencies {
		assert.NotEmpty(t, got.Dependencies[short], "expected build info to record dependency %q", short)
	}
}
