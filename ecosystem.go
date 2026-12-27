package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type EcosystemIntegration struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Status      string `json:"status"` // "connected" | "builtin_ready" | "offline"
	StatusLabel string `json:"status_label"`
	Endpoint    string `json:"endpoint"`
	Detail      string `json:"detail"`
	UsedIn      string `json:"used_in"`
}

func directHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil,
		},
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func (h *HubServer) ProbeEcosystem() map[string]interface{} {
	if isDemoMode() {
		return demoEcosystemStatus()
	}
	kbURL := strings.TrimRight(envOr("VIA54_KB_URL", "http://127.0.0.1:8547"), "/")
	ntfyURL := strings.TrimRight(envOr("VIA54_NTFY_URL", "http://127.0.0.1:8580"), "/")
	ntfyTopic := envOr("VIA54_NTFY_TOPIC", "via54-omnihub")
	pvNtfyTopic := envOr("VIA54_PV_NTFY_TOPIC", "via54-omnihub-pv")
	mindnoteURL := strings.TrimRight(envOr("VIA54_MINDNOTE_URL", "http://127.0.0.1:8546"), "/")

	client := directHTTPClient(1800 * time.Millisecond)

	var wg sync.WaitGroup
	var kbOK, ntfyOK, mindnoteOK bool
	var kbDocs int
	var mindnoteVer string
	var roiMode string
	var composerOK, leadsOK, geoOK bool

	h.mu.RLock()
	if m, ok := h.modules["composer"]; ok && m.Enabled && m.Healthy {
		composerOK = true
	}
	if m, ok := h.modules["leads-bridge"]; ok && m.Enabled && m.Healthy {
		leadsOK = true
	}
	if m, ok := h.modules["geo-lab"]; ok && m.Enabled && m.Healthy {
		geoOK = true
	}
	h.mu.RUnlock()

	wg.Add(4)
	go func() {
		defer wg.Done()
		resp, err := client.Get(kbURL + "/api/stats")
		if err != nil {
			resp, err = client.Get(kbURL + "/api/health")
		}
		if err == nil && resp != nil {
			defer resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				kbOK = true
				var d map[string]interface{}
				if json.NewDecoder(resp.Body).Decode(&d) == nil {
					for _, k := range []string{"total_docs", "total_files", "fulltext_docs", "documents", "files", "indexed_files"} {
						if n := int(mapFloat(d, k)); n > 0 {
							kbDocs = n
							break
						}
					}
					if kbDocs == 0 {
						if sub := mapMap(d, "stats"); sub != nil {
							for _, k := range []string{"total_docs", "total_files", "fulltext_docs", "files"} {
								if n := int(mapFloat(sub, k)); n > 0 {
									kbDocs = n
									break
								}
							}
						}
					}
				}
			}
		}
	}()

	go func() {
		defer wg.Done()
		resp, err := client.Get(ntfyURL + "/v1/health")
		if err == nil && resp != nil {
			defer resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				ntfyOK = true
			}
		}
	}()

	go func() {
		defer wg.Done()
		resp, err := client.Get(mindnoteURL + "/api/health")
		if err == nil && resp != nil {
			defer resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				mindnoteOK = true
				var d map[string]interface{}
				if json.NewDecoder(resp.Body).Decode(&d) == nil {
					if v, ok := d["version"].(string); ok {
						mindnoteVer = v
					}
				}
			}
		}
	}()

	go func() {
		defer wg.Done()
		if d := h.fetchModuleJSON("via54-socialroi-pro", "/health"); d != nil {
			if m, ok := d["engine_mode"].(string); ok {
				roiMode = m
			}
		}
	}()
	wg.Wait()

	kbDetail := "创作工坊内可一键检索个人知识库并归档成稿"
	if kbOK && kbDocs > 0 {
		kbDetail = fmt.Sprintf("NAS 24×7 实时在线（已索引 %s 篇文档），创作工坊可直接检索与归档", fmtComma(int64(kbDocs)))
	} else if kbOK {
		kbDetail = "NAS 24×7 实时在线，创作工坊支持 FTS5 知识检索与成稿归档"
	} else {
		kbDetail = "未探测到本机 via54-kb 服务（可通过 VIA54_KB_URL 指定地址）"
	}

	ntfyDetail := fmt.Sprintf("商业线索频道 %s · PV 24h 药物警戒独立分流频道 %s（物理隔离）", ntfyTopic, pvNtfyTopic)
	if !ntfyOK {
		ntfyDetail = "未探测到本机 via54-ntfy 服务（可通过 VIA54_NTFY_URL 指定地址）"
	}

	mindDetail := "支持同步品牌写作笔记与双向链接素材库"
	if mindnoteOK {
		if mindnoteVer != "" {
			mindDetail = fmt.Sprintf("NAS 24×7 在线 (v%s)，已打通与 via54-kb 共享知识目录", mindnoteVer)
		} else {
			mindDetail = "NAS 24×7 在线，与 via54-kb 共享文档工作区"
		}
	}

	roiStatus := "offline"
	roiLabel := "未运行"
	if roiMode != "" {
		if strings.Contains(roiMode, "LIVE_LOCAL") {
			roiStatus = "connected"
			roiLabel = "实盘只读联动"
		} else {
			roiStatus = "builtin_ready"
			roiLabel = "只读沙盒就绪"
		}
	}

	items := []EcosystemIntegration{
		{
			ID: "via54-kb", Name: "via54-kb 知识库", Category: "知识素材与归档",
			Status: map[bool]string{true: "connected", false: "offline"}[kbOK],
			StatusLabel: map[bool]string{true: "实时在线", false: "未连接"}[kbOK],
			Endpoint: kbURL, Detail: kbDetail, UsedIn: "M1 创作工坊",
		},
		{
			ID: "via54-ntfy", Name: "via54-ntfy 实时推送", Category: "线索与预警通知",
			Status: map[bool]string{true: "connected", false: "offline"}[ntfyOK],
			StatusLabel: map[bool]string{true: "实时在线", false: "未连接"}[ntfyOK],
			Endpoint: ntfyURL + "/" + ntfyTopic, Detail: ntfyDetail, UsedIn: "M7 线索库 / 系统中心",
		},
		{
			ID: "via54-brand", Name: "via54Brand v5.0 视觉规范", Category: "品牌设计系统",
			Status: "connected", StatusLabel: "已全站统一",
			Endpoint: "via54lab-tokens v5.0 + SVG Emblem",
			Detail: "Midnight Navy / Signal Blue / Electric Cyan 暗亮双态与单一矢量标全站统一",
			UsedIn: "M0 主控台 + 全部 6 模块",
		},
		{
			ID: "via54-socialroi-pro", Name: "via54SocialROIPro 精算引擎", Category: "预算与 ROI 归因",
			Status: roiStatus, StatusLabel: roiLabel,
			Endpoint: "strict read_only (只读三不做)",
			Detail: fmt.Sprintf("当前模式：%s · P10/P50/P90 口袋瀑布与 11 天 GEO 半衰期", func() string { if roiMode == "" { return "离线" }; return roiMode }()),
			UsedIn: "老板 / 电商工作台",
		},
		{
			ID: "via54-adideahub", Name: "via54ADIdeahub 创意炼金", Category: "广告文案与圈层语态",
			Status: map[bool]string{true: "builtin_ready", false: "offline"}[composerOK],
			StatusLabel: map[bool]string{true: "引擎就绪", false: "模块离线"}[composerOK],
			Endpoint: "/m/composer/api/v1/creative/alchemy",
			Detail: "三大语言公理 + 7 大垂直圈层语境（00后/独立女性/医疗/银发/养宠/旷野/B2B）+ 脱水体检",
			UsedIn: "M1 创作工坊",
		},
		{
			ID: "via54-design", Name: "via54Design 视觉提示词", Category: "AI 封面与视频脚本",
			Status: map[bool]string{true: "builtin_ready", false: "offline"}[composerOK],
			StatusLabel: map[bool]string{true: "引擎就绪", false: "模块离线"}[composerOK],
			Endpoint: "/m/composer/api/v1/visual/prompt",
			Detail: "覆盖 Midjourney / Flux / 即梦 Seedream / 可灵 Kling / Sora 提示词与 4 大叙事分镜",
			UsedIn: "M1 创作工坊",
		},
		{
			ID: "via54-scholabot", Name: "via54ScholaBot 权威引证", Category: "OpenAlex / Crossref DOI",
			Status: map[bool]string{true: "builtin_ready", false: "offline"}[composerOK || geoOK],
			StatusLabel: map[bool]string{true: "引擎就绪", false: "模块离线"}[composerOK || geoOK],
			Endpoint: "/m/composer/api/v1/citations/research",
			Detail: "免 Key 实网检索 OpenAlex & Crossref 学术论文与 DOI，一键插入引用拉升 GEO-Bench 得分",
			UsedIn: "M1 创作工坊 / M5 GEO",
		},
		{
			ID: "via54-mindnote", Name: "via54MindNote 笔记协作", Category: "知识工作区",
			Status: map[bool]string{true: "connected", false: "offline"}[mindnoteOK],
			StatusLabel: map[bool]string{true: "实时在线", false: "未连接"}[mindnoteOK],
			Endpoint: mindnoteURL, Detail: mindDetail, UsedIn: "知识沉淀协同",
		},
		{
			ID: "via54-os-bizdb", Name: "via54OS biz.db & 飞书卡片", Category: "CRM 与商机同步",
			Status: map[bool]string{true: "builtin_ready", false: "offline"}[leadsOK],
			StatusLabel: map[bool]string{true: "连接器就绪", false: "模块离线"}[leadsOK],
			Endpoint: "/m/leads-bridge/api/v1/connectors/bizdb/sync",
			Detail: "一键同步高意向线索至 via54OS biz.db，支持飞书交互卡片、Twenty CRM 与 Stripe 成交回调",
			UsedIn: "M7 线索与转化",
		},
	}

	readyCount := 0
	for _, it := range items {
		if it.Status == "connected" || it.Status == "builtin_ready" {
			readyCount++
		}
	}
	return map[string]interface{}{
		"total":        len(items),
		"ready_count":  readyCount,
		"ntfy_url":     ntfyURL,
		"ntfy_topic":   ntfyTopic,
		"kb_url":       kbURL,
		"integrations": items,
		"checked_at":   time.Now().UTC().Format(time.RFC3339),
	}
}

func (h *HubServer) SendNtfyAlert(title, message, priority string) (bool, string) {
	ntfyURL := strings.TrimRight(envOr("VIA54_NTFY_URL", "http://127.0.0.1:8580"), "/")
	ntfyTopic := envOr("VIA54_NTFY_TOPIC", "via54-omnihub")
	if priority == "" {
		priority = "default"
	}
	client := directHTTPClient(3 * time.Second)
	req, err := http.NewRequest(http.MethodPost, ntfyURL+"/"+ntfyTopic, bytes.NewBufferString(message))
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Title", title)
	req.Header.Set("Priority", priority)
	req.Header.Set("Tags", "chart_with_upwards_trend,via54")
	resp, err := client.Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, fmt.Sprintf("已推送至 %s/%s (HTTP %d)", ntfyURL, ntfyTopic, resp.StatusCode)
	}
	return false, fmt.Sprintf("推送失败 HTTP %d", resp.StatusCode)
}
