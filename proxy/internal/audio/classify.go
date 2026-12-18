package audio

import (
	"encoding/json"
	"fmt"
	"strings"
)

// generateRequest is the subset of an Ark SeedAudio /contents/generations
// request the adapter inspects for validation, tier classification and model
// mapping. The forwarded body keeps every field untouched.
type generateRequest struct {
	Model   string            `json:"model"`
	Content []generateContent `json:"content"`
}

type generateContent struct {
	Type string `json:"type"`
	Role string `json:"role"`
}

func parseGenerateRequest(raw []byte) (*generateRequest, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, fmt.Errorf("request body is empty")
	}
	if !strings.HasPrefix(trimmed, "{") {
		return nil, fmt.Errorf("request body must be a JSON object")
	}
	var request generateRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, fmt.Errorf("request body must be a JSON object: %w", err)
	}
	request.Model = strings.TrimSpace(request.Model)
	if request.Model == "" {
		return nil, fmt.Errorf("model is required")
	}
	if len(request.Content) == 0 {
		return nil, fmt.Errorf("content must be a non-empty array")
	}
	return &request, nil
}

// classifyTier maps a SeedAudio request to the pricing category Ark bills.
//
//	separation:      audio content with role separate_audio
//	dubbing:         video content with role dubbing_video
//	video_reference: any other video content (multimodal reference with video)
//	reference:       audio or image references, without video
//	text:            text-only text-to-audio
//
// A video_url without a recognised role is classified as video_reference so an
// under-specified request is never billed at the cheaper text rate.
func classifyTier(content []generateContent) string {
	hasVideo := false
	hasReference := false
	for _, item := range content {
		kind := strings.ToLower(strings.TrimSpace(item.Type))
		role := strings.ToLower(strings.TrimSpace(item.Role))
		switch kind {
		case "video_url":
			if role == "dubbing_video" {
				return TierDubbing
			}
			hasVideo = true
		case "audio_url":
			if role == "separate_audio" {
				return TierSeparation
			}
			hasReference = true
		case "image_url":
			hasReference = true
		}
	}
	if hasVideo {
		return TierVideoReference
	}
	if hasReference {
		return TierReference
	}
	return TierText
}

// rewriteModel returns the request body with only the top-level model value
// replaced. All other fields stay as raw JSON, so new Ark parameters survive.
func rewriteModel(raw []byte, model string) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(strings.TrimSpace(model))
	if err != nil {
		return nil, err
	}
	object["model"] = encoded
	return json.Marshal(object)
}
