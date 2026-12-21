package sysinfo

import (
	"context"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"

	gnarkcpu "github.com/consensys/gnark-crypto/utils/cpu"
	syscpu "golang.org/x/sys/cpu"
)

// MachineInfoSchema is the schema identifier emitted by [MachineInfo].
const MachineInfoSchema = "lineth.prover.machine/v1"

//nolint:gosec // G101: HTTP header names and IMDSv2 path constants, not credentials.
const (
	imdsTimeout          = 500 * time.Millisecond
	imdsMaxBodyBytes     = 4096
	imdsTokenTTLHeader   = "X-aws-ec2-metadata-token-ttl-seconds"
	imdsTokenHeader      = "X-aws-ec2-metadata-token"
	imdsTokenPath        = "/latest/api/token"
	imdsInstanceTypePath = "/latest/meta-data/instance-type"
	defaultIMDSBaseURL   = "http://169.254.169.254"
)

// CPUFeatures reports the SIMD/arithmetic acceleration capabilities active on
// this host. ADX, AVX-512, AVX-512 IFMA, and NEON match what gnark-crypto
// activates at runtime.
type CPUFeatures struct {
	ADX        bool `json:"adx"`
	AVX2       bool `json:"avx2"`
	AVX512     bool `json:"avx512"`
	AVX512IFMA bool `json:"avx512ifma"`
	NEON       bool `json:"neon"`
}

type machineInfoDocument struct {
	Schema          string      `json:"schema"`
	OS              string      `json:"os"`
	Arch            string      `json:"arch"`
	CPUCores        int         `json:"cpuCores"`
	MemoryBytes     uint64      `json:"memoryBytes,omitempty"`
	CPUFeatures     CPUFeatures `json:"cpuFeatures"`
	AWSInstanceType string      `json:"awsInstanceType,omitempty"`
}

// MachineInfo returns host hardware details (`lineth.prover.machine/v1`) as
// canonical JSON. It contains no proving-system fields so host details never
// enter a file whose hash is systemDigest.
func MachineInfo(ctx context.Context) ([]byte, error) {
	return machineInfo(ctx, defaultIMDSBaseURL)
}

func machineInfo(ctx context.Context, imdsBaseURL string) ([]byte, error) {
	mem, _ := totalMemoryBytes()
	doc := machineInfoDocument{
		Schema:      MachineInfoSchema,
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		CPUCores:    runtime.NumCPU(),
		MemoryBytes: mem,
		CPUFeatures: CPUFeatures{
			ADX:        gnarkcpu.SupportADX,
			AVX2:       syscpu.X86.HasAVX2,
			AVX512:     gnarkcpu.SupportAVX512,
			AVX512IFMA: gnarkcpu.SupportAVX512IFMA,
			NEON:       gnarkcpu.SupportNEON,
		},
		AWSInstanceType: awsInstanceType(ctx, imdsBaseURL),
	}
	return marshalCanonicalJSON(doc)
}

// awsInstanceType queries AWS EC2 IMDSv2 with a short timeout and returns ""
// when not running on EC2 or when IMDS is unreachable.
func awsInstanceType(ctx context.Context, baseURL string) string {
	if baseURL == "" {
		return ""
	}
	imdsCtx, cancel := context.WithTimeout(ctx, imdsTimeout)
	defer cancel()

	// Disable proxies so HTTP_PROXY never intercepts the link-local IMDS IP.
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil},
	}

	tokenReq, err := http.NewRequestWithContext(imdsCtx, http.MethodPut, baseURL+imdsTokenPath, http.NoBody)
	if err != nil {
		return ""
	}
	tokenReq.Header.Set(imdsTokenTTLHeader, "60")

	tokenResp, err := client.Do(tokenReq) //nolint:gosec // G107: link-local AWS IMDSv2 endpoint
	if err != nil {
		return ""
	}
	tokenBody := readTrimmedBody(tokenResp)
	if tokenResp.StatusCode != http.StatusOK || tokenBody == "" {
		return ""
	}

	metaReq, err := http.NewRequestWithContext(imdsCtx, http.MethodGet, baseURL+imdsInstanceTypePath, http.NoBody)
	if err != nil {
		return ""
	}
	metaReq.Header.Set(imdsTokenHeader, tokenBody)

	metaResp, err := client.Do(metaReq) //nolint:gosec // G107: link-local AWS IMDSv2 endpoint
	if err != nil {
		return ""
	}
	instanceType := readTrimmedBody(metaResp)
	if metaResp.StatusCode != http.StatusOK {
		return ""
	}
	return instanceType
}

func readTrimmedBody(resp *http.Response) string {
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, imdsMaxBodyBytes))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
