package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var validBrandIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,40}$`)

type BrandProfile struct {
	BrandID          string   `json:"brand_id"`
	Name             string   `json:"name"`
	Region           string   `json:"region"`            // "cn" | "global"
	Category         string   `json:"category"`          // e.g. "医药健康", "新能源汽车", "证券金融", "消费电子", "大型设备"
	IndustryFocus    string   `json:"industry_focus"`    // "prevention" | "promotion" | "balanced"
	CompliancePack   string   `json:"compliance_pack"`   // "pharma" | "finance" | "general"
	OfficialDomain   string   `json:"official_domain"`   // e.g. "https://via54.net"
	Aliases          []string `json:"aliases"`           // Brand keywords for AI visibility & auto-归属
	Competitors      []string `json:"competitors"`       // Competitor names for Share-of-Model radar
	DefaultPriceRMB  float64  `json:"default_price_rmb"` // Default SKU price for M6 SocialROI
	DefaultBudgetRMB float64  `json:"default_budget_rmb"`
	PresetAccount    string   `json:"preset_account"` // Default KOL preset key for M6
	Description      string   `json:"description,omitempty"`
	BuiltIn          bool     `json:"built_in,omitempty"`
	CreatedAt        string   `json:"created_at"`
	UpdatedAt        string   `json:"updated_at"`
}

type BrandStore struct {
	mu       sync.RWMutex
	filePath string
	brands   map[string]*BrandProfile
	order    []string
}

func defaultSeedBrands() []*BrandProfile {
	now := time.Now().UTC().Format(time.RFC3339)
	return []*BrandProfile{
		{
			BrandID: "acme_health_cn", Name: "Acme Health 国内医药+O2O（示例）", Region: "cn", Category: "医药健康",
			IndustryFocus: "prevention", CompliancePack: "pharma", OfficialDomain: "https://health.example.com",
			Aliases: []string{"acme health", "acme_health", "健康示例"},
			Competitors: []string{"Competitor A", "Competitor B"},
			DefaultPriceRMB: 135, DefaultBudgetRMB: 150000, PresetAccount: "xhs_medical_skincare_kol",
			Description: "医药健康 DTC 电商与 O2O 即时零售全链路监测示例空间", BuiltIn: true, CreatedAt: now, UpdatedAt: now,
		},
		{
			BrandID: "nova_ev_global", Name: "NovaEV 全球出海（示例）", Region: "global", Category: "新能源汽车",
			IndustryFocus: "promotion", CompliancePack: "general", OfficialDomain: "https://novaev.example.com",
			Aliases: []string{"novaev", "nova ev", "nova_ev"},
			Competitors: []string{"EV Rival A", "EV Rival B"},
			DefaultPriceRMB: 268000, DefaultBudgetRMB: 500000, PresetAccount: "bili_hardcore_tech_review",
			Description: "新能源出海海外社媒、YouTube 评测与 AI 搜索声量监测示例空间", BuiltIn: true, CreatedAt: now, UpdatedAt: now,
		},
		{
			BrandID: "crest_fin_cn", Name: "Crest Wealth 投顾合规（示例）", Region: "cn", Category: "证券金融",
			IndustryFocus: "prevention", CompliancePack: "finance", OfficialDomain: "https://wealth.example.com",
			Aliases: []string{"crest wealth", "crest_fin", "投顾示例"},
			Competitors: []string{"Broker A", "Broker B"},
			DefaultPriceRMB: 12000, DefaultBudgetRMB: 180000, PresetAccount: "channels_family_wellness_kol",
			Description: "买方投顾合规科普与金融广告红线监测示例空间", BuiltIn: true, CreatedAt: now, UpdatedAt: now,
		},
		{
			BrandID: "lumina_home_cn", Name: "Lumina 消费电子国内（示例）", Region: "cn", Category: "家电消费电子",
			IndustryFocus: "promotion", CompliancePack: "general", OfficialDomain: "https://lumina.example.com",
			Aliases: []string{"lumina", "lumina_home"},
			Competitors: []string{"HomeTech A", "HomeTech B"},
			DefaultPriceRMB: 5999, DefaultBudgetRMB: 200000, PresetAccount: "bili_hardcore_tech_review",
			Description: "消费电子电商商详与内容评测归因示例空间", BuiltIn: true, CreatedAt: now, UpdatedAt: now,
		},
		{
			BrandID: "apex_b2b_export", Name: "ApexEquip 工业设备出海（示例）", Region: "global", Category: "大型设备B2B",
			IndustryFocus: "prevention", CompliancePack: "general", OfficialDomain: "https://apexequip.example.com",
			Aliases: []string{"apexequip", "apex_b2b"},
			Competitors: []string{"Industrial A", "Industrial B"},
			DefaultPriceRMB: 850000, DefaultBudgetRMB: 280000, PresetAccount: "bili_hardcore_tech_review",
			Description: "工业设备外贸独立站 GEO 与海外 B2B 询盘转化监测示例空间", BuiltIn: true, CreatedAt: now, UpdatedAt: now,
		},
	}
}

func NewBrandStore(dataDir string) (*BrandStore, error) {
	bs := &BrandStore{
		filePath: filepath.Join(dataDir, "brands.json"),
		brands:   make(map[string]*BrandProfile),
		order:    make([]string, 0, 16),
	}
	if raw, err := os.ReadFile(bs.filePath); err == nil {
		var list []*BrandProfile
		if jErr := json.Unmarshal(raw, &list); jErr == nil && len(list) > 0 {
			for _, b := range list {
				if b != nil && b.BrandID != "" {
					bs.brands[b.BrandID] = b
					bs.order = append(bs.order, b.BrandID)
				}
			}
			return bs, nil
		}
	}
	for _, b := range defaultSeedBrands() {
		bs.brands[b.BrandID] = b
		bs.order = append(bs.order, b.BrandID)
	}
	_ = bs.saveLocked()
	return bs, nil
}

func (bs *BrandStore) saveLocked() error {
	list := make([]*BrandProfile, 0, len(bs.order))
	seen := make(map[string]bool)
	for _, id := range bs.order {
		if b, ok := bs.brands[id]; ok && !seen[id] {
			list = append(list, b)
			seen[id] = true
		}
	}
	for id, b := range bs.brands {
		if !seen[id] {
			list = append(list, b)
		}
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(bs.filePath, raw, 0o644)
}

func (bs *BrandStore) Reload() error {
	raw, err := os.ReadFile(bs.filePath)
	if err != nil {
		return err
	}
	var list []*BrandProfile
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	bs.mu.Lock()
	defer bs.mu.Unlock()
	bs.brands = make(map[string]*BrandProfile, len(list))
	bs.order = make([]string, 0, len(list))
	for _, b := range list {
		if b != nil && b.BrandID != "" {
			bs.brands[b.BrandID] = b
			bs.order = append(bs.order, b.BrandID)
		}
	}
	return nil
}

func (bs *BrandStore) List() []*BrandProfile {
	bs.mu.RLock()
	defer bs.mu.RUnlock()
	out := make([]*BrandProfile, 0, len(bs.brands))
	seen := make(map[string]bool)
	for _, id := range bs.order {
		if b, ok := bs.brands[id]; ok && !seen[id] {
			cp := *b
			out = append(out, &cp)
			seen[id] = true
		}
	}
	extra := make([]string, 0)
	for id := range bs.brands {
		if !seen[id] {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	for _, id := range extra {
		cp := *bs.brands[id]
		out = append(out, &cp)
	}
	return out
}

func (bs *BrandStore) Get(id string) (*BrandProfile, bool) {
	bs.mu.RLock()
	defer bs.mu.RUnlock()
	b, ok := bs.brands[strings.TrimSpace(id)]
	if !ok {
		return nil, false
	}
	cp := *b
	return &cp, true
}

func (bs *BrandStore) DisplayMap() map[string]string {
	bs.mu.RLock()
	defer bs.mu.RUnlock()
	m := make(map[string]string, len(bs.brands)+len(BrandDisplayNames))
	for k, v := range BrandDisplayNames {
		m[k] = v
	}
	for id, b := range bs.brands {
		m[id] = b.Name
	}
	return m
}

func cleanStringList(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]bool)
	for _, it := range items {
		s := strings.TrimSpace(it)
		if s != "" && !seen[strings.ToLower(s)] {
			seen[strings.ToLower(s)] = true
			out = append(out, s)
		}
	}
	return out
}

func (bs *BrandStore) Upsert(in BrandProfile) (*BrandProfile, error) {
	id := strings.ToLower(strings.TrimSpace(in.BrandID))
	if !validBrandIDRe.MatchString(id) {
		return nil, errors.New("brand_id 仅允许小写字母、数字、下划线或短横线，长度 2–40 位（例如 acme_cn）")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, errors.New("品牌空间名称不能为空")
	}
	region := strings.ToLower(strings.TrimSpace(in.Region))
	if region != "cn" && region != "global" {
		region = "cn"
	}
	focus := strings.ToLower(strings.TrimSpace(in.IndustryFocus))
	if focus != "prevention" && focus != "promotion" && focus != "balanced" {
		focus = "balanced"
	}
	comp := strings.ToLower(strings.TrimSpace(in.CompliancePack))
	if comp != "pharma" && comp != "finance" && comp != "general" {
		comp = "general"
	}
	cat := strings.TrimSpace(in.Category)
	if cat == "" {
		cat = "综合品牌"
	}
	preset := strings.TrimSpace(in.PresetAccount)
	if preset == "" {
		preset = "xhs_medical_skincare_kol"
	}
	price := in.DefaultPriceRMB
	if price <= 0 {
		price = 299
	}
	budget := in.DefaultBudgetRMB
	if budget <= 0 {
		budget = 50000
	}
	aliases := cleanStringList(in.Aliases)
	if len(aliases) == 0 {
		aliases = []string{name}
	}
	competitors := cleanStringList(in.Competitors)

	now := time.Now().UTC().Format(time.RFC3339)
	bs.mu.Lock()
	defer bs.mu.Unlock()
	existing, exists := bs.brands[id]
	b := &BrandProfile{
		BrandID:          id,
		Name:             name,
		Region:           region,
		Category:         cat,
		IndustryFocus:    focus,
		CompliancePack:   comp,
		OfficialDomain:   strings.TrimSpace(in.OfficialDomain),
		Aliases:          aliases,
		Competitors:      competitors,
		DefaultPriceRMB:  price,
		DefaultBudgetRMB: budget,
		PresetAccount:    preset,
		Description:      strings.TrimSpace(in.Description),
		BuiltIn:          exists && existing.BuiltIn,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if exists {
		b.CreatedAt = existing.CreatedAt
	} else {
		bs.order = append(bs.order, id)
	}
	bs.brands[id] = b
	if err := bs.saveLocked(); err != nil {
		return nil, err
	}
	cp := *b
	return &cp, nil
}

func (bs *BrandStore) Delete(id string) error {
	id = strings.TrimSpace(id)
	bs.mu.Lock()
	defer bs.mu.Unlock()
	if _, ok := bs.brands[id]; !ok {
		return errors.New("品牌空间不存在")
	}
	delete(bs.brands, id)
	newOrder := make([]string, 0, len(bs.order))
	for _, x := range bs.order {
		if x != id {
			newOrder = append(newOrder, x)
		}
	}
	bs.order = newOrder
	return bs.saveLocked()
}

func (bs *BrandStore) MatchText(hayLower string) string {
	if bs == nil || hayLower == "" {
		return ""
	}
	bs.mu.RLock()
	defer bs.mu.RUnlock()
	for _, id := range bs.order {
		b, ok := bs.brands[id]
		if !ok {
			continue
		}
		if strings.Contains(hayLower, strings.ToLower(id)) {
			return id
		}
		for _, a := range b.Aliases {
			al := strings.ToLower(strings.TrimSpace(a))
			if len(al) >= 2 && strings.Contains(hayLower, al) {
				return id
			}
		}
	}
	return ""
}
