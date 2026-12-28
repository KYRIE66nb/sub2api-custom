//go:build unit

package handler

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type speechTestUpstream struct {
	service.HTTPUpstream
	ids      []int64
	response []byte
}

func (u *speechTestUpstream) Do(_ *http.Request, _ string, id int64, _ int) (*http.Response, error) {
	u.ids = append(u.ids, id)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"audio/mpeg"}}, Body: io.NopCloser(bytes.NewReader(u.response))}, nil
}

func TestSpeechGatewaySchedulingAndBilling(t *testing.T) {
	audio := []byte("ID3\x04\x00\x00\x00\x00\x00\x00\xff\xfb\x90\x64")
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	groupID := int64(31)
	price := 25.0
	group := &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 0.2, AudioTTSPricePerMillionChars: &price}
	account := func(id int64, capability string) service.Account {
		return service.Account{ID: id, GroupIDs: []int64{groupID}, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
			Status: service.StatusActive, Schedulable: true, Priority: int(id), Credentials: map[string]any{
				"base_url": "https://api.example.com/v1", "api_key": "test-key", "openai_capabilities": []string{capability},
			}}
	}
	repo := openAIImagesFailoverAccountRepo{accounts: []service.Account{account(1, "chat_completions"), account(2, "speech")}}
	upstream := &speechTestUpstream{}
	cache := newHandlerInflightCache(100)
	billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	logs := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 4)}
	charges := &compatStreamUsageBillingRepo{}
	gw := service.NewOpenAIGatewayService(repo, logs, charges, nil, nil, nil, nil, cfg,
		nil, nil, service.NewBillingService(cfg, nil), nil, nil, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
	h := NewOpenAIGatewayHandler(gw, service.NewConcurrencyService(nil), billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
	router := gin.New()
	router.POST("/v1/audio/speech", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 99, UserID: 100, GroupID: &groupID, Group: group, User: &service.User{ID: 100, Status: service.StatusActive, Balance: 100}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 100})
	}, InboundEndpointMiddleware(), h.Speech)
	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Zero(t, cache.count())
		return w
	}
	const body = `{"model":"tts-1","input":"你好","voice":"marin"}`
	require.Equal(t, 400, call(`{"model":"tts-1","input":"a","input":"b","voice":"marin"}`).Code)
	require.Empty(t, upstream.ids)
	upstream.response = []byte(`{"error":"not audio"}`)
	require.Equal(t, 502, call(body).Code)
	require.Empty(t, charges.commands)
	require.Empty(t, logs.created)
	upstream.response = audio
	w := call(body)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, []int64{2, 2}, upstream.ids)
	require.Equal(t, audio, w.Body.Bytes())
	require.Equal(t, "audio/mpeg", w.Header().Get("Content-Type"))
	require.Len(t, charges.commands, 1)
	require.InDelta(t, 0.00001, charges.commands[0].BalanceCost, 1e-12)
	require.Len(t, logs.created, 1)
	log := <-logs.created
	require.Equal(t, "tts-1", log.Model)
	require.Equal(t, int64(2), log.AccountID)
	require.Equal(t, "/v1/audio/speech", *log.InboundEndpoint)
	require.Equal(t, "/v1/audio/speech", *log.UpstreamEndpoint)
	require.InDelta(t, 0.00005, log.TotalCost, 1e-12)
	require.InDelta(t, 0.00001, log.ActualCost, 1e-12)
}
