package service

import (
	"context"
	"encoding/base64"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

const (
	// agentSiteCacheTTL 也是代理改品牌后的最长生效延迟。
	agentSiteCacheTTL    = 30 * time.Second
	agentSiteLoadTimeout = 2 * time.Second

	agentSiteNameMaxLength            = 50
	agentSiteLogoMaxBytes             = 100 * 1024
	agentAnnouncementTitleMaxLength   = 100
	agentAnnouncementContentMaxLength = 5000
)

var agentSiteLogoTypes = []string{"png", "jpeg", "gif", "webp", "svg+xml", "x-icon", "vnd.microsoft.icon"}

// AgentBrand 是代理给自己站点设置的品牌和公告。站名为空表示整站跟随主站。
type AgentBrand struct {
	SiteName            string `json:"site_name"`
	SiteLogo            string `json:"site_logo"`
	AnnouncementTitle   string `json:"announcement_title"`
	AnnouncementContent string `json:"announcement_content"`
}

// AgentSite 是代理域名对应的站点。代理没设置品牌或已停用时 SiteName 为空。
type AgentSite struct {
	AgentID  int64
	SiteName string
	SiteLogo string
}

// apply 把主站的公开设置改成代理域名该显示的样子。
func (site *AgentSite) apply(settings *PublicSettings) {
	// 接口地址不能用主站的，前端会改用当前域名。否则代理的客户在"API 密钥"页拿到的是主站地址，
	// 也会发现主站卖得更便宜。
	settings.APIBaseURL = ""
	settings.CustomEndpoints = ""
	if site.SiteName == "" {
		return
	}
	settings.SiteName = site.SiteName
	settings.SiteLogo = site.SiteLogo
	// 副标题和自定义首页写的是主站自己的品牌，去掉后前端用默认首页，才会显示代理的站名
	settings.SiteSubtitle = ""
	settings.HomeContent = ""
}

type agentSiteReader interface {
	// ListSites 返回所有代理域名对应的站点，键是域名。
	ListSites(ctx context.Context) (map[string]AgentSite, error)
}

// agentSiteResolver 按访问的域名找代理站点，每次打开页面都会用到。
// 整表缓存而不是按域名缓存：Host 头由访客控制，按域名缓存会被随意撑大。
type agentSiteResolver struct {
	reader agentSiteReader

	mu        sync.Mutex
	sites     map[string]AgentSite
	expiresAt time.Time
}

// ForHost 返回 nil 表示不是代理域名。查询失败时沿用上一次的结果。
func (r *agentSiteResolver) ForHost(ctx context.Context, host string) *AgentSite {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !time.Now().Before(r.expiresAt) {
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentSiteLoadTimeout)
		defer cancel()
		if sites, err := r.reader.ListSites(loadCtx); err != nil {
			logger.L().Warn("agent.sites_load_failed", zap.Error(err))
		} else {
			r.sites = sites
		}
		// 失败也等下一轮再试，避免数据库不可用时每次打开页面都卡在这里
		r.expiresAt = time.Now().Add(agentSiteCacheTTL)
	}
	site, ok := r.sites[normalizeHost(host)]
	if !ok {
		return nil
	}
	return &site
}

// ApplyHostSettings 在代理域名上把公开设置换成代理站的，主站域名不变。
func (s *SettingService) ApplyHostSettings(ctx context.Context, host string, settings *PublicSettings) {
	if site := s.agentSites.ForHost(ctx, host); site != nil {
		site.apply(settings)
	}
}

// GetHostSettingsForInjection 实现 web.HostSettingsProvider，返回 nil 表示和主站一样。
func (s *SettingService) GetHostSettingsForInjection(ctx context.Context, host string) (any, error) {
	site := s.agentSites.ForHost(ctx, host)
	if site == nil {
		return nil, nil
	}
	settings, err := s.GetPublicSettings(ctx)
	if err != nil {
		return nil, err
	}
	site.apply(settings)
	return s.publicSettingsPayload(settings), nil
}

func (s *AgentService) GetBrand(ctx context.Context, userID int64) (*AgentBrand, error) {
	if err := s.requireAgent(ctx, userID); err != nil {
		return nil, err
	}
	brand, err := s.repo.Brand(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &brand, nil
}

func (s *AgentService) SetBrand(ctx context.Context, userID int64, brand AgentBrand) error {
	if err := s.requireActiveAgent(ctx, userID); err != nil {
		return err
	}
	brand.SiteName = strings.TrimSpace(brand.SiteName)
	brand.AnnouncementTitle = strings.TrimSpace(brand.AnnouncementTitle)
	brand.AnnouncementContent = strings.TrimSpace(brand.AnnouncementContent)
	if err := validateAgentBrand(brand); err != nil {
		return err
	}
	return s.repo.SetBrand(ctx, userID, brand)
}

func validateAgentBrand(brand AgentBrand) error {
	if utf8.RuneCountInString(brand.SiteName) > agentSiteNameMaxLength || strings.ContainsFunc(brand.SiteName, unicode.IsControl) {
		return ErrAgentSiteNameInvalid
	}
	if brand.SiteName == "" && brand != (AgentBrand{}) {
		return ErrAgentSiteNameRequired
	}
	if brand.SiteLogo != "" && !isAgentLogoValid(brand.SiteLogo) {
		return ErrAgentSiteLogoInvalid
	}
	if (brand.AnnouncementTitle == "") != (brand.AnnouncementContent == "") ||
		utf8.RuneCountInString(brand.AnnouncementTitle) > agentAnnouncementTitleMaxLength ||
		utf8.RuneCountInString(brand.AnnouncementContent) > agentAnnouncementContentMaxLength {
		return ErrAgentAnnouncementInvalid
	}
	return nil
}

// isAgentLogoValid 只接受直接上传的图片：外部链接能被代理随时换掉，还能记录访客。
func isAgentLogoValid(logo string) bool {
	header, data, found := strings.Cut(logo, ";base64,")
	imageType, isImage := strings.CutPrefix(header, "data:image/")
	if !found || !isImage || !slices.Contains(agentSiteLogoTypes, imageType) {
		return false
	}
	if base64.StdEncoding.DecodedLen(len(data)) > agentSiteLogoMaxBytes+2 {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(data)
	return err == nil && len(decoded) > 0 && len(decoded) <= agentSiteLogoMaxBytes
}

// ListSiteAnnouncements 返回代理站的公告。ok 为 false 表示该域名显示主站的公告。
func (s *AgentService) ListSiteAnnouncements(ctx context.Context, host string, userID int64, unreadOnly bool) (items []UserAnnouncement, ok bool, err error) {
	site := s.brandedSite(ctx, host)
	if site == nil {
		return nil, false, nil
	}
	announcement, err := s.repo.SiteAnnouncement(ctx, site.AgentID, userID)
	if err != nil {
		return nil, true, err
	}
	if announcement == nil || (unreadOnly && announcement.ReadAt != nil) {
		return []UserAnnouncement{}, true, nil
	}
	return []UserAnnouncement{*announcement}, true, nil
}

// MarkSiteAnnouncementRead 把代理站的公告标为已读。ok 为 false 表示该域名显示主站的公告。
func (s *AgentService) MarkSiteAnnouncementRead(ctx context.Context, host string, userID, announcementID int64) (ok bool, err error) {
	site := s.brandedSite(ctx, host)
	if site == nil {
		return false, nil
	}
	return true, s.repo.MarkSiteAnnouncementRead(ctx, site.AgentID, userID, announcementID)
}

func (s *AgentService) brandedSite(ctx context.Context, host string) *AgentSite {
	if s == nil {
		return nil
	}
	if site := s.sites.ForHost(ctx, host); site != nil && site.SiteName != "" {
		return site
	}
	return nil
}
