package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAISpeechUsesAccountMappingAndBillsUnicodeCharacters(t *testing.T) {
	body := []byte(`{"model":"voice","input":"你好","voice":"marin","speed":1.25}`)
	audio := []byte("ID3\x04\x00\x00\x00\x00\x00\x00\xff\xfb\x90\x64")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", bytes.NewReader(body))
	c.Request.Header.Set("Authorization", "Bearer caller")
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: 200, Header: http.Header{"Content-Type": {"audio/mpeg"}, "X-Request-Id": {"speech-id"}},
		Body: io.NopCloser(bytes.NewReader(audio)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"api_key": "upstream", "base_url": "https://api.example.com/v1/",
		"model_mapping": map[string]any{"voice": "tts-1"}, "openai_capabilities": []string{"speech"},
	}}
	result, err := svc.ForwardSpeech(context.Background(), c, account, body)
	require.NoError(t, err)
	require.Equal(t, "https://api.example.com/v1/audio/speech", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer upstream", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "tts-1", gjson.GetBytes(upstream.lastBody, "model").String())
	require.Equal(t, "你好", gjson.GetBytes(upstream.lastBody, "input").String())
	require.Equal(t, 1.25, gjson.GetBytes(upstream.lastBody, "speed").Float())
	require.Equal(t, "marin", gjson.GetBytes(upstream.lastBody, "voice").String())
	require.Equal(t, 200, rec.Code)
	require.Equal(t, "audio/mpeg", rec.Header().Get("Content-Type"))
	require.Equal(t, audio, rec.Body.Bytes())
	require.Equal(t, "speech-id", result.RequestID)
	require.Equal(t, "voice", result.Model)
	require.Equal(t, "tts-1", result.UpstreamModel)
	require.Equal(t, &AudioUsage{Mode: "tts", DurationOrUnits: 0.000002}, result.AudioUsage)
	require.Equal(t, OpenAIUsage{}, result.Usage)
	require.Equal(t, "tts-1", result.BillingModel)
}

func TestOpenAISpeechUsage(t *testing.T) {
	const prefix = `{"model":"tts-1","voice":"marin","input":`
	for _, invalid := range []string{
		`{"model":"tts-1","input":"test"}`, prefix + `null}`, prefix + `" "}`,
		prefix + `["one","two"]}`, prefix + `"a","in\u0070ut":"b"}`,
		prefix + `"a","INPUT":"unbilled"}`, prefix + `"a","response_format":"json"}`,
		prefix + `"a","speed":0.2}`, prefix + `"a","speed":4.1}`, prefix + `"a","speed":"1"}`,
		prefix + `"a","stream_format":"sse"}`, prefix + `"a","instructions":[]}`,
		prefix + `"` + strings.Repeat("字", 4097) + `"}`,
	} {
		_, err := OpenAISpeechUsage([]byte(invalid))
		require.Error(t, err)
	}
	units, err := OpenAISpeechUsage([]byte(prefix + `"` + strings.Repeat("字", 4096) + `","speed":0.25,"stream_format":"audio"}`))
	require.NoError(t, err)
	require.InDelta(t, 0.004096, units.DurationOrUnits, 1e-12)
}

func TestOpenAISpeechFormats(t *testing.T) {
	for format, data := range map[string]string{
		"mp3": "\xff\xfb\x90\x64sampledata", "opus": "OggS...OpusHead", "aac": "\xff\xf1\x50\x80",
		"flac": "fLaCsample", "wav": "RIFF....WAVEdata", "pcm": "\x10\x02\x01\x00",
	} {
		t.Run(format, func(t *testing.T) {
			require.True(t, validSpeechAudio(format, "application/octet-stream", []byte(data)))
			require.False(t, validSpeechAudio(format, "text/html", []byte(data)))
			require.False(t, validSpeechAudio(format, "audio/mpeg", []byte(`{"error":"bad!"}`)))
			require.False(t, validSpeechAudio(format, "audio/mpeg", nil))
		})
	}
}

func TestSpeechCapabilityIsOptInAndOpenAIAPIKeyOnly(t *testing.T) {
	a := &Account{Type: AccountTypeAPIKey, Platform: PlatformOpenAI}
	require.False(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySpeech))
	a.Credentials = map[string]any{"openai_capabilities": []any{"speech"}}
	require.True(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySpeech))
	require.False(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
	a.Type = AccountTypeOAuth
	require.False(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySpeech))
	a.Type, a.Platform = AccountTypeAPIKey, PlatformGrok
	require.False(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySpeech))
}
