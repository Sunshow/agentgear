package audio

import "time"

const (
	// Protocol is the config value that selects this adapter.
	Protocol = "seedaudio"

	defaultArkBaseURL = "https://ark.cn-beijing.volces.com/api/v3"

	// The native SeedAudio generation endpoint below the gateway mount.
	generatePath = "/api/v3/contents/generations"

	// Billing stub mounted below the same gateway path. A sub2api Seedance
	// account configured with base_url http://agentgear:9000/seedaudio/stub
	// ends up calling /seedaudio/stub/api/v3/contents/generations/tasks...
	stubRoot       = "/stub"
	stubTasksPath  = stubRoot + "/api/v3/contents/generations/tasks"
	billingMarker  = "agentgear_billing_task_id"
	defaultMaxBody = 128 << 20
	maxResponse    = 32 << 20
	maxStubBody    = 1 << 20
)

// Billing tiers. They match the SeedAudio request shapes that Ark prices
// differently. Each tier is mapped to its own sub2api billing model alias.
const (
	TierText           = "text"
	TierReference      = "reference"
	TierVideoReference = "video_reference"
	TierDubbing        = "dubbing"
	TierSeparation     = "separation"
)

// Billing task state.
const (
	BillingStatusPending = "pending"
	BillingStatusSettled = "settled"
	// BillingStatusSubmitted marks an async AUC submit that has been accepted
	// but has no duration yet. It is not picked up by the pending retry loop
	// until a query reports success and the duration is known.
	BillingStatusSubmitted = "submitted"
)

// How the sub2api API key for a billing task was chosen.
const (
	CredentialSourceConfig  = "config"
	CredentialSourceRequest = "request"
)

// Config is the runtime configuration of one seedaudio gateway adapter.
type Config struct {
	// Prefix is the local mount path, for example /seedaudio.
	Prefix string
	// Upstream is the Ark API base, default https://ark.cn-beijing.volces.com/api/v3.
	Upstream string
	// APIKey is the Ark API key. Empty forwards the caller's bearer token.
	APIKey string
	// Models optionally maps a client-facing model name to the model ID or
	// endpoint ID sent to Ark. The forwarded request is otherwise unchanged.
	Models          map[string]string
	RequestTimeout  time.Duration
	MaxRequestBytes int64
	// Store is optional. When nil the adapter opens StorePath itself.
	Store     *Store
	StorePath string
	TaskTTL   time.Duration
	// Billing enables the SeedAudio -> sub2api Seedance settlement path and
	// its /stub endpoints. Nil disables billing.
	Billing *BillingConfig
}

// BillingConfig tells the adapter how to record a finished SeedAudio
// generation in sub2api through sub2api's existing Seedance task protocol.
type BillingConfig struct {
	// Sub2APIURL is the base URL of the sub2api deployment.
	Sub2APIURL string
	// APIKey is an optional fixed sub2api API key. When empty every request
	// is billed with the caller's Authorization bearer token.
	APIKey string
	// StubAPIKey authenticates sub2api's Seedance account when it calls the
	// local billing stub. When empty any non-empty bearer is accepted.
	StubAPIKey string
	// Models maps every billing tier to the sub2api model alias configured
	// with an output token price. All five aliases are required.
	Models BillingModels
	// RequestTimeout bounds one call to sub2api (default 10s).
	RequestTimeout time.Duration
	// RetryInterval is the pending billing retry period (default 30s).
	RetryInterval time.Duration
}

// BillingModels holds one sub2api model alias per SeedAudio billing tier.
type BillingModels struct {
	Text           string
	Reference      string
	VideoReference string
	Dubbing        string
	Separation     string
}

func (m BillingModels) forTier(tier string) string {
	switch tier {
	case TierText:
		return m.Text
	case TierReference:
		return m.Reference
	case TierVideoReference:
		return m.VideoReference
	case TierDubbing:
		return m.Dubbing
	case TierSeparation:
		return m.Separation
	default:
		return ""
	}
}

func (m BillingModels) missing() []string {
	var missing []string
	if m.Text == "" {
		missing = append(missing, TierText)
	}
	if m.Reference == "" {
		missing = append(missing, TierReference)
	}
	if m.VideoReference == "" {
		missing = append(missing, TierVideoReference)
	}
	if m.Dubbing == "" {
		missing = append(missing, TierDubbing)
	}
	if m.Separation == "" {
		missing = append(missing, TierSeparation)
	}
	return missing
}
