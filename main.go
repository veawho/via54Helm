package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed static/*
var staticFiles embed.FS

var validModuleID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)

// --- Data Contracts ---

type NavItem struct {
	Label string `json:"label"`
	Path  string `json:"path"`
	Icon  string `json:"icon,omitempty"`
}

type DashboardWidget struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Endpoint   string `json:"endpoint"`
	RefreshSec int    `json:"refresh_sec,omitempty"`
}

type ModuleUI struct {
	MountMode        string            `json:"mount_mode"`
	BasePath         string            `json:"base_path"`
	NavItems         []NavItem         `json:"nav_items,omitempty"`
	DashboardWidgets []DashboardWidget `json:"dashboard_widgets,omitempty"`
}

type ModuleMCP struct {
	Transport    string   `json:"transport"`
	Endpoint     string   `json:"endpoint,omitempty"`
	Policy       string   `json:"policy,omitempty"`
	AllowedTools []string `json:"allowed_tools,omitempty"`
}

type ModuleEvents struct {
	Publishes   []string `json:"publishes,omitempty"`
	Subscribes  []string `json:"subscribes,omitempty"`
	WebhookPath string   `json:"webhook_path,omitempty"`
}

type ModuleManifest struct {
	SchemaVersion string        `json:"schema_version"`
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	Description   string        `json:"description,omitempty"`
	Version       string        `json:"version"`
	Category      string        `json:"category"`
	Standalone    bool          `json:"standalone"`
	RiskTier      string        `json:"risk_tier"`
	UI            *ModuleUI     `json:"ui,omitempty"`
	MCP           *ModuleMCP    `json:"mcp,omitempty"`
	Events        *ModuleEvents `json:"events,omitempty"`
}

type RegisteredModule struct {
	ID           string         `json:"id"`
	BaseURL      string         `json:"base_url"`
	Enabled      bool           `json:"enabled"`
	Healthy      bool           `json:"healthy"`
	LastChecked  string         `json:"last_checked"`
	RegisteredAt string         `json:"registered_at"`
	Manifest     ModuleManifest `json:"manifest"`
}

type CanonicalIDs struct {
	BrandID       string `json:"brand_id,omitempty"`
	CampaignID    string `json:"campaign_id,omitempty"`
	ContentID     string `json:"content_id,omitempty"`
	PublicationID string `json:"publication_id,omitempty"`
	VisitorKey    string `json:"visitor_key,omitempty"`
	LeadID        string `json:"lead_id,omitempty"`
}

var BrandDisplayNames = map[string]string{
	"acme_health_cn":  "Acme Health 国内医药+O2O（示例）",
	"nova_ev_global":  "NovaEV 全球出海（示例）",
	"crest_fin_cn":    "Crest Wealth 投顾合规（示例）",
	"lumina_home_cn":  "Lumina 消费电子国内（示例）",
	"apex_b2b_export": "ApexEquip 工业设备出海（示例）",
}

func inferBrandID(ev AttributionEvent) string {
	if b := strings.TrimSpace(ev.Canonical.BrandID); b != "" {
		return b
	}
	if ev.Data != nil {
		if b, ok := ev.Data["brand_id"].(string); ok && strings.TrimSpace(b) != "" {
			return strings.TrimSpace(b)
		}
	}
	hay := strings.ToLower(strings.TrimSpace(ev.Canonical.CampaignID))
	if ev.Data != nil {
		for _, k := range []string{"title", "post_title", "url", "query", "message", "store_name", "product_title"} {
			if s, ok := ev.Data[k].(string); ok && s != "" {
				hay += " " + strings.ToLower(s)
			}
		}
	}
	switch {
	case strings.Contains(hay, "acme_health") || strings.Contains(hay, "acme health"):
		return "acme_health_cn"
	case strings.Contains(hay, "nova_ev") || strings.Contains(hay, "novaev"):
		return "nova_ev_global"
	case strings.Contains(hay, "crest_fin") || strings.Contains(hay, "crest wealth"):
		return "crest_fin_cn"
	case strings.Contains(hay, "lumina_home") || strings.Contains(hay, "lumina"):
		return "lumina_home_cn"
	case strings.Contains(hay, "apex_b2b") || strings.Contains(hay, "apexequip"):
		return "apex_b2b_export"
	}
	return ""
}

type AttributionEvent struct {
	SpecVersion string                 `json:"specversion"`
	ID          string                 `json:"id"`
	Source      string                 `json:"source"`
	Type        string                 `json:"type"`
	Time        string                 `json:"time"`
	Canonical   CanonicalIDs           `json:"canonical"`
	Data        map[string]interface{} `json:"data"`
}

type AttributionLineage struct {
	ContentID         string                   `json:"content_id"`
	BrandID           string                   `json:"brand_id,omitempty"`
	CampaignID        string                   `json:"campaign_id,omitempty"`
	Title             string                   `json:"title,omitempty"`
	Publications      []map[string]interface{} `json:"publications"`
	Visits            int                      `json:"visits"`
	UniqueIPs         int                      `json:"unique_ips"`
	PlatformViews     int                      `json:"platform_views"`
	PlatformLikes     int                      `json:"platform_likes"`
	PlatformFavorites int                      `json:"platform_favorites"`
	PlatformComments  int                      `json:"platform_comments"`
	PlatformShares    int                      `json:"platform_shares"`
	AICrawls          int                      `json:"ai_crawls"`
	AIBotCounts       map[string]int           `json:"ai_bot_counts"`
	GEOSamples        int                      `json:"geo_samples"`
	GEOCitedCount     int                      `json:"geo_cited_count"`
	RefreshAlerts     int                      `json:"refresh_alerts"`
	Leads             int                      `json:"leads"`
	HotLeads          int                      `json:"hot_leads"`
	Conversions       int                      `json:"conversions"`
	RevenueRMB        float64                  `json:"revenue_rmb"`
	Timeline          []AttributionEvent       `json:"timeline"`
}

func asInt(v interface{}) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}

// --- Hub Kernel ---

type HubServer struct {
	mu         sync.RWMutex
	auditMu    sync.Mutex
	dataDir    string
	apiToken   string
	rbac       *RBACStore
	brands     *BrandStore
	llm        *LLMGateway
	scheduler  *SchedulerEngine
	modules    map[string]*RegisteredModule
	events     []AttributionEvent
	sseClients map[chan AttributionEvent]struct{}
	httpClient *http.Client
	eventSeq   int64
}

func NewHubServer(dataDir string) (*HubServer, error) {
	return NewHubServerWithToken(dataDir, "")
}

func NewHubServerWithToken(dataDir, apiToken string) (*HubServer, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	rbacStore, err := NewRBACStore(dataDir)
	if err != nil {
		return nil, err
	}
	brandStore, err := NewBrandStore(dataDir)
	if err != nil {
		return nil, err
	}
	h := &HubServer{
		dataDir:    dataDir,
		apiToken:   strings.TrimSpace(apiToken),
		rbac:       rbacStore,
		brands:     brandStore,
		llm:        NewLLMGateway(dataDir),
		modules:    make(map[string]*RegisteredModule),
		events:     make([]AttributionEvent, 0, 256),
		sseClients: make(map[chan AttributionEvent]struct{}),
		httpClient: &http.Client{Timeout: 8 * time.Second},
	}
	h.scheduler = NewSchedulerEngine(h)
	if err := h.loadState(); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *HubServer) registryPath() string { return filepath.Join(h.dataDir, "registry.json") }
func (h *HubServer) walPath() string      { return filepath.Join(h.dataDir, "events.wal.jsonl") }

func (h *HubServer) loadState() error {
	if raw, err := os.ReadFile(h.registryPath()); err == nil {
		var list []*RegisteredModule
		if jErr := json.Unmarshal(raw, &list); jErr == nil {
			for _, m := range list {
				h.modules[m.ID] = m
			}
		}
	}
	f, err := os.Open(h.walPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev AttributionEvent
		if err := json.Unmarshal([]byte(line), &ev); err == nil {
			h.events = append(h.events, ev)
			h.eventSeq++
		}
	}
	return sc.Err()
}

func (h *HubServer) reloadState() (int, error) {
	events := make([]AttributionEvent, 0, 256)
	var seq int64
	if f, err := os.Open(h.walPath()); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var ev AttributionEvent
			if err := json.Unmarshal([]byte(line), &ev); err == nil {
				events = append(events, ev)
				seq++
			}
		}
		if err := sc.Err(); err != nil {
			return 0, err
		}
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	_ = h.brands.Reload()
	h.mu.Lock()
	h.events = events
	h.eventSeq = seq
	h.mu.Unlock()
	return len(events), nil
}

func (h *HubServer) saveRegistryLocked() error {
	list := make([]*RegisteredModule, 0, len(h.modules))
	for _, m := range h.modules {
		list = append(list, m)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := h.registryPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, h.registryPath())
}

func (h *HubServer) appendEventWAL(ev AttributionEvent) error {
	f, err := os.OpenFile(h.walPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

func (h *HubServer) checkAuthorized(r *http.Request) bool {
	if h.apiToken == "" {
		return true
	}
	supplied := strings.TrimSpace(r.Header.Get("X-Via54-Token"))
	if supplied == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			supplied = strings.TrimSpace(auth[7:])
		}
	}
	if len(supplied) != len(h.apiToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(supplied), []byte(h.apiToken)) == 1
}

func (h *HubServer) fetchRemoteManifest(baseURL string) (ModuleManifest, bool, error) {
	var manifest ModuleManifest
	clean := strings.TrimRight(baseURL, "/")
	resp, err := h.httpClient.Get(clean + "/manifest.json")
	if err != nil {
		return manifest, false, fmt.Errorf("fetch manifest failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return manifest, false, fmt.Errorf("manifest returned status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		return manifest, false, fmt.Errorf("decode manifest failed: %w", err)
	}
	if !validModuleID.MatchString(manifest.ID) {
		return manifest, false, fmt.Errorf("invalid manifest id %q", manifest.ID)
	}
	healthy := h.checkHealth(clean)
	return manifest, healthy, nil
}

func (h *HubServer) checkHealth(baseURL string) bool {
	resp, err := h.httpClient.Get(strings.TrimRight(baseURL, "/") + "/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func (h *HubServer) RegisterModule(baseURL string, overrideManifest *ModuleManifest) (*RegisteredModule, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("base_url must be a valid http(s) URL")
	}
	cleanURL := strings.TrimRight(baseURL, "/")
	var manifest ModuleManifest
	var healthy bool
	if overrideManifest != nil && overrideManifest.ID != "" {
		manifest = *overrideManifest
		healthy = h.checkHealth(cleanURL)
	} else {
		manifest, healthy, err = h.fetchRemoteManifest(cleanURL)
		if err != nil {
			return nil, err
		}
	}
	if !validModuleID.MatchString(manifest.ID) {
		return nil, fmt.Errorf("invalid module id %q", manifest.ID)
	}
	if manifest.UI == nil {
		manifest.UI = &ModuleUI{MountMode: "subpath_proxy", BasePath: "/m/" + manifest.ID + "/"}
	} else if manifest.UI.BasePath == "" && manifest.UI.MountMode == "subpath_proxy" {
		manifest.UI.BasePath = "/m/" + manifest.ID + "/"
	}

	now := time.Now().UTC().Format(time.RFC3339)
	h.mu.Lock()
	defer h.mu.Unlock()
	regAt := now
	if existing, ok := h.modules[manifest.ID]; ok {
		regAt = existing.RegisteredAt
	}
	rec := &RegisteredModule{
		ID:           manifest.ID,
		BaseURL:      cleanURL,
		Enabled:      true,
		Healthy:      healthy,
		LastChecked:  now,
		RegisteredAt: regAt,
		Manifest:     manifest,
	}
	h.modules[manifest.ID] = rec
	if err := h.saveRegistryLocked(); err != nil {
		return nil, err
	}
	return rec, nil
}

func (h *HubServer) PublishEvent(ev AttributionEvent) (AttributionEvent, error) {
	if ev.Type == "" || ev.Source == "" {
		return ev, errors.New("event type and source are required")
	}
	if ev.SpecVersion == "" {
		ev.SpecVersion = "1.0"
	}
	if ev.Time == "" {
		ev.Time = time.Now().UTC().Format(time.RFC3339)
	}
	if ev.Data == nil {
		ev.Data = map[string]interface{}{}
	}

	h.mu.Lock()
	h.eventSeq++
	if ev.ID == "" {
		ev.ID = fmt.Sprintf("evt_%d_%d", time.Now().UnixMilli(), h.eventSeq)
	}
	if err := h.appendEventWAL(ev); err != nil {
		h.mu.Unlock()
		return ev, err
	}
	h.events = append(h.events, ev)

	subs := make([]*RegisteredModule, 0)
	for _, m := range h.modules {
		if !m.Enabled || m.Manifest.Events == nil || m.Manifest.Events.WebhookPath == "" {
			continue
		}
		if m.ID == ev.Source {
			continue
		}
		for _, subType := range m.Manifest.Events.Subscribes {
			if subType == ev.Type || subType == "*" {
				subs = append(subs, m)
				break
			}
		}
	}
	listeners := make([]chan AttributionEvent, 0, len(h.sseClients))
	for ch := range h.sseClients {
		listeners = append(listeners, ch)
	}
	h.mu.Unlock()

	for _, ch := range listeners {
		select {
		case ch <- ev:
		default:
		}
	}

	if len(subs) > 0 {
		payload, _ := json.Marshal(ev)
		for _, m := range subs {
			target := strings.TrimRight(m.BaseURL, "/") + "/" + strings.TrimLeft(m.Manifest.Events.WebhookPath, "/")
			go func(urlStr string, body []byte) {
				req, err := http.NewRequest(http.MethodPost, urlStr, bytes.NewReader(body))
				if err != nil {
					return
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Via54-Hub-Event", ev.Type)
				resp, err := h.httpClient.Do(req)
				if err == nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
			}(target, payload)
		}
	}

	return ev, nil
}

func (h *HubServer) ComputeAttribution(contentID string) AttributionLineage {
	h.mu.RLock()
	defer h.mu.RUnlock()

	lin := AttributionLineage{
		ContentID:    contentID,
		Publications: make([]map[string]interface{}, 0),
		AIBotCounts:  make(map[string]int),
		Timeline:     make([]AttributionEvent, 0),
	}
	ipSet := make(map[string]struct{})
	pubSeen := make(map[string]bool)

	for _, ev := range h.events {
		if contentID != "" && ev.Canonical.ContentID != contentID {
			continue
		}
		lin.Timeline = append(lin.Timeline, ev)
		if lin.BrandID == "" {
			if b := inferBrandID(ev); b != "" {
				lin.BrandID = b
			}
		}
		if lin.CampaignID == "" && ev.Canonical.CampaignID != "" {
			lin.CampaignID = ev.Canonical.CampaignID
		}
		switch ev.Type {
		case "content.ready":
			if t, ok := ev.Data["title"].(string); ok && t != "" {
				lin.Title = t
			}
		case "post.published", "site.published":
			pid := ev.Canonical.PublicationID
			if pid == "" {
				pid = ev.ID
			}
			if !pubSeen[pid] {
				pubSeen[pid] = true
				lin.Publications = append(lin.Publications, map[string]interface{}{
					"publication_id": pid,
					"platform":       ev.Data["platform"],
					"tier":           ev.Data["tier"],
					"url":            ev.Data["url"],
					"time":           ev.Time,
				})
			}
		case "visit.attributed":
			lin.Visits++
			if iph, ok := ev.Data["ip_hash"].(string); ok && iph != "" {
				ipSet[iph] = struct{}{}
			}
		case "aibot.crawled":
			lin.AICrawls++
			bot, _ := ev.Data["bot_name"].(string)
			if bot == "" {
				bot = "unknown-ai-bot"
			}
			lin.AIBotCounts[bot]++
		case "engagement.synced":
			if _, hasDelta := ev.Data["delta_views"]; hasDelta {
				lin.PlatformViews += asInt(ev.Data["delta_views"])
				lin.PlatformLikes += asInt(ev.Data["delta_likes"])
				lin.PlatformFavorites += asInt(ev.Data["delta_favorites"])
				lin.PlatformComments += asInt(ev.Data["delta_comments"])
				lin.PlatformShares += asInt(ev.Data["delta_shares"])
			} else {
				lin.PlatformViews += asInt(ev.Data["views"])
				lin.PlatformLikes += asInt(ev.Data["likes"])
				lin.PlatformFavorites += asInt(ev.Data["favorites"])
				lin.PlatformComments += asInt(ev.Data["comments_count"])
				lin.PlatformShares += asInt(ev.Data["shares"])
			}
		case "geo.citation_sampled":
			lin.GEOSamples++
			if cited, ok := ev.Data["cited"].(bool); ok && cited {
				lin.GEOCitedCount++
			}
		case "geo.refresh_alert":
			lin.RefreshAlerts++
		case "lead.captured":
			lin.Leads++
			if tier, ok := ev.Data["intent_tier"].(string); ok && strings.EqualFold(tier, "HOT") {
				lin.HotLeads++
			}
		case "deal.converted":
			lin.Conversions++
			if rev, ok := ev.Data["amount_rmb"].(float64); ok {
				lin.RevenueRMB += rev
			}
		}
	}
	lin.UniqueIPs = len(ipSet)
	return lin
}

func (h *HubServer) ComputeOverview(days int, brandFilter ...string) map[string]interface{} {
	if days <= 0 || days > 90 {
		days = 7
	}
	brandID := ""
	if len(brandFilter) > 0 {
		b := strings.TrimSpace(brandFilter[0])
		if b != "" && b != "all" {
			brandID = b
		}
	}
	now := time.Now().UTC()
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	prevCutoff := now.Add(-time.Duration(days*2) * 24 * time.Hour)
	cut5m := now.Add(-5 * time.Minute)
	cut30m := now.Add(-30 * time.Minute)
	cut24h := now.Add(-24 * time.Hour)

	// Build time buckets (24 hourly buckets for 1d, else daily buckets)
	type bucket struct {
		Key              string  `json:"full_key"`
		Label            string  `json:"label"`
		Visits           int     `json:"visits"`
		AICrawls         int     `json:"ai_crawls"`
		GEOCited         int     `json:"geo_cited"`
		Engagement       int     `json:"engagement"`
		PlatformViews    int     `json:"platform_views"`
		PlatformLikes    int     `json:"platform_likes"`
		PlatformComments int     `json:"platform_comments"`
		Leads            int     `json:"leads"`
		HotLeads         int     `json:"hot_leads"`
		RevenueRMB       float64 `json:"revenue_rmb"`
	}
	buckets := make([]*bucket, 0)
	bMap := make(map[string]*bucket)
	if days == 1 {
		for i := 23; i >= 0; i-- {
			t := now.Add(-time.Duration(i) * time.Hour)
			k := t.Format("2006-01-02 15:00")
			b := &bucket{Key: k, Label: t.Format("15:00")}
			buckets = append(buckets, b)
			bMap[k] = b
		}
	} else {
		for i := days - 1; i >= 0; i-- {
			t := now.AddDate(0, 0, -i)
			k := t.Format("2006-01-02")
			b := &bucket{Key: k, Label: t.Format("01-02")}
			buckets = append(buckets, b)
			bMap[k] = b
		}
	}

	h.mu.RLock()
	eventsCopy := make([]AttributionEvent, len(h.events))
	copy(eventsCopy, h.events)
	h.mu.RUnlock()

	chanCounts := make(map[string]int)
	chanViews := make(map[string]int)
	chanVisits := make(map[string]int)
	chanLeads := make(map[string]int)
	botCounts := make(map[string]int)
	geoScores := make([]float64, 0)
	ipSet := make(map[string]struct{})
	visits, aiCrawls, geoCited, engViews, engLikes, engComments, leads, hotLeads, conversions := 0, 0, 0, 0, 0, 0, 0, 0, 0
	revenue := 0.0
	prevVisits, prevAICrawls, prevGEOCited, prevEngViews, prevLeads := 0, 0, 0, 0, 0
	prevRevenue := 0.0
	active5mSet := make(map[string]struct{})
	active30mSet := make(map[string]struct{})
	events24h := 0

	// Map content_id -> inferred brand_id so events carrying only content_id inherit brand scope
	cidBrand := make(map[string]string)
	for _, ev := range eventsCopy {
		if cid := ev.Canonical.ContentID; cid != "" {
			if b := inferBrandID(ev); b != "" {
				cidBrand[cid] = b
			}
		}
	}

	for _, ev := range eventsCopy {
		if brandID != "" {
			evBrand := inferBrandID(ev)
			if evBrand == "" && ev.Canonical.ContentID != "" {
				evBrand = cidBrand[ev.Canonical.ContentID]
			}
			if evBrand != brandID {
				continue
			}
		}
		t, err := time.Parse(time.RFC3339, ev.Time)
		if err != nil {
			t = now
		}
		if !t.Before(cut24h) {
			events24h++
		}
		if !t.Before(cut30m) {
			actorKey, _ := ev.Data["ip_hash"].(string)
			if actorKey == "" {
				actorKey = ev.Canonical.VisitorKey
			}
			if actorKey == "" {
				actorKey = ev.ID
			}
			active30mSet[actorKey] = struct{}{}
			if !t.Before(cut5m) {
				active5mSet[actorKey] = struct{}{}
			}
		}
		if t.Before(cutoff) {
			if !t.Before(prevCutoff) {
				switch ev.Type {
				case "visit.attributed":
					prevVisits++
				case "aibot.crawled":
					prevAICrawls++
				case "engagement.synced":
					if _, hasDelta := ev.Data["delta_views"]; hasDelta {
						prevEngViews += asInt(ev.Data["delta_views"])
					} else {
						prevEngViews += asInt(ev.Data["views"])
					}
				case "geo.citation_sampled":
					if cited, ok := ev.Data["cited"].(bool); ok && cited {
						prevGEOCited++
					}
				case "lead.captured":
					prevLeads++
				case "deal.converted":
					if rev, ok := ev.Data["amount_rmb"].(float64); ok {
						prevRevenue += rev
					}
				}
			}
			continue
		}
		var bKey string
		if days == 1 {
			bKey = t.UTC().Format("2006-01-02 15:00")
		} else {
			bKey = t.UTC().Format("2006-01-02")
		}
		b := bMap[bKey]

		switch ev.Type {
		case "content.ready":
			if sc, ok := ev.Data["geo_citability_score"].(float64); ok && sc > 0 {
				geoScores = append(geoScores, sc)
			}
		case "visit.attributed":
			visits++
			if iph, ok := ev.Data["ip_hash"].(string); ok && iph != "" {
				ipSet[iph] = struct{}{}
			}
			src, _ := ev.Data["utm_source"].(string)
			if src == "" {
				src = "(direct)"
			}
			chanCounts[src]++
			chanVisits[src]++
			if b != nil {
				b.Visits++
			}
		case "aibot.crawled":
			aiCrawls++
			bot, _ := ev.Data["bot_name"].(string)
			if bot == "" {
				bot = "AI Bot"
			}
			botCounts[bot]++
			if b != nil {
				b.AICrawls++
			}
		case "engagement.synced":
			v := asInt(ev.Data["views"])
			l := asInt(ev.Data["likes"])
			cm := asInt(ev.Data["comments_count"])
			if _, hasDelta := ev.Data["delta_views"]; hasDelta {
				v = asInt(ev.Data["delta_views"])
				l = asInt(ev.Data["delta_likes"])
				cm = asInt(ev.Data["delta_comments"])
			}
			engViews += v
			engLikes += l
			engComments += cm
			plat, _ := ev.Data["platform"].(string)
			if plat != "" {
				chanCounts[plat] += max(1, l+cm)
				chanViews[plat] += v
			}
			if b != nil {
				b.Engagement += v
				b.PlatformViews += v
				b.PlatformLikes += l
				b.PlatformComments += cm
			}
		case "geo.citation_sampled":
			if cited, ok := ev.Data["cited"].(bool); ok && cited {
				geoCited++
				if b != nil {
					b.GEOCited++
				}
			}
		case "lead.captured":
			leads++
			if sp, ok := ev.Data["source_platform"].(string); ok && sp != "" {
				chanLeads[sp]++
				chanCounts[sp] += 5
			}
			isHot := false
			if tier, ok := ev.Data["intent_tier"].(string); ok && strings.EqualFold(tier, "HOT") {
				hotLeads++
				isHot = true
			}
			if b != nil {
				b.Leads++
				if isHot {
					b.HotLeads++
				}
			}
		case "deal.converted":
			conversions++
			if rev, ok := ev.Data["amount_rmb"].(float64); ok {
				revenue += rev
				if b != nil {
					b.RevenueRMB += rev
				}
			}
		}
	}

	// Build sorted channel & AI bot slices
	type chanStat struct {
		Name   string `json:"name"`
		Hits   int    `json:"hits"`
		Views  int    `json:"views"`
		Visits int    `json:"visits"`
		Leads  int    `json:"leads"`
	}
	type kv struct {
		Name string `json:"name"`
		Hits int    `json:"hits"`
	}
	byChan := make([]chanStat, 0, len(chanCounts))
	for k, v := range chanCounts {
		byChan = append(byChan, chanStat{
			Name:   k,
			Hits:   v,
			Views:  chanViews[k],
			Visits: chanVisits[k],
			Leads:  chanLeads[k],
		})
	}
	sort.Slice(byChan, func(i, j int) bool {
		if byChan[i].Hits == byChan[j].Hits {
			return byChan[i].Name < byChan[j].Name
		}
		return byChan[i].Hits > byChan[j].Hits
	})
	if len(byChan) > 25 {
		byChan = byChan[:25]
	}
	toSorted := func(m map[string]int, limit int) []kv {
		out := make([]kv, 0, len(m))
		for k, v := range m {
			out = append(out, kv{Name: k, Hits: v})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Hits == out[j].Hits {
				return out[i].Name < out[j].Name
			}
			return out[i].Hits > out[j].Hits
		})
		if len(out) > limit {
			out = out[:limit]
		}
		return out
	}

	ids := h.ListContentIDs(brandID)
	contents := make([]AttributionLineage, 0, len(ids))
	publishedContents := 0
	for _, id := range ids {
		lin := h.ComputeAttribution(id)
		if len(lin.Publications) > 0 {
			publishedContents++
		}
		contents = append(contents, lin)
	}

	geoAvg := 82.0
	if len(geoScores) > 0 {
		sum := 0.0
		for _, s := range geoScores {
			sum += s
		}
		geoAvg = sum / float64(len(geoScores))
	}
	distCov := 0.0
	if len(contents) > 0 {
		distCov = float64(publishedContents) * 100.0 / float64(len(contents))
	}
	convHealth := 0.0
	if leads > 0 {
		convHealth = float64(hotLeads+conversions*2) * 100.0 / float64(leads*2)
		if convHealth > 100 {
			convHealth = 100
		}
	} else if len(contents) > 0 {
		convHealth = 50
	}

	pctDelta := func(cur, prev float64) interface{} {
		if prev <= 0 {
			if cur <= 0 {
				return 0.0
			}
			return 100.0
		}
		d := ((cur - prev) / prev) * 100.0
		return float64(int(d*10+0.5)) / 10.0
	}

	return map[string]interface{}{
		"days":         days,
		"brand_id":     brandID,
		"generated_at": now.Format(time.RFC3339),
		"realtime": map[string]interface{}{
			"active_5m":  len(active5mSet),
			"active_30m": len(active30mSet),
			"events_24h": events24h,
		},
		"deltas": map[string]interface{}{
			"visits":         pctDelta(float64(visits), float64(prevVisits)),
			"platform_views": pctDelta(float64(engViews), float64(prevEngViews)),
			"ai_crawls":      pctDelta(float64(aiCrawls), float64(prevAICrawls)),
			"geo_cited":      pctDelta(float64(geoCited), float64(prevGEOCited)),
			"leads":          pctDelta(float64(leads), float64(prevLeads)),
			"revenue_rmb":    pctDelta(revenue, prevRevenue),
		},
		"kpis": map[string]interface{}{
			"contents":          len(contents),
			"published_content": publishedContents,
			"visits":            visits,
			"unique_ips":        len(ipSet),
			"platform_views":    engViews,
			"platform_likes":    engLikes,
			"platform_comments": engComments,
			"ai_crawls":         aiCrawls,
			"geo_cited":         geoCited,
			"leads":             leads,
			"hot_leads":         hotLeads,
			"conversions":       conversions,
			"revenue_rmb":       revenue,
		},
		"health": map[string]interface{}{
			"geo_score":             int(geoAvg + 0.5),
			"distribution_coverage": int(distCov + 0.5),
			"conversion_health":     int(convHealth + 0.5),
		},
		"series":     buckets,
		"by_channel": byChan,
		"ai_bots":    toSorted(botCounts, 40),
		"contents":   contents,
	}
}

func (h *HubServer) ListContentIDs(brandFilter ...string) []string {
	brandID := ""
	if len(brandFilter) > 0 {
		b := strings.TrimSpace(brandFilter[0])
		if b != "" && b != "all" {
			brandID = b
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	cidBrand := make(map[string]string)
	for _, ev := range h.events {
		if cid := ev.Canonical.ContentID; cid != "" {
			if b := inferBrandID(ev); b != "" {
				cidBrand[cid] = b
			}
		}
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, ev := range h.events {
		if cid := ev.Canonical.ContentID; cid != "" {
			if brandID != "" && cidBrand[cid] != brandID {
				continue
			}
			if _, ok := seen[cid]; !ok {
				seen[cid] = struct{}{}
				out = append(out, cid)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (h *HubServer) ListBrandsSummary() []map[string]interface{} {
	h.mu.RLock()
	eventsCopy := make([]AttributionEvent, len(h.events))
	copy(eventsCopy, h.events)
	h.mu.RUnlock()

	seenBrands := make(map[string]bool)
	for _, ev := range eventsCopy {
		if b := inferBrandID(ev); b != "" {
			seenBrands[b] = true
		}
	}

	regList := h.brands.List()
	regMap := make(map[string]*BrandProfile, len(regList))
	order := make([]string, 0, len(regList)+len(seenBrands))
	added := make(map[string]bool)
	for _, b := range regList {
		regMap[b.BrandID] = b
		order = append(order, b.BrandID)
		added[b.BrandID] = true
	}
	extra := make([]string, 0)
	for b := range seenBrands {
		if !added[b] {
			extra = append(extra, b)
		}
	}
	sort.Strings(extra)
	order = append(order, extra...)

	out := make([]map[string]interface{}, 0, len(order))
	for _, bid := range order {
		ov := h.ComputeOverview(30, bid)
		kpis, _ := ov["kpis"].(map[string]interface{})
		prof := regMap[bid]
		name := BrandDisplayNames[bid]
		region := "cn"
		category := "综合品牌"
		focus := "balanced"
		compPack := "general"
		domain := ""
		aliases := []string{}
		competitors := []string{}
		defPrice := 299.0
		defBudget := 50000.0
		presetAcct := "xhs_medical_skincare_kol"
		desc := ""
		builtIn := false
		if prof != nil {
			name = prof.Name
			region = prof.Region
			category = prof.Category
			focus = prof.IndustryFocus
			compPack = prof.CompliancePack
			domain = prof.OfficialDomain
			aliases = prof.Aliases
			competitors = prof.Competitors
			defPrice = prof.DefaultPriceRMB
			defBudget = prof.DefaultBudgetRMB
			presetAcct = prof.PresetAccount
			desc = prof.Description
			builtIn = prof.BuiltIn
		}
		if name == "" {
			name = bid
		}
		out = append(out, map[string]interface{}{
			"brand_id":           bid,
			"name":               name,
			"region":             region,
			"category":           category,
			"industry_focus":     focus,
			"compliance_pack":    compPack,
			"official_domain":    domain,
			"aliases":            aliases,
			"competitors":        competitors,
			"default_price_rmb":  defPrice,
			"default_budget_rmb": defBudget,
			"preset_account":     presetAcct,
			"description":        desc,
			"built_in":           builtIn,
			"has_events":         seenBrands[bid],
			"kpis_30d":           kpis,
		})
	}
	return out
}

func (h *HubServer) CollectModuleWidgets() []map[string]interface{} {
	h.mu.RLock()
	mods := make([]*RegisteredModule, 0, len(h.modules))
	for _, m := range h.modules {
		if m.Enabled {
			mods = append(mods, m)
		}
	}
	h.mu.RUnlock()
	sort.Slice(mods, func(i, j int) bool { return mods[i].ID < mods[j].ID })

	results := make([]map[string]interface{}, 0, len(mods))
	for _, m := range mods {
		endpoint := "/health"
		title := m.Manifest.Name
		if m.Manifest.UI != nil && len(m.Manifest.UI.DashboardWidgets) > 0 {
			endpoint = m.Manifest.UI.DashboardWidgets[0].Endpoint
			title = m.Manifest.UI.DashboardWidgets[0].Title
		}
		target := strings.TrimRight(m.BaseURL, "/") + "/" + strings.TrimLeft(endpoint, "/")
		item := map[string]interface{}{
			"module_id": m.ID,
			"title":     title,
			"risk_tier": m.Manifest.RiskTier,
			"status":    "degraded",
		}
		resp, err := h.httpClient.Get(target)
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				var data map[string]interface{}
				if json.NewDecoder(resp.Body).Decode(&data) == nil {
					item["status"] = "ok"
					item["data"] = data
				}
			}
		}
		results = append(results, item)
	}
	return results
}

// --- Unified MCP Gateway with Strict Read-Only Policy Enforcement ---

type mcpRequest struct {
	JSONRPC string                 `json:"jsonrpc"`
	ID      interface{}            `json:"id"`
	Method  string                 `json:"method"`
	Params  map[string]interface{} `json:"params,omitempty"`
}

func isWriteLikeToolName(name string) bool {
	lower := strings.ToLower(name)
	for _, prefix := range []string{"publish", "post_", "send_", "dm_", "comment_", "bid_", "delete_", "write_", "mutate_", "create_", "update_"} {
		if strings.Contains(lower, prefix) {
			return true
		}
	}
	return false
}

func (h *HubServer) handleMCP(w http.ResponseWriter, r *http.Request) {
	if !h.checkAuthorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized: valid Bearer or X-Via54-Token required"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	var req mcpRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      nil,
			"error":   map[string]interface{}{"code": -32700, "message": "invalid JSON"},
		})
		return
	}

	switch req.Method {
	case "initialize":
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]interface{}{
				"protocolVersion": "2024-11-05",
				"serverInfo":      map[string]string{"name": "via54-helm-gateway", "version": "3.0.0"},
				"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
			},
		})
	case "tools/list":
		tools := h.collectAggregatedMCPTools()
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  map[string]interface{}{"tools": tools},
		})

	case "tools/call":
		toolName, _ := req.Params["name"].(string)
		args, _ := req.Params["arguments"].(map[string]interface{})
		if args == nil {
			args = map[string]interface{}{}
		}
		if isDemoMode() && !isDemoReadOnlyMCPTool(toolName) {
			writeJSON(w, http.StatusForbidden, map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]interface{}{"code": -32003, "message": "Demo Mode Read-Only Guard: tool is restricted in public sandbox"},
			})
			return
		}
		if toolName == "hub__list_modules" {
			h.mu.RLock()
			list := make([]*RegisteredModule, 0, len(h.modules))
			for _, m := range h.modules {
				list = append(list, m)
			}
			h.mu.RUnlock()
			if isDemoMode() {
				list = demoSanitizeModules(list)
			}
			writeMCPResult(w, req.ID, list)
			return
		}
		if toolName == "hub__list_contents" {
			ids := h.ListContentIDs()
			items := make([]AttributionLineage, 0, len(ids))
			for _, id := range ids {
				items = append(items, h.ComputeAttribution(id))
			}
			writeMCPResult(w, req.ID, map[string]interface{}{"count": len(items), "contents": items})
			return
		}
		if toolName == "hub__get_attribution" {
			cid, _ := args["content_id"].(string)
			writeMCPResult(w, req.ID, h.ComputeAttribution(cid))
			return
		}
		parts := strings.SplitN(toolName, "__", 2)
		if len(parts) != 2 {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]interface{}{"code": -32601, "message": "unknown tool name format"},
			})
			return
		}
		modID, remoteTool := parts[0], parts[1]
		h.mu.RLock()
		mod, ok := h.modules[modID]
		h.mu.RUnlock()
		if !ok || !mod.Enabled || mod.Manifest.MCP == nil || mod.Manifest.MCP.Endpoint == "" {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]interface{}{"code": -32004, "message": "module not enabled or MCP unavailable"},
			})
			return
		}
		if mod.Manifest.RiskTier == "read_only" || (mod.Manifest.MCP.Policy == "read_only_enforced") {
			if !h.isAllowedOnReadOnlyModule(mod, remoteTool) {
				writeJSON(w, http.StatusForbidden, map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error": map[string]interface{}{
						"code":    -32003,
						"message": fmt.Sprintf("Policy Denied: tool %q is blocked on read_only module %q", remoteTool, mod.ID),
					},
				})
				return
			}
		}
		proxyBody, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"method":  "tools/call",
			"params":  map[string]interface{}{"name": remoteTool, "arguments": args},
		})
		target := strings.TrimRight(mod.BaseURL, "/") + "/" + strings.TrimLeft(mod.Manifest.MCP.Endpoint, "/")
		resp, err := h.httpClient.Post(target, "application/json", bytes.NewReader(proxyBody))
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]interface{}{"code": -32000, "message": err.Error()},
			})
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)

	default:
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"error":   map[string]interface{}{"code": -32601, "message": "method not found"},
		})
	}
}

func (h *HubServer) collectAggregatedMCPTools() []map[string]interface{} {
	tools := []map[string]interface{}{
		{
			"name":        "hub__list_modules",
			"description": "List all registered via54Helm modules, health status, and risk tiers.",
			"inputSchema": map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
		{
			"name":        "hub__list_contents",
			"description": "List all tracked contents with cross-platform publications, visits, engagement, AI citations, leads, and revenue.",
			"inputSchema": map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
		{
			"name":        "hub__get_attribution",
			"description": "Get end-to-end attribution lineage (publications, visits, platform engagement, AI crawlers, GEO citations, leads, revenue) for a canonical content_id.",
			"inputSchema": map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"content_id": map[string]string{"type": "string"}},
				"required":   []string{"content_id"},
			},
		},
	}
	h.mu.RLock()
	mods := make([]*RegisteredModule, 0, len(h.modules))
	for _, m := range h.modules {
		if m.Enabled && m.Manifest.MCP != nil && m.Manifest.MCP.Transport == "streamable-http" && m.Manifest.MCP.Endpoint != "" {
			mods = append(mods, m)
		}
	}
	h.mu.RUnlock()
	sort.Slice(mods, func(i, j int) bool { return mods[i].ID < mods[j].ID })

	for _, m := range mods {
		subTools := h.fetchModuleMCPTools(m)
		for _, t := range subTools {
			origName, _ := t["name"].(string)
			if origName == "" {
				continue
			}
			if (m.Manifest.RiskTier == "read_only" || m.Manifest.MCP.Policy == "read_only_enforced") && !h.isAllowedOnReadOnlyModule(m, origName) {
				continue
			}
			cloned := make(map[string]interface{}, len(t))
			for k, v := range t {
				cloned[k] = v
			}
			cloned["name"] = m.ID + "__" + origName
			tools = append(tools, cloned)
		}
	}
	return tools
}

func (h *HubServer) isAllowedOnReadOnlyModule(mod *RegisteredModule, toolName string) bool {
	if isWriteLikeToolName(toolName) {
		return false
	}
	if mod.Manifest.MCP != nil && len(mod.Manifest.MCP.AllowedTools) > 0 {
		for _, allowed := range mod.Manifest.MCP.AllowedTools {
			if allowed == toolName {
				return true
			}
		}
		return false
	}
	return true
}

func (h *HubServer) fetchModuleMCPTools(mod *RegisteredModule) []map[string]interface{} {
	body, _ := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	target := strings.TrimRight(mod.BaseURL, "/") + "/" + strings.TrimLeft(mod.Manifest.MCP.Endpoint, "/")
	resp, err := h.httpClient.Post(target, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var parsed struct {
		Result struct {
			Tools []map[string]interface{} `json:"tools"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil
	}
	return parsed.Result.Tools
}

func writeMCPResult(w http.ResponseWriter, id interface{}, data interface{}) {
	b, _ := json.MarshalIndent(data, "", "  ")
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"result": map[string]interface{}{
			"content": []map[string]string{{"type": "text", "text": string(b)}},
			"data":    data,
		},
	})
}

// --- HTTP Routes & Subpath Proxy ---

func (h *HubServer) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		h.mu.RLock()
		modCount := len(h.modules)
		evCount := len(h.events)
		h.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"status":        "ok",
			"service":       "via54-helm-core",
			"version":       "3.0.0",
			"mcg_core":      "1.1.0",
			"llm_mode":      h.llm.PublicState()["active_mode"],
			"auth_enforced": h.apiToken != "",
			"demo_mode":     isDemoMode(),
			"modules":       modCount,
			"events":        evCount,
			"time_utc":      time.Now().UTC().Format(time.RFC3339),
		})
	})

	mux.HandleFunc("/api/v1/internal/reload-state", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		if isDemoMode() && !isDemoInternalSyncAuthorized(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		cnt, err := h.reloadState()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "events_reloaded": cnt, "brands_count": len(h.brands.List())})
	})

	mux.HandleFunc("/api/v1/ecosystem/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, h.ProbeEcosystem())
	})

	mux.HandleFunc("/api/v1/ecosystem/ntfy-test", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		var body struct {
			Title   string `json:"title"`
			Message string `json:"message"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.TrimSpace(body.Title) == "" {
			body.Title = "via54Helm 实时推送测试"
		}
		if strings.TrimSpace(body.Message) == "" {
			body.Message = "来自 via54Helm v3.0 (MCG Core v1.1) 的连通性测试消息：高意向线索与算法漂移预警通道已就绪。"
		}
		ok, detail := h.SendNtfyAlert(body.Title, body.Message, "default")
		if !ok {
			writeJSON(w, http.StatusBadGateway, map[string]interface{}{"ok": false, "error": detail})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "detail": detail})
	})

	mux.HandleFunc("/api/v1/mcp/clients", func(w http.ResponseWriter, r *http.Request) {
		proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
		if proto == "" {
			if r.TLS != nil {
				proto = "https"
			} else {
				proto = "http"
			}
		}
		host := r.Host
		if host == "" {
			host = "127.0.0.1:8100"
		}
		mcpURL := fmt.Sprintf("%s://%s/mcp", proto, host)
		tools := h.collectAggregatedMCPTools()
		toolNames := make([]string, 0, len(tools))
		for _, t := range tools {
			if n, ok := t["name"].(string); ok {
				toolNames = append(toolNames, n)
			}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"mcp_url":       mcpURL,
			"auth_enforced": h.apiToken != "",
			"tool_count":    len(tools),
			"tools":         tools,
			"tool_names":    toolNames,
			"clients": map[string]interface{}{
				"cursor_antigravity": map[string]interface{}{
					"mcpServers": map[string]interface{}{
						"via54-helm": map[string]interface{}{
							"url": mcpURL,
						},
					},
				},
				"hermes_yaml": fmt.Sprintf("mcp_servers:\n  via54_helm:\n    url: \"%s\"\n    timeout: 60", mcpURL),
				"codex_toml":  fmt.Sprintf("[mcp_servers.via54_helm]\nurl = \"%s\"", mcpURL),
			},
		})
	})

	mux.HandleFunc("/api/v1/widgets", func(w http.ResponseWriter, r *http.Request) {
		widgets := h.CollectModuleWidgets()
		writeJSON(w, http.StatusOK, map[string]interface{}{"count": len(widgets), "widgets": widgets})
	})

	mux.HandleFunc("/api/v1/modules", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET required"})
			return
		}
		refresh := r.URL.Query().Get("refresh") == "1"
		h.mu.Lock()
		list := make([]*RegisteredModule, 0, len(h.modules))
		for _, m := range h.modules {
			if refresh {
				m.Healthy = h.checkHealth(m.BaseURL)
				m.LastChecked = time.Now().UTC().Format(time.RFC3339)
			}
			list = append(list, m)
		}
		h.mu.Unlock()
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		if isDemoMode() {
			list = demoSanitizeModules(list)
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"count": len(list), "modules": list})
	})

	mux.HandleFunc("/api/v1/modules/register", func(w http.ResponseWriter, r *http.Request) {
		if !h.checkAuthorized(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		var body struct {
			BaseURL  string          `json:"base_url"`
			Manifest *ModuleManifest `json:"manifest,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		mod, err := h.RegisterModule(body.BaseURL, body.Manifest)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, mod)
	})

	mux.HandleFunc("/api/v1/modules/", func(w http.ResponseWriter, r *http.Request) {
		if !h.checkAuthorized(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/modules/")
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "missing module id"})
			return
		}
		id := parts[0]
		if len(parts) == 2 && parts[1] == "toggle" && r.Method == http.MethodPost {
			h.mu.Lock()
			m, ok := h.modules[id]
			if !ok {
				h.mu.Unlock()
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "module not found"})
				return
			}
			m.Enabled = !m.Enabled
			_ = h.saveRegistryLocked()
			h.mu.Unlock()
			writeJSON(w, http.StatusOK, m)
			return
		}
		if len(parts) == 1 && r.Method == http.MethodDelete {
			h.mu.Lock()
			if _, ok := h.modules[id]; !ok {
				h.mu.Unlock()
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "module not found"})
				return
			}
			delete(h.modules, id)
			_ = h.saveRegistryLocked()
			h.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
			return
		}
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "unsupported action"})
	})

	mux.HandleFunc("/api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			if !h.checkAuthorized(r) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
				return
			}
			var ev AttributionEvent
			if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
				return
			}
			saved, err := h.PublishEvent(ev)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusCreated, saved)
		case http.MethodGet:
			cid := r.URL.Query().Get("content_id")
			evType := r.URL.Query().Get("type")
			h.mu.RLock()
			out := make([]AttributionEvent, 0)
			for _, ev := range h.events {
				if cid != "" && ev.Canonical.ContentID != cid {
					continue
				}
				if evType != "" && ev.Type != evType {
					continue
				}
				out = append(out, ev)
			}
			h.mu.RUnlock()
			writeJSON(w, http.StatusOK, map[string]interface{}{"count": len(out), "events": out})
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET or POST required"})
		}
	})

	mux.HandleFunc("/api/v1/events/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		ch := make(chan AttributionEvent, 32)
		h.mu.Lock()
		h.sseClients[ch] = struct{}{}
		count := len(h.events)
		h.mu.Unlock()
		defer func() {
			h.mu.Lock()
			delete(h.sseClients, ch)
			h.mu.Unlock()
		}()

		fmt.Fprintf(w, "event: hello\ndata: {\"events_total\":%d}\n\n", count)
		flusher.Flush()

		for {
			select {
			case <-r.Context().Done():
				return
			case ev := <-ch:
				b, _ := json.Marshal(ev)
				fmt.Fprintf(w, "data: %s\n\n", string(b))
				flusher.Flush()
			}
		}
	})

	mux.HandleFunc("/api/v1/brands", func(w http.ResponseWriter, r *http.Request) {
		ctx := h.ResolveAuthContext(r)
		if r.Method == http.MethodGet {
			allItems := h.ListBrandsSummary()
			items := make([]map[string]interface{}, 0, len(allItems))
			for _, it := range allItems {
				bid, _ := it["brand_id"].(string)
				if UserAllowsBrand(ctx.User, bid) {
					items = append(items, it)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":   len(items),
				"catalog": h.brands.DisplayMap(),
				"brands":  items,
			})
			return
		}
		if r.Method == http.MethodPost {
			var in BrandProfile
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
				return
			}
			saved, err := h.brands.Upsert(in)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			actor := "operator"
			if ctx.User != nil {
				actor = ctx.User.Username
			}
			h.AppendAuditLog(actor, ctx.EffectiveRole, "brand.upsert", saved.BrandID, "新建/更新品牌空间: "+saved.Name, map[string]interface{}{"region": saved.Region, "category": saved.Category})
			writeJSON(w, http.StatusCreated, map[string]interface{}{"ok": true, "brand": saved})
			return
		}
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET or POST required"})
	})

	mux.HandleFunc("/api/v1/brands/", func(w http.ResponseWriter, r *http.Request) {
		bid := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/brands/"), "/")
		if bid == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "brand_id required"})
			return
		}
		ctx := h.ResolveAuthContext(r)
		actor := "operator"
		if ctx.User != nil {
			actor = ctx.User.Username
		}
		switch r.Method {
		case http.MethodGet:
			if b, ok := h.brands.Get(bid); ok {
				writeJSON(w, http.StatusOK, b)
				return
			}
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "brand not found"})
		case http.MethodPut, http.MethodPatch:
			var in BrandProfile
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
				return
			}
			in.BrandID = bid
			saved, err := h.brands.Upsert(in)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			h.AppendAuditLog(actor, ctx.EffectiveRole, "brand.update", saved.BrandID, "更新品牌空间: "+saved.Name, nil)
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "brand": saved})
		case http.MethodDelete:
			if err := h.brands.Delete(bid); err != nil {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
				return
			}
			h.AppendAuditLog(actor, ctx.EffectiveRole, "brand.delete", bid, "删除品牌空间", nil)
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "deleted": bid})
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET/PUT/DELETE required"})
		}
	})

	// --- v2.2 Ops Automation: Scheduler, Audit Trail, Backup & Executive Weekly Report ---
	mux.HandleFunc("/api/v1/ops/scheduler", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"jobs":    h.scheduler.List(),
			"backups": h.ListBackupSnapshots(),
		})
	})

	mux.HandleFunc("/api/v1/ops/scheduler/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/ops/scheduler/"), "/")
		parts := strings.Split(rest, "/")
		if len(parts) != 2 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expected /{job_id}/run or /{job_id}/toggle"})
			return
		}
		jobID, action := parts[0], parts[1]
		ctx := h.ResolveAuthContext(r)
		actor := "operator"
		if ctx.User != nil {
			actor = ctx.User.Username
		}
		switch action {
		case "run":
			j, err := h.scheduler.RunJobNow(jobID, actor)
			if err != nil {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "job": j})
		case "toggle":
			var body struct {
				Enabled     bool `json:"enabled"`
				IntervalMin int  `json:"interval_min"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			j, err := h.scheduler.SetEnabled(jobID, body.Enabled, body.IntervalMin)
			if err != nil {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
				return
			}
			h.AppendAuditLog(actor, ctx.EffectiveRole, "scheduler.toggle", jobID, fmt.Sprintf("enabled=%v interval=%dm", j.Enabled, j.IntervalMin), nil)
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "job": j})
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action"})
		}
	})

	mux.HandleFunc("/api/v1/ops/audit-log", func(w http.ResponseWriter, r *http.Request) {
		limit := 100
		if raw := r.URL.Query().Get("limit"); raw != "" {
			var n int
			if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
				limit = n
			}
		}
		items := h.ListAuditLogs(limit)
		writeJSON(w, http.StatusOK, map[string]interface{}{"count": len(items), "entries": items})
	})

	mux.HandleFunc("/api/v1/ops/backup/download", func(w http.ResponseWriter, r *http.Request) {
		ctx := h.ResolveAuthContext(r)
		actor := "operator"
		if ctx.User != nil {
			actor = ctx.User.Username
		}
		h.AppendAuditLog(actor, ctx.EffectiveRole, "backup.download", "all_data", "下载全量数据 tar.gz 备份", nil)
		fname := fmt.Sprintf("via54-helm-backup-%s.tar.gz", time.Now().UTC().Format("20060102_150405"))
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
		_ = h.writeBackupTarGz(w)
	})

	mux.HandleFunc("/api/v1/reports/executive", func(w http.ResponseWriter, r *http.Request) {
		days := 30
		if raw := r.URL.Query().Get("days"); raw != "" {
			var n int
			if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
				days = n
			}
		}
		brandID := strings.TrimSpace(r.URL.Query().Get("brand_id"))
		format := strings.TrimSpace(r.URL.Query().Get("format"))
		lang := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("lang")))
		if format == "" {
			format = "html"
		}
		ct, body := h.GenerateExecutiveReportWithLang(days, brandID, format, lang)
		w.Header().Set("Content-Type", ct)
		if format == "md" {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="via54-report-%s-%dd.md"`, strings.ReplaceAll(brandID, "/", "_"), days))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	})

	// --- v3.0 Realtime Event Stream History, BYOK LLM Gateway, Unified Data I/O & OpenAPI 3.1 ---

	mux.HandleFunc("/api/v1/events/recent", func(w http.ResponseWriter, r *http.Request) {
		limit := 60
		if raw := r.URL.Query().Get("limit"); raw != "" {
			var n int
			if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
				limit = n
			}
		}
		brandID := strings.TrimSpace(r.URL.Query().Get("brand_id"))
		evType := strings.TrimSpace(r.URL.Query().Get("type"))
		writeJSON(w, http.StatusOK, h.RecentEvents(limit, brandID, evType))
	})

	mux.HandleFunc("/api/v1/llm/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, h.llm.PublicState())
			return
		}
		if r.Method == http.MethodPut || r.Method == http.MethodPost {
			var patch LLMConfigPatch
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
				return
			}
			st, err := h.llm.Update(patch)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			ctx := h.ResolveAuthContext(r)
			actor := "operator"
			if ctx.User != nil {
				actor = ctx.User.Username
			}
			h.AppendAuditLog(actor, ctx.EffectiveRole, "llm.config_update", fmt.Sprint(st["provider"]), fmt.Sprintf("model=%v enabled=%v", st["model"], st["enabled"]), nil)
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "config": st})
			return
		}
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET or PUT required"})
	})

	mux.HandleFunc("/api/v1/llm/test", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		writeJSON(w, http.StatusOK, h.llm.TestConnection())
	})

	mux.HandleFunc("/api/v1/llm/complete", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		var body struct {
			System    string `json:"system"`
			Prompt    string `json:"prompt"`
			MaxTokens int    `json:"max_tokens"`
			JSONMode  bool   `json:"json_mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		writeJSON(w, http.StatusOK, h.llm.Complete(body.System, body.Prompt, body.MaxTokens, body.JSONMode))
	})

	mux.HandleFunc("/api/v1/io/template", func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.Query().Get("target")
		fname, body := CSVTemplate(target)
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	})

	mux.HandleFunc("/api/v1/io/import", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		var body struct {
			Target       string `json:"target"`
			Format       string `json:"format"`
			Data         string `json:"data"`
			DefaultBrand string `json:"default_brand"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		ctx := h.ResolveAuthContext(r)
		actor := "operator"
		if ctx.User != nil {
			actor = ctx.User.Username
		}
		res := h.HandleBulkImport(body.Target, body.Format, body.Data, body.DefaultBrand, actor, ctx.EffectiveRole)
		status := http.StatusOK
		if ok, _ := res["ok"].(bool); !ok {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, res)
	})

	mux.HandleFunc("/api/v1/io/export", func(w http.ResponseWriter, r *http.Request) {
		days := 30
		if raw := r.URL.Query().Get("days"); raw != "" {
			var n int
			if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
				days = n
			}
		}
		brandID := strings.TrimSpace(r.URL.Query().Get("brand_id"))
		bundle := h.BuildFullExportBundle(days, brandID)
		if r.URL.Query().Get("download") == "1" {
			fname := fmt.Sprintf("via54-export-%s-%dd.json", nonEmpty(strings.ReplaceAll(brandID, "/", "_"), "all"), days)
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
		}
		writeJSON(w, http.StatusOK, bundle)
	})

	mux.HandleFunc("/api/v1/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		scheme := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		base := scheme + "://" + r.Host
		writeJSON(w, http.StatusOK, h.BuildOpenAPISpec(base))
	})

	mux.HandleFunc("/api/v1/overview", func(w http.ResponseWriter, r *http.Request) {
		days := 7
		if raw := r.URL.Query().Get("days"); raw != "" {
			var parsed int
			if _, err := fmt.Sscanf(raw, "%d", &parsed); err == nil && parsed > 0 {
				days = parsed
			}
		}
		brandID := strings.TrimSpace(r.URL.Query().Get("brand_id"))
		writeJSON(w, http.StatusOK, h.EnrichOverviewWithLiveModules(h.ComputeOverview(days, brandID), brandID))
	})

	mux.HandleFunc("/api/v1/analytics/multidim", func(w http.ResponseWriter, r *http.Request) {
		days := 30
		if raw := r.URL.Query().Get("days"); raw != "" {
			var parsed int
			if _, err := fmt.Sscanf(raw, "%d", &parsed); err == nil && parsed > 0 {
				days = parsed
			}
		}
		brandID := strings.TrimSpace(r.URL.Query().Get("brand_id"))
		channel := strings.TrimSpace(r.URL.Query().Get("channel"))
		writeJSON(w, http.StatusOK, h.BuildMultiDimAnalytics(days, brandID, channel))
	})

	// --- v1.0 Auth, RBAC & Role-Workspace BFF Endpoints ---

	mux.HandleFunc("/api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
		ctx := h.ResolveAuthContext(r)
		raw, _ := json.Marshal(ctx)
		var out map[string]interface{}
		_ = json.Unmarshal(raw, &out)
		if out == nil {
			out = map[string]interface{}{}
		}
		out["demo_mode"] = isDemoMode()
		writeJSON(w, http.StatusOK, out)
	})

	mux.HandleFunc("/api/v1/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		var body struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		user, token, err := h.rbac.Authenticate(body.Username, body.Password)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     SessionCookieKey,
			Value:    token,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   7 * 24 * 3600,
		})
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok":               true,
			"user":             user,
			"effective_role":   user.Role,
			"can_switch_roles": isPrivilegedRole(user.Role),
		})
	})

	mux.HandleFunc("/api/v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{
			Name:     SessionCookieKey,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   -1,
		})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	mux.HandleFunc("/api/v1/rbac/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"auth_mode": h.rbac.AuthMode(),
			"roles":     ValidRoles,
			"users":     h.rbac.ListUsers(),
			"matrix":    RBACPermissionMatrix(),
		})
	})

	mux.HandleFunc("/api/v1/rbac/mode", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		var body struct {
			AuthMode string `json:"auth_mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		if err := h.rbac.SetAuthMode(body.AuthMode); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "auth_mode": h.rbac.AuthMode()})
	})

	mux.HandleFunc("/api/v1/rbac/users", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]interface{}{"users": h.rbac.ListUsers()})
			return
		}
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET or POST required"})
			return
		}
		var body struct {
			Username      string   `json:"username"`
			DisplayName   string   `json:"display_name"`
			Role          string   `json:"role"`
			Password      string   `json:"password"`
			Enabled       *bool    `json:"enabled"`
			AllowedBrands []string `json:"allowed_brands"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		enabled := true
		if body.Enabled != nil {
			enabled = *body.Enabled
		}
		u, err := h.rbac.UpsertUserWithBrands(body.Username, body.DisplayName, body.Role, body.Password, enabled, body.AllowedBrands)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		ctx := h.ResolveAuthContext(r)
		actor := "admin"
		if ctx.User != nil {
			actor = ctx.User.Username
		}
		h.AppendAuditLog(actor, ctx.EffectiveRole, "rbac.user_upsert", u.Username, fmt.Sprintf("role=%s brands=%v", u.Role, u.AllowedBrands), nil)
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "user": u})
	})

	mux.HandleFunc("/api/v1/rbac/users/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "DELETE required"})
			return
		}
		uname := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/rbac/users/"), "/")
		if err := h.rbac.DeleteUser(uname); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "deleted": uname})
	})

	mux.HandleFunc("/api/v1/workspaces/catalog", func(w http.ResponseWriter, r *http.Request) {
		ctx := h.ResolveAuthContext(r)
		specs := AllWorkspaceSpecs()
		visible := make([]WorkspaceSpec, 0, len(specs))
		for _, sp := range specs {
			if ctx.CanSwitchRoles || sp.ID == ctx.EffectiveRole {
				visible = append(visible, sp)
			}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"auth":       ctx,
			"workspaces": visible,
		})
	})

	mux.HandleFunc("/api/v1/workspaces/", func(w http.ResponseWriter, r *http.Request) {
		role := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/workspaces/"), "/")
		ctx := h.ResolveAuthContext(r)
		if !ctx.CanSwitchRoles && role != ctx.EffectiveRole {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "权限不足：不可访问其他角色工作台"})
			return
		}
		brandID := strings.TrimSpace(r.URL.Query().Get("brand_id"))
		writeJSON(w, http.StatusOK, h.BuildWorkspaceSnapshot(role, brandID))
	})

	mux.HandleFunc("/api/v1/attribution", func(w http.ResponseWriter, r *http.Request) {
		brandID := strings.TrimSpace(r.URL.Query().Get("brand_id"))
		ids := h.ListContentIDs(brandID)
		items := make([]AttributionLineage, 0, len(ids))
		for _, id := range ids {
			items = append(items, h.ComputeAttribution(id))
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"count": len(items), "brand_id": brandID, "contents": items})
	})

	mux.HandleFunc("/api/v1/attribution/", func(w http.ResponseWriter, r *http.Request) {
		cid := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/attribution/"), "/")
		if cid == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "content_id required"})
			return
		}
		writeJSON(w, http.StatusOK, h.ComputeAttribution(cid))
	})

	mux.HandleFunc("/mcp", h.handleMCP)

	mux.HandleFunc("/r/", func(w http.ResponseWriter, r *http.Request) {
		code := strings.Trim(strings.TrimPrefix(r.URL.Path, "/r/"), "/")
		if code == "" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "shortlink code missing"})
			return
		}
		h.mu.RLock()
		mod, ok := h.modules["pulse-analytics"]
		h.mu.RUnlock()
		if !ok || !mod.Enabled {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "pulse-analytics module not installed or disabled"})
			return
		}
		targetURL, err := url.Parse(mod.BaseURL)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid upstream url"})
			return
		}
		proxy := httputil.NewSingleHostReverseProxy(targetURL)
		origDirector := proxy.Director
		proxy.Director = func(req *http.Request) {
			origDirector(req)
			req.URL.Path = singleJoiningSlash(targetURL.Path, "/r/"+code)
			req.Host = targetURL.Host
		}
		proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, pErr error) {
			writeJSON(rw, http.StatusBadGateway, map[string]string{"error": "shortlink tracker unreachable: " + pErr.Error()})
		}
		proxy.ServeHTTP(w, r)
	})

	mux.HandleFunc("/m/", func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/m/")
		idx := strings.IndexByte(trimmed, '/')
		if idx == -1 {
			http.Redirect(w, r, "./"+trimmed+"/", http.StatusMovedPermanently)
			return
		}
		modID := trimmed[:idx]
		subPath := trimmed[idx:]
		h.mu.RLock()
		mod, ok := h.modules[modID]
		h.mu.RUnlock()
		if !ok || !mod.Enabled {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "module not installed or disabled: " + modID})
			return
		}
		targetURL, err := url.Parse(mod.BaseURL)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid upstream url"})
			return
		}
		proxy := httputil.NewSingleHostReverseProxy(targetURL)
		origDirector := proxy.Director
		proxy.Director = func(req *http.Request) {
			origDirector(req)
			req.URL.Path = singleJoiningSlash(targetURL.Path, subPath)
			req.Header.Set("X-Forwarded-Prefix", "/m/"+modID)
			req.Host = targetURL.Host
			if isDemoMode() {
				req.Header.Del("Accept-Encoding")
			}
		}
		if isDemoMode() {
			proxy.ModifyResponse = demoSanitizeProxyResponse
		}
		proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, pErr error) {
			if isDemoMode() {
				writeJSON(rw, http.StatusBadGateway, map[string]string{"error": "upstream module temporarily unavailable"})
				return
			}
			writeJSON(rw, http.StatusBadGateway, map[string]string{"error": "upstream module unreachable: " + pErr.Error()})
		}
		proxy.ServeHTTP(w, r)
	})

	serveBrandIcon := func(w http.ResponseWriter, r *http.Request) {
		data, err := staticFiles.ReadFile("static/via54-helm.svg")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
	mux.HandleFunc("/favicon.ico", serveBrandIcon)
	mux.HandleFunc("/favicon.svg", serveBrandIcon)
	mux.HandleFunc("/via54-helm.svg", serveBrandIcon)

	subFS, _ := fs.Sub(staticFiles, "static")
	fileSrv := http.FileServer(http.FS(subFS))
	mux.Handle("/", fileSrv)

	rbacWrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if isDemoMode() {
			// Prevent search/AI crawlers from spidering interactive sandbox HTML or inline JS API routes.
			// Public landing page (/index/project-via54helm.html) & blog posts remain 100% indexable.
			w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
			if !demoSandboxAllow(r) {
				if r.Body != nil {
					_, _ = io.CopyN(io.Discard, r.Body, 1<<20)
				}
				writeJSON(w, http.StatusForbidden, map[string]interface{}{
					"demo_mode": true,
					"protected": true,
					"error":     "Public Demo Read-Only & Core-IP Guard: administrative endpoints, backups, configs, and proprietary algorithm weights are protected. Full self-hosted edition: https://via54.net/index/services.html",
				})
				return
			}
		}
		if ok, code, msg := h.EnforceRBAC(r); !ok {
			if r.Body != nil {
				_, _ = io.CopyN(io.Discard, r.Body, 1<<20)
			}
			writeJSON(w, code, map[string]string{"error": msg})
			return
		}
		mux.ServeHTTP(w, r)
	})

	return withCORS(rbacWrapped)
}

func isDemoMode() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("VIA54_DEMO_MODE")))
	return v == "1" || v == "true" || v == "yes"
}

func singleJoiningSlash(a, b string) string {
	aslash := strings.HasSuffix(a, "/")
	bslash := strings.HasPrefix(b, "/")
	switch {
	case aslash && bslash:
		return a + b[1:]
	case !aslash && !bslash:
		return a + "/" + b
	}
	return a + b
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Via54-Token, X-Via54-Role, X-Via54-Enforce-Role")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func main() {
	host := flag.String("host", "127.0.0.1", "Bind host")
	port := flag.Int("port", 8100, "Bind port")
	dataDir := flag.String("data-dir", "./data/hub", "State & WAL data directory")
	apiToken := flag.String("api-token", os.Getenv("VIA54_HUB_TOKEN"), "Optional Bearer/X-Via54-Token for control-plane & MCP auth")
	flag.Parse()

	hub, err := NewHubServerWithToken(*dataDir, *apiToken)
	if err != nil {
		log.Fatalf("init hub-core failed: %v", err)
	}
	hub.scheduler.StartLoop()
	addr := fmt.Sprintf("%s:%d", *host, *port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           hub.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("[via54-helm-core v3.0] listening on http://%s (data-dir=%s, auth=%v)", addr, *dataDir, *apiToken != "")
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server error: %v", err)
	}
	_ = context.Background()
}
