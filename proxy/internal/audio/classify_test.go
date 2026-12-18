package audio

import (
	"strings"
	"testing"
)

func TestClassifyTier(t *testing.T) {
	cases := []struct {
		name    string
		content []generateContent
		want    string
	}{
		{
			name:    "text only",
			content: []generateContent{{Type: "text"}},
			want:    TierText,
		},
		{
			name: "audio reference without video",
			content: []generateContent{
				{Type: "text"},
				{Type: "audio_url", Role: "reference_audio"},
			},
			want: TierReference,
		},
		{
			name: "image reference without video",
			content: []generateContent{
				{Type: "text"},
				{Type: "image_url", Role: "reference_image"},
			},
			want: TierReference,
		},
		{
			name: "audio and image references without video",
			content: []generateContent{
				{Type: "text"},
				{Type: "audio_url", Role: "reference_audio"},
				{Type: "image_url", Role: "reference_image"},
			},
			want: TierReference,
		},
		{
			name: "multimodal reference with video",
			content: []generateContent{
				{Type: "text"},
				{Type: "audio_url", Role: "reference_audio"},
				{Type: "video_url", Role: "reference_video"},
			},
			want: TierVideoReference,
		},
		{
			name: "video dubbing",
			content: []generateContent{
				{Type: "video_url", Role: "dubbing_video"},
			},
			want: TierDubbing,
		},
		{
			name: "audio track separation",
			content: []generateContent{
				{Type: "text"},
				{Type: "audio_url", Role: "separate_audio"},
			},
			want: TierSeparation,
		},
		{
			name: "video without role is billed as reference with video",
			content: []generateContent{
				{Type: "video_url"},
			},
			want: TierVideoReference,
		},
		{
			name: "roles and types are case insensitive",
			content: []generateContent{
				{Type: " Video_URL ", Role: " Dubbing_Video "},
			},
			want: TierDubbing,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyTier(tc.content); got != tc.want {
				t.Fatalf("classifyTier(%#v) = %q, want %q", tc.content, got, tc.want)
			}
		})
	}
}

func TestRewriteModelPreservesOtherFields(t *testing.T) {
	raw := []byte(`{"model":"client-model","content":[{"type":"text","text":"hi"}],"audio_config":{"sample_rate":44100},"watermark":true,"future_field":{"nested":1}}`)
	rewritten, err := rewriteModel(raw, "ep-upstream")
	if err != nil {
		t.Fatalf("rewriteModel: %v", err)
	}
	request, err := parseGenerateRequest(rewritten)
	if err != nil {
		t.Fatalf("parse rewritten: %v", err)
	}
	if request.Model != "ep-upstream" {
		t.Fatalf("model = %q", request.Model)
	}
	for _, part := range []string{`"audio_config":{"sample_rate":44100}`, `"watermark":true`, `"future_field":{"nested":1}`} {
		if !strings.Contains(string(rewritten), part) {
			t.Fatalf("rewritten body lost %s: %s", part, rewritten)
		}
	}
}

func TestBuildGenerationURL(t *testing.T) {
	cases := map[string]string{
		"": defaultArkBaseURL + "/contents/generations",
		"https://ark.cn-beijing.volces.com/api/v3":        "https://ark.cn-beijing.volces.com/api/v3/contents/generations",
		"https://ark.cn-beijing.volces.com/api/v3/":       "https://ark.cn-beijing.volces.com/api/v3/contents/generations",
		"https://ark.cn-beijing.volces.com":               "https://ark.cn-beijing.volces.com/api/v3/contents/generations",
		"https://ark.cn-beijing.volces.com/api":           "https://ark.cn-beijing.volces.com/api/v3/contents/generations",
		"https://proxy.example/ark/v3":                    "https://proxy.example/ark/v3/contents/generations",
		"https://proxy.example/full/contents/generations": "https://proxy.example/full/contents/generations",
	}
	for input, want := range cases {
		if got := buildGenerationURL(input); got != want {
			t.Fatalf("buildGenerationURL(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestNormalizeSub2APIBase(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:8080":         "http://127.0.0.1:8080",
		"http://127.0.0.1:8080/":        "http://127.0.0.1:8080",
		"http://127.0.0.1:8080/api/v3":  "http://127.0.0.1:8080",
		"http://127.0.0.1:8080/v3/":     "http://127.0.0.1:8080",
		"http://127.0.0.1:8080/v1":      "http://127.0.0.1:8080",
		"https://proxy.example/sub2api": "https://proxy.example/sub2api",
	}
	for input, want := range cases {
		if got := normalizeSub2APIBase(input); got != want {
			t.Fatalf("normalizeSub2APIBase(%q) = %q, want %q", input, got, want)
		}
	}
}
