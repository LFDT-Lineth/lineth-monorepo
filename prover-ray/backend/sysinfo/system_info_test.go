package sysinfo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testBuildInfo(ver, commit string) BuildInfo {
	return BuildInfo{
		Version: ver,
		Commit:  commit,
		Dependencies: map[string]string{
			testKeyZKC:         testDepZKC,
			testKeyArith:       testDepArith,
			testKeyGnark:       testDepGnark,
			testKeyGnarkCrypto: testDepGnarkCrypto,
		},
	}
}

func decodeJSONWithNumbers(t *testing.T, data []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc map[string]any
	require.NoError(t, dec.Decode(&doc))
	return doc
}

func TestSystemInfo_FullAndDevPartial(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	bi := testBuildInfo(testRel180, commit)

	fullBytes, err := systemInfoFor("full", bi)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(string(fullBytes), "\n"), "output must end with LF")
	assert.NotContains(t, string(fullBytes), "\r", "output must use LF line endings only")

	// Byte-identical across repeated calls.
	again, err := systemInfoFor("full", bi)
	require.NoError(t, err)
	assert.Equal(t, fullBytes, again)

	doc := decodeJSONWithNumbers(t, fullBytes)
	assert.Equal(t, SystemInfoSchema, doc["schema"])
	assert.Equal(t, testRel180, doc["provingSystem"])
	assert.Equal(t, commit, doc["commit"])
	assert.Equal(t, "full", doc["mode"])

	deps, ok := doc["dependencies"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{
		testKeyArith:       testDepArith,
		testKeyGnark:       testDepGnark,
		testKeyGnarkCrypto: testDepGnarkCrypto,
		testKeyZKC:         testDepZKC,
	}, deps)

	prof, ok := doc["profile"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, json.Number("1"), prof["firstShardSize"])
	assert.Equal(t, json.Number("1000000"), prof["shardSize"])
	assert.Contains(t, prof, "arities")
	assert.Contains(t, prof, "shard")
	assert.Contains(t, prof, "node")
	assert.Contains(t, prof, "roots")

	// Keys at every nesting level must be strictly sorted.
	assertSortedJSONKeys(t, fullBytes)

	// dev-partial produces distinct bytes and mode="dev-partial".
	devBytes, err := systemInfoFor("dev-partial", bi)
	require.NoError(t, err)
	assert.NotEqual(t, fullBytes, devBytes)
	assertSortedJSONKeys(t, devBytes)

	devDoc := decodeJSONWithNumbers(t, devBytes)
	assert.Equal(t, "dev-partial", devDoc["mode"])
	devProf, ok := devDoc["profile"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, devProf, "shard", "dev-partial has no shard circuit")
	assert.NotContains(t, devProf, "node", "dev-partial has no node circuit")
	assert.Contains(t, devProf, "roots")
}

func TestSystemInfo_RejectsUnsupportedModes(t *testing.T) {
	bi := testBuildInfo(testRel180, "deadbeef")
	for _, mode := range []string{"", "test", "dev-mock", "dev-zkvm", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			_, err := systemInfoFor(mode, bi)
			require.Error(t, err)
		})
	}
}

func TestSystemInfo_ErrorsWhenDependencyMissing(t *testing.T) {
	bi := BuildInfo{Version: testRel180, Commit: "deadbeef"}

	_, err := systemInfoFor("full", bi)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing dependency versions")
}

func TestSystemDigestForProfile(t *testing.T) {
	bi := testBuildInfo(testRel180, "0123456789abcdef0123456789abcdef01234567")
	raw, err := systemInfoForProfile(profile.Test(), bi)
	require.NoError(t, err)
	sum := sha256.Sum256(raw)
	assert.Equal(t, "sha256:"+hex.EncodeToString(sum[:]), sha256Digest(raw))

	doc := decodeJSONWithNumbers(t, raw)
	assert.Equal(t, "test", doc["mode"])
	assertSortedJSONKeys(t, raw)
}

// assertSortedJSONKeys verifies every JSON object in data has keys in strictly
// increasing lexicographic order.
func assertSortedJSONKeys(t *testing.T, data []byte) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	assertSortedValue(t, dec)
}

func assertSortedValue(t *testing.T, dec *json.Decoder) {
	t.Helper()
	tok, err := dec.Token()
	require.NoError(t, err)
	delim, ok := tok.(json.Delim)
	if !ok {
		return
	}
	switch delim {
	case '{':
		var prev string
		first := true
		for dec.More() {
			kTok, err := dec.Token()
			require.NoError(t, err)
			key, ok := kTok.(string)
			require.True(t, ok)
			if !first {
				assert.Less(t, prev, key, "JSON object keys out of order: %q before %q", prev, key)
			}
			prev = key
			first = false
			assertSortedValue(t, dec)
		}
		_, err := dec.Token()
		require.NoError(t, err)
	case '[':
		for dec.More() {
			assertSortedValue(t, dec)
		}
		_, err := dec.Token()
		require.NoError(t, err)
	}
}
