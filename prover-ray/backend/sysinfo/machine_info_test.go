package sysinfo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMachineInfo_NoSystemFields(t *testing.T) {
	data, err := machineInfo(context.Background(), "")
	require.NoError(t, err)
	assertSortedJSONKeys(t, data)

	doc := decodeJSONWithNumbers(t, data)

	assert.Equal(t, MachineInfoSchema, doc["schema"])
	assert.Equal(t, runtime.GOOS, doc["os"])
	assert.Equal(t, runtime.GOARCH, doc["arch"])
	assert.Equal(t, json.Number(strconv.Itoa(runtime.NumCPU())), doc["cpuCores"])
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		memNum, ok := doc["memoryBytes"].(json.Number)
		require.True(t, ok, "memoryBytes should be reported on %s", runtime.GOOS)
		mem, err := memNum.Int64()
		require.NoError(t, err)
		assert.Positive(t, mem)
	}
	feats, ok := doc["cpuFeatures"].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, feats, "adx")
	assert.Contains(t, feats, "avx2")
	assert.Contains(t, feats, "avx512")
	assert.Contains(t, feats, "avx512ifma")
	assert.Contains(t, feats, "neon")

	// Machine info must never include proving-system fields.
	for _, forbidden := range []string{"provingSystem", "commit", "mode", "dependencies", "profile"} {
		assert.NotContains(t, doc, forbidden)
	}
	assert.NotContains(t, doc, "awsInstanceType")
}

func TestMachineInfo_IMDSv2Success(t *testing.T) {
	const wantToken = "test-imds-token" //nolint:gosec // G101: synthetic test token for httptest IMDS mock
	const wantType = "r8a.24xlarge"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case imdsTokenPath:
			assert.Equal(t, http.MethodPut, r.Method)
			assert.NotEmpty(t, r.Header.Get(imdsTokenTTLHeader))
			_, _ = w.Write([]byte(wantToken))
		case imdsInstanceTypePath:
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, wantToken, r.Header.Get(imdsTokenHeader))
			_, _ = w.Write([]byte(wantType + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	data, err := machineInfo(context.Background(), srv.URL)
	require.NoError(t, err)
	assertSortedJSONKeys(t, data)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(data, &doc))
	assert.Equal(t, wantType, doc["awsInstanceType"])
}

func TestMachineInfo_IMDSv2FailuresOmitted(t *testing.T) {
	t.Run("non-200 token response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "forbidden", http.StatusForbidden)
		}))
		defer srv.Close()

		data, err := machineInfo(context.Background(), srv.URL)
		require.NoError(t, err)
		var doc map[string]any
		require.NoError(t, json.Unmarshal(data, &doc))
		assert.NotContains(t, doc, "awsInstanceType")
	})

	t.Run("timeout does not fail machine info", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		start := time.Now()
		data, err := machineInfo(context.Background(), srv.URL)
		require.NoError(t, err)
		assert.Less(t, time.Since(start), 2*time.Second)

		var doc map[string]any
		require.NoError(t, json.Unmarshal(data, &doc))
		assert.NotContains(t, doc, "awsInstanceType")
	})
}
