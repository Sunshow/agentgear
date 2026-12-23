package audio

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// Wire-level constants for Doubao Speech's binary WebSocket ASR protocol.
// See:
// https://docs.volcengine.com/docs/doubao-voice/unidirectional-streaming-automatic-speech-recognition-websocket
const (
	asrWireProtocolVersion byte = 1

	asrWireFullClientRequest  byte = 1
	asrWireAudioOnlyRequest   byte = 2
	asrWireServerFullResponse byte = 9
	asrWireServerError        byte = 15

	asrWireNoSequence      byte = 0
	asrWirePositiveSeq     byte = 1
	asrWireLastSequence    byte = 3 // NEG_WITH_SEQUENCE
	asrWireJSONSerialized  byte = 1
	asrWireGZIPCompressed  byte = 1
	asrWireDefaultHeaderSz      = 1

	// 200 ms of 16 kHz / 16-bit / mono PCM is 6400 bytes. The official
	// examples use 200 ms packets for the one-sentence (nostream) endpoint.
	asrAudioFrameBytes = 6400
	asrMaxWirePayload  = 32 << 20
)

type volcASRRequestAudio struct {
	Format   string `json:"format"`
	Codec    string `json:"codec,omitempty"`
	Rate     int    `json:"rate,omitempty"`
	Bits     int    `json:"bits,omitempty"`
	Channel  int    `json:"channel,omitempty"`
	Language string `json:"language,omitempty"`
}

type volcASRRequestOptions struct {
	ModelName      string `json:"model_name"`
	EnableITN      bool   `json:"enable_itn"`
	EnablePUNC     bool   `json:"enable_punc"`
	EnableDDC      bool   `json:"enable_ddc"`
	ShowUtterances bool   `json:"show_utterances"`
	ResultType     string `json:"result_type,omitempty"`
}

type volcASRRequestPayload struct {
	Audio   volcASRRequestAudio   `json:"audio"`
	Request volcASRRequestOptions `json:"request"`
}

type volcASRUtterance struct {
	Definite  bool   `json:"definite"`
	StartTime int64  `json:"start_time"`
	EndTime   int64  `json:"end_time"`
	Text      string `json:"text"`
}

type volcASRResultPayload struct {
	AudioInfo struct {
		Duration int64 `json:"duration"`
	} `json:"audio_info"`
	Result struct {
		Text      string `json:"text"`
		Additions struct {
			LogID string `json:"log_id"`
		} `json:"additions"`
		Utterances []volcASRUtterance `json:"utterances"`
	} `json:"result"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

// volcASRWireResponse is one decoded response frame from the ASR WebSocket.
type volcASRWireResponse struct {
	MessageType   byte
	Flags         byte
	Sequence      int32
	Event         int
	Code          int
	IsLastPackage bool
	PayloadSize   int
	Payload       *volcASRResultPayload
}

// asrWireHeader builds a four-byte protocol header followed by the optional
// one-byte reserved field (header size = 1 -> 4 bytes total).
func asrWireHeader(messageType, flags, compression byte) []byte {
	return []byte{
		(asrWireProtocolVersion << 4) | asrWireDefaultHeaderSz,
		(messageType << 4) | flags,
		(asrWireJSONSerialized << 4) | compression,
		0x00,
	}
}

func asrGZIP(data []byte) ([]byte, error) {
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	if _, err := writer.Write(data); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func asrGUNZIP(data []byte) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	out, err := io.ReadAll(io.LimitReader(reader, asrMaxWirePayload+1))
	if err != nil {
		return nil, err
	}
	if len(out) > asrMaxWirePayload {
		return nil, fmt.Errorf("asr websocket payload exceeds %d bytes", asrMaxWirePayload)
	}
	return out, nil
}

// buildASRFullRequest encodes the initial JSON request frame.
func buildASRFullRequest(sequence int32, payload volcASRRequestPayload) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal asr request: %w", err)
	}
	compressed, err := asrGZIP(body)
	if err != nil {
		return nil, fmt.Errorf("compress asr request: %w", err)
	}
	frame := bytes.NewBuffer(make([]byte, 0, 12+len(compressed)))
	frame.Write(asrWireHeader(asrWireFullClientRequest, asrWirePositiveSeq, asrWireGZIPCompressed))
	if err := binary.Write(frame, binary.BigEndian, sequence); err != nil {
		return nil, err
	}
	if err := binary.Write(frame, binary.BigEndian, uint32(len(compressed))); err != nil {
		return nil, err
	}
	frame.Write(compressed)
	return frame.Bytes(), nil
}

// buildASRAudioFrame encodes one audio-only frame. The final frame uses a
// negative sequence and NEG_WITH_SEQUENCE.
func buildASRAudioFrame(sequence int32, last bool, audio []byte) ([]byte, error) {
	flags := asrWirePositiveSeq
	wireSequence := sequence
	if last {
		flags = asrWireLastSequence
		wireSequence = -sequence
	}
	compressed, err := asrGZIP(audio)
	if err != nil {
		return nil, fmt.Errorf("compress asr audio: %w", err)
	}
	frame := bytes.NewBuffer(make([]byte, 0, 12+len(compressed)))
	frame.Write(asrWireHeader(asrWireAudioOnlyRequest, flags, asrWireGZIPCompressed))
	if err := binary.Write(frame, binary.BigEndian, wireSequence); err != nil {
		return nil, err
	}
	if err := binary.Write(frame, binary.BigEndian, uint32(len(compressed))); err != nil {
		return nil, err
	}
	frame.Write(compressed)
	return frame.Bytes(), nil
}

// parseASRWireResponse decodes a binary server frame (including compressed
// JSON payloads) into the fields the ASR adapter needs.
func parseASRWireResponse(msg []byte) (*volcASRWireResponse, error) {
	if len(msg) < 4 {
		return nil, fmt.Errorf("asr response is too short (%d bytes)", len(msg))
	}
	headerBytes := int(msg[0]&0x0f) * 4
	if headerBytes < 4 || headerBytes > len(msg) {
		return nil, fmt.Errorf("asr response has invalid header size")
	}
	messageType := msg[1] >> 4
	flags := msg[1] & 0x0f
	serialization := msg[2] >> 4
	compression := msg[2] & 0x0f
	payload := msg[headerBytes:]
	response := &volcASRWireResponse{MessageType: messageType, Flags: flags}
	readInt32 := func() (int32, error) {
		if len(payload) < 4 {
			return 0, io.ErrUnexpectedEOF
		}
		value := int32(binary.BigEndian.Uint32(payload[:4]))
		payload = payload[4:]
		return value, nil
	}
	readUint32 := func() (int, error) {
		if len(payload) < 4 {
			return 0, io.ErrUnexpectedEOF
		}
		value := int(binary.BigEndian.Uint32(payload[:4]))
		payload = payload[4:]
		return value, nil
	}
	var err error
	if flags&0x01 != 0 {
		if response.Sequence, err = readInt32(); err != nil {
			return nil, fmt.Errorf("read asr response sequence: %w", err)
		}
	}
	if flags&0x02 != 0 {
		response.IsLastPackage = true
	}
	if flags&0x04 != 0 {
		event, err := readUint32()
		if err != nil {
			return nil, fmt.Errorf("read asr response event: %w", err)
		}
		response.Event = event
	}
	switch messageType {
	case asrWireServerFullResponse:
		if response.PayloadSize, err = readUint32(); err != nil {
			return nil, fmt.Errorf("read asr response payload size: %w", err)
		}
	case asrWireServerError:
		code, err := readInt32()
		if err != nil {
			return nil, fmt.Errorf("read asr error code: %w", err)
		}
		response.Code = int(code)
		if response.PayloadSize, err = readUint32(); err != nil {
			return nil, fmt.Errorf("read asr error payload size: %w", err)
		}
	default:
		return nil, fmt.Errorf("unexpected asr response message type %d", messageType)
	}
	if response.PayloadSize < 0 || response.PayloadSize > len(payload) {
		return nil, fmt.Errorf("asr response payload size %d exceeds remaining %d bytes", response.PayloadSize, len(payload))
	}
	payload = payload[:response.PayloadSize]
	if len(payload) == 0 {
		return response, nil
	}
	if compression == asrWireGZIPCompressed {
		if payload, err = asrGUNZIP(payload); err != nil {
			return nil, fmt.Errorf("decompress asr response: %w", err)
		}
	}
	if len(payload) == 0 {
		return response, nil
	}
	if serialization == asrWireJSONSerialized {
		var parsed volcASRResultPayload
		if err := json.Unmarshal(payload, &parsed); err != nil {
			return nil, fmt.Errorf("decode asr response JSON: %w", err)
		}
		response.Payload = &parsed
		var top struct {
			Code          *int   `json:"code"`
			IsLastPackage *bool  `json:"is_last_package"`
			Message       string `json:"message"`
			Error         string `json:"error"`
		}
		if json.Unmarshal(payload, &top) == nil {
			if top.Code != nil && response.Code == 0 {
				response.Code = *top.Code
			}
			if top.IsLastPackage != nil && *top.IsLastPackage {
				response.IsLastPackage = true
			}
			if response.Payload.Error == "" {
				response.Payload.Error = top.Error
			}
			if response.Payload.Message == "" {
				response.Payload.Message = top.Message
			}
		}
	}
	if response.Sequence < 0 {
		response.IsLastPackage = true
	}
	return response, nil
}

// buildASRWebSocketURL resolves an ordinary upstream base (for example the
// Ark Agent Plan base https://openspeech.bytedance.com/api/v3/plan, the
// Speech console base https://openspeech.bytedance.com/api/v3, or an already
// complete wss://.../sauc/bigmodel_nostream endpoint) to the one-sentence ASR
// endpoint.
func buildASRWebSocketURL(upstream string) (string, error) {
	raw := strings.TrimSpace(upstream)
	if raw == "" {
		raw = defaultASRUpstream
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("invalid seedasr upstream URL %q", raw)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		parsed.Scheme = "wss"
	case "http":
		parsed.Scheme = "ws"
	case "wss", "ws":
	default:
		return "", fmt.Errorf("seedasr upstream must use ws/wss or http/https: %q", raw)
	}
	base := strings.TrimRight(parsed.Path, "/")
	switch {
	case strings.HasSuffix(base, "/sauc/bigmodel_nostream"),
		strings.HasSuffix(base, "/bigmodel_nostream"):
		// Already a complete endpoint.
	case strings.HasSuffix(base, "/api/v3"), strings.HasSuffix(base, "/v3"):
		base += "/sauc/bigmodel_nostream"
	case strings.HasSuffix(base, "/plan"):
		base += "/sauc/bigmodel_nostream"
	case strings.HasSuffix(base, "/sauc"):
		base += "/bigmodel_nostream"
	default:
		base += "/api/v3/sauc/bigmodel_nostream"
	}
	parsed.Path = base
	parsed.RawPath = ""
	return parsed.String(), nil
}
