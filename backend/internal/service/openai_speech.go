package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

var speechMediaTypes = map[string]string{
	"mp3": "audio/mpeg", "opus": "audio/ogg", "aac": "audio/aac",
	"flac": "audio/flac", "wav": "audio/wav", "pcm": "audio/pcm",
}

// Speech returns binary audio, not a JSON usage envelope. Both reservation
// and settlement count the decoded input in millions of Unicode characters.
func OpenAISpeechUsage(body []byte) (*AudioUsage, error) {
	if !utf8.Valid(body) || !json.Valid(body) || !gjson.ParseBytes(body).IsObject() {
		return nil, errors.New("expected a JSON speech request")
	}
	fields := make(map[string]gjson.Result, 7)
	var invalid bool
	gjson.ParseBytes(body).ForEach(func(key, value gjson.Result) bool {
		name := key.String()
		// Reject ambiguous spellings and duplicates before audit and billing.
		switch name {
		case "model", "input", "voice", "speed", "response_format", "instructions", "stream_format":
		default:
			invalid = true
			return false
		}
		if _, exists := fields[name]; exists {
			invalid = true
			return false
		}
		fields[name] = value
		return true
	})
	if invalid {
		return nil, errors.New("duplicate or unsupported speech parameter")
	}
	for _, name := range []string{"model", "input", "voice"} {
		v := fields[name]
		if v.Type != gjson.String || strings.TrimSpace(v.String()) == "" {
			return nil, fmt.Errorf("%s must be a non-empty string", name)
		}
	}
	count := utf8.RuneCountInString(fields["input"].String())
	if count > 4096 {
		return nil, errors.New("input exceeds 4096 characters")
	}
	if v, ok := fields["instructions"]; ok && (v.Type != gjson.String || utf8.RuneCountInString(v.String()) > 4096) {
		return nil, errors.New("instructions must be a string of at most 4096 characters")
	}
	if v, ok := fields["speed"]; ok && (v.Type != gjson.Number || v.Float() < 0.25 || v.Float() > 4) {
		return nil, errors.New("speed must be between 0.25 and 4")
	}
	if v, ok := fields["response_format"]; ok && speechMediaTypes[v.String()] == "" {
		return nil, errors.New("response_format must be mp3, opus, aac, flac, wav or pcm")
	}
	if v, ok := fields["stream_format"]; ok && v.String() != "audio" {
		return nil, errors.New("only stream_format=audio is supported")
	}
	return &AudioUsage{Mode: "tts", DurationOrUnits: float64(count) / 1_000_000}, nil
}

func (s *OpenAIGatewayService) ForwardSpeech(ctx context.Context, c *gin.Context, account *Account, body []byte) (*OpenAIForwardResult, error) {
	if !account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySpeech) {
		return nil, errors.New("account is not enabled for speech")
	}
	usage, err := OpenAISpeechUsage(body)
	if err != nil {
		writeOpenAISyncError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	return s.forwardOpenAISync(ctx, c, account, body, "", usage)
}

// Relays sometimes send an HTTP 200 JSON error or a branded HTML page.
// Check the payload before writing headers or producing a billable result.
func validSpeechAudio(format, contentType string, data []byte) bool {
	if len(data) < 2 {
		return false
	}
	mediaType, _, _ := strings.Cut(strings.ToLower(contentType), ";")
	mediaType = strings.TrimSpace(mediaType)
	if mediaType != "" && mediaType != "application/octet-stream" && mediaType != "application/ogg" && !strings.HasPrefix(mediaType, "audio/") {
		return false
	}
	switch format {
	case "mp3":
		return len(data) > 10 && (bytes.HasPrefix(data, []byte("ID3")) || data[0] == 0xff && data[1]&0xe0 == 0xe0)
	case "opus":
		return bytes.HasPrefix(data, []byte("OggS")) || bytes.HasPrefix(data, []byte("OpusHead"))
	case "aac":
		return data[0] == 0xff && data[1]&0xf6 == 0xf0 || len(data) > 8 && string(data[4:8]) == "ftyp"
	case "flac":
		return bytes.HasPrefix(data, []byte("fLaC"))
	case "wav":
		return len(data) > 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE"
	case "pcm":
		// Raw signed 16-bit PCM has no magic bytes.
		return len(data)%2 == 0 && !json.Valid(data) && !strings.HasPrefix(http.DetectContentType(data), "text/html")
	default:
		return false
	}
}
