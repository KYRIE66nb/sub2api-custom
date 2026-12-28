//go:build unit

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type agentBrandRepoStub struct {
	agentRepoStub
	sites   map[string]AgentSite
	siteErr error
	loads   int
	saved   []AgentBrand
}

func (r *agentBrandRepoStub) ListSites(context.Context) (map[string]AgentSite, error) {
	r.loads++
	return r.sites, r.siteErr
}

func (r *agentBrandRepoStub) SetBrand(_ context.Context, _ int64, brand AgentBrand) error {
	r.saved = append(r.saved, brand)
	return nil
}

func agentLogo(imageType string, size int) string {
	return "data:image/" + imageType + ";base64," + base64.StdEncoding.EncodeToString(make([]byte, size))
}

func TestAgentService_SetBrand(t *testing.T) {
	logo := agentLogo("png", 100)
	for _, tt := range []struct {
		name  string
		brand AgentBrand
		want  error
	}{
		{"只填站名", AgentBrand{SiteName: "代理站"}, nil},
		{"全部清空，恢复主站品牌", AgentBrand{}, nil},
		{"站名 50 个字", AgentBrand{SiteName: strings.Repeat("站", 50)}, nil},
		{"站名 51 个字", AgentBrand{SiteName: strings.Repeat("站", 51)}, ErrAgentSiteNameInvalid},
		{"站名带换行", AgentBrand{SiteName: "a\nb"}, ErrAgentSiteNameInvalid},
		{"只有 Logo 没有站名", AgentBrand{SiteLogo: logo}, ErrAgentSiteNameRequired},
		{"只有公告没有站名", AgentBrand{AnnouncementTitle: "t", AnnouncementContent: "c"}, ErrAgentSiteNameRequired},
		{"Logo 正好 100 KB", AgentBrand{SiteName: "s", SiteLogo: agentLogo("webp", 100*1024)}, nil},
		{"Logo 超过 100 KB", AgentBrand{SiteName: "s", SiteLogo: agentLogo("png", 100*1024+1)}, ErrAgentSiteLogoInvalid},
		{"SVG Logo", AgentBrand{SiteName: "s", SiteLogo: agentLogo("svg+xml", 100)}, nil},
		{"Logo 是外部链接", AgentBrand{SiteName: "s", SiteLogo: "https://evil.example.com/a.png"}, ErrAgentSiteLogoInvalid},
		{"Logo 不是图片", AgentBrand{SiteName: "s", SiteLogo: "data:text/html;base64,PGI+"}, ErrAgentSiteLogoInvalid},
		{"Logo 内容不是 base64", AgentBrand{SiteName: "s", SiteLogo: `data:image/png;base64,"><script>`}, ErrAgentSiteLogoInvalid},
		{"Logo 是空文件", AgentBrand{SiteName: "s", SiteLogo: agentLogo("png", 0)}, ErrAgentSiteLogoInvalid},
		{"公告只有标题", AgentBrand{SiteName: "s", AnnouncementTitle: "t"}, ErrAgentAnnouncementInvalid},
		{"公告只有内容", AgentBrand{SiteName: "s", AnnouncementContent: "c"}, ErrAgentAnnouncementInvalid},
		{"公告标题过长", AgentBrand{SiteName: "s", AnnouncementTitle: strings.Repeat("题", 101), AnnouncementContent: "c"}, ErrAgentAnnouncementInvalid},
		{"公告内容过长", AgentBrand{SiteName: "s", AnnouncementTitle: "t", AnnouncementContent: strings.Repeat("字", 5001)}, ErrAgentAnnouncementInvalid},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &agentBrandRepoStub{agentRepoStub: agentRepoStub{agentID: 7, active: true}}
			err := NewAgentService(repo, nil, nil).SetBrand(context.Background(), 7, tt.brand)
			if tt.want != nil {
				require.ErrorIs(t, err, tt.want)
				require.Empty(t, repo.saved)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []AgentBrand{tt.brand}, repo.saved)
		})
	}

	repo := &agentBrandRepoStub{agentRepoStub: agentRepoStub{agentID: 7, active: true}}
	svc := NewAgentService(repo, nil, nil)
	require.NoError(t, svc.SetBrand(context.Background(), 7, AgentBrand{SiteName: " 站 ", AnnouncementTitle: " t ", AnnouncementContent: "\nc\n"}))
	require.Equal(t, []AgentBrand{{SiteName: "站", AnnouncementTitle: "t", AnnouncementContent: "c"}}, repo.saved)
	require.ErrorIs(t, svc.SetBrand(context.Background(), 8, AgentBrand{SiteName: "s"}), ErrAgentRequired)
	repo.active = false
	require.ErrorIs(t, svc.SetBrand(context.Background(), 7, AgentBrand{SiteName: "s"}), ErrAgentDisabled)
	require.Len(t, repo.saved, 1)
}

func TestAgentSiteResolver_CachesAndSurvivesFailures(t *testing.T) {
	ctx := context.Background()
	repo := &agentBrandRepoStub{sites: map[string]AgentSite{"shop.example.com": {AgentID: 7}, "main.example.com:8443": {AgentID: 8}}}
	r := &agentSiteResolver{reader: repo}
	for host, want := range map[string]int64{
		"shop.example.com": 7, "SHOP.example.com:443": 7, "main.example.com:8443": 8,
		"main.example.com": 0, "evil.example.com": 0, "": 0,
	} {
		site := r.ForHost(ctx, host)
		if want == 0 {
			require.Nil(t, site, host)
			continue
		}
		require.NotNil(t, site, host)
		require.Equal(t, want, site.AgentID, host)
	}
	require.Equal(t, 1, repo.loads, "不管访问什么域名，缓存期内只查一次库")

	repo.siteErr = errors.New("db down")
	r.expiresAt = time.Time{}
	require.NotNil(t, r.ForHost(ctx, "shop.example.com"), "数据库出错时沿用上一次的结果")
	r.ForHost(ctx, "shop.example.com")
	require.Equal(t, 2, repo.loads, "出错后也要等下一轮，不能每次打开页面都重试")
	require.Nil(t, (*agentSiteResolver)(nil).ForHost(ctx, "shop.example.com"))
}

func TestSettingService_AgentDomainShowsAgentBrand(t *testing.T) {
	ctx := context.Background()
	settingRepo := &settingRepoStub{values: map[string]string{
		SettingKeySiteName:        "Main Site",
		SettingKeySiteLogo:        "data:image/png;base64,bWFpbg==",
		SettingKeySiteSubtitle:    "Main subtitle",
		SettingKeyHomeContent:     "<h1>Main home</h1>",
		SettingKeyAPIBaseURL:      "https://main.example.com",
		SettingKeyCustomEndpoints: `[{"name":"backup","endpoint":"https://backup.main.example.com"}]`,
	}}
	settings := NewSettingService(settingRepo, &config.Config{})
	NewAgentService(&agentBrandRepoStub{sites: map[string]AgentSite{
		"shop.example.com":  {AgentID: 7, SiteName: "代理站", SiteLogo: "data:image/png;base64,c2hvcA=="},
		"plain.example.com": {AgentID: 8},
	}}, nil, settings)

	type view struct{ name, logo, subtitle, home, api, endpoints string }
	mainLogo := settingRepo.values[SettingKeySiteLogo]
	for host, want := range map[string]view{
		"main.example.com":  {"Main Site", mainLogo, "Main subtitle", "<h1>Main home</h1>", "https://main.example.com", settingRepo.values[SettingKeyCustomEndpoints]},
		"plain.example.com": {"Main Site", mainLogo, "Main subtitle", "<h1>Main home</h1>", "", ""},
		"shop.example.com":  {"代理站", "data:image/png;base64,c2hvcA==", "", "", "", ""},
	} {
		public, err := settings.GetPublicSettings(ctx)
		require.NoError(t, err)
		settings.ApplyHostSettings(ctx, host, public)
		require.Equal(t, want, view{public.SiteName, public.SiteLogo, public.SiteSubtitle, public.HomeContent, public.APIBaseURL, public.CustomEndpoints}, host)

		injected, err := settings.GetHostSettingsForInjection(ctx, host)
		require.NoError(t, err)
		if host == "main.example.com" {
			require.Nil(t, injected, "主站继续用原来的页面缓存")
			continue
		}
		payload, err := json.Marshal(injected)
		require.NoError(t, err)
		require.NotContains(t, string(payload), "main.example.com", "页面源码里也不能带主站地址")
		require.Equal(t, want.name, injected.(*PublicSettingsInjectionPayload).SiteName, host)
	}
}
