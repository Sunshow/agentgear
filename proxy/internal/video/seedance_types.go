package video

import (
	"strings"
	"time"
)

const (
	// SeedanceProtocol selects the native Ark asynchronous Seedance adapter.
	SeedanceProtocol = "seedance"

	seedanceDefaultResolution    = "720p"
	seedanceStubRoot             = "/stub"
	seedanceBillingMarker        = "agentgear_billing_task_id"
	seedanceMaxRequest           = 128 << 20
	seedanceMaxUpstreamBody      = 32 << 20
	seedanceMaxStubBody          = 1 << 20
	seedanceMaxErrorBody         = 300
	seedanceBillingStatusPending = "pending"
)

// SeedanceBillingConfig enables sub2api settlement for one Seedance gateway.
// The public model keeps the official name while the selected alias encodes
// the resolution/input-video pricing tier for sub2api's output token price.
type SeedanceBillingConfig struct {
	Sub2APIURL string
	// APIKey is an optional fixed sub2api API key. When empty, the caller's
	// Authorization bearer token is validated and used instead.
	APIKey string
	// StubAPIKey authenticates sub2api's Seedance billing account when it
	// calls this gateway's local stub.
	StubAPIKey     string
	RequestTimeout time.Duration
	RetryInterval  time.Duration
	Models         []SeedanceBillingTier
}

// SeedanceBillingTier maps a client model + normalized resolution + whether
// the request contains a video input to one sub2api billing model alias.
type SeedanceBillingTier struct {
	Model        string
	Resolution   string
	VideoInput   bool
	BillingModel string
}

type seedanceTierKey struct {
	model      string
	resolution string
	videoInput bool
}

func normalizeSeedanceResolution(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return seedanceDefaultResolution
	}
	return value
}
