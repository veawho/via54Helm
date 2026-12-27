package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

var moduleFetchClient = &http.Client{
	Timeout: 2500 * time.Millisecond,
	Transport: &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     60 * time.Second,
	},
}

type WorkspaceNavItem struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Desc     string `json:"desc"`
	Icon     string `json:"icon"`
	Kind     string `json:"kind"` // "native" | "module"
	View     string `json:"view,omitempty"`
	ModuleID string `json:"module_id,omitempty"`
	Query    string `json:"query,omitempty"`
	Group    string `json:"group"`
}

type WorkspaceSpec struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	ShortName string             `json:"short_name"`
	Tagline   string             `json:"tagline"`
	NavItems  []WorkspaceNavItem `json:"nav_items"`
}

func AllWorkspaceSpecs() []WorkspaceSpec {
	return []WorkspaceSpec{
		{
			ID:        "all",
			Name:      "全量总控视角（全部信息）",
			ShortName: "全量视角",
			Tagline:   "一站式全景查看全部经营指标、多维交互图表、内容分发、社媒直采、全电商/O2O、SEO/GEO、客户线索、ROI 与系统治理",
			NavItems: []WorkspaceNavItem{
				{ID: "all-overview", Label: "全域经营驾驶舱", Desc: "全渠道曝光 · 官网访客 · 电商 GMV · 成交营收 · 全链路归因", Icon: "grid", Kind: "native", View: "overview", Group: "全域总览与图表"},
				{ID: "all-charts", Label: "多维交互数据看板", Desc: "跨品牌/时间/渠道/指标自由组合筛选 · 折线/柱状/漏斗/环形图表", Icon: "activity", Kind: "native", View: "analytics", Group: "全域总览与图表"},
				{ID: "all-studio", Label: "创作与 14 端预览", Desc: "母本撰写 · 真机封面 · 一键多端变体 · 广告法与 GEO 自检", Icon: "edit", Kind: "module", ModuleID: "composer", Query: "embed=1", Group: "内容与社媒运营"},
				{ID: "all-dispatch", Label: "多平台分发与排期", Desc: "L1 官方直发与 L2 零密码浏览器接力工单队列", Icon: "send", Kind: "module", ModuleID: "dispatch", Query: "view=queue&embed=1", Group: "内容与社媒运营"},
				{ID: "all-social", Label: "社媒自动采集与评论", Desc: "14 平台全自动曝光/点赞/评论监控与高意向线索捕获", Icon: "activity", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=engagement&embed=1", Group: "内容与社媒运营"},
				{ID: "all-shortlinks", Label: "归因短链与二维码", Desc: "/r/短码 302 自动追踪与高清可扫 SVG 二维码", Icon: "link", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=shortlinks&embed=1", Group: "内容与社媒运营"},
				{ID: "all-ecom", Label: "全电商漏斗与 GMV", Desc: "19 平台独立站/国内/跨境/O2O 医药电商流量与实时订单", Icon: "bag", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=ecom&embed=1", Group: "全电商与 O2O"},
				{ID: "all-ecom-geo", Label: "商详 SEO/GEO 与 AI 雷达", Desc: "19 平台商品页 Schema 体检 · JSON-LD 生成 · AI 购物推荐排名", Icon: "spark", Kind: "module", ModuleID: "geo-lab", Query: "tab=ecom&embed=1", Group: "全电商与 O2O"},
				{ID: "all-sites", Label: "站点与电商店铺资产", Desc: "独立站/官网 llms.txt & sitemap + 19 种电商店铺/O2O 门店接入", Icon: "store", Kind: "module", ModuleID: "dispatch", Query: "view=sites&embed=1", Group: "全电商与 O2O"},
				{ID: "all-traffic", Label: "访客地图与 AI 爬虫", Desc: "Natural Earth 110m 全球热力图 · 住宅/机房 IP 质量 · AI 爬虫排行", Icon: "globe", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=traffic&embed=1", Group: "SEO / GEO 护城河"},
				{ID: "all-audit", Label: "网页 SEO/GEO 与 SERP", Desc: "HTML/公网 URL 双项体检 · 分级修复手风琴 · SERP 预览抽屉", Icon: "search", Kind: "module", ModuleID: "geo-lab", Query: "tab=audit&embed=1", Group: "SEO / GEO 护城河"},
				{ID: "all-bots", Label: "38-Bot AI 爬虫矩阵", Desc: "robots.txt 38 大海内外 AI 爬虫放行核验与 11 天记忆半衰期", Icon: "shield", Kind: "module", ModuleID: "geo-lab", Query: "tab=crawlers&embed=1", Group: "SEO / GEO 护城河"},
				{ID: "all-decay", Label: "26 引擎 AI 引用与衰减", Desc: "26 大海内外 AI 搜索引擎全景监控、一键实网探测与双周刷新提醒", Icon: "activity", Kind: "module", ModuleID: "geo-lab", Query: "tab=decay&embed=1", Group: "SEO / GEO 护城河"},
				{ID: "all-rewrite", Label: "AutoGEO 结构化改写", Desc: "一键生成 BLUF 直答 + 对比表格 + FAQPage 友好版本", Icon: "edit", Kind: "module", ModuleID: "geo-lab", Query: "tab=rewrite&embed=1", Group: "SEO / GEO 护城河"},
				{ID: "all-mcg", Label: "MCG 算法引擎与 A/B", Desc: "独立算法模块 M8 · 文案 A/B 实验室 · 14 平台热调参 · L1–L4 漂移校准", Icon: "spark", Kind: "module", ModuleID: "mcg-engine", Query: "embed=1", Group: "SEO / GEO 护城河"},
				{ID: "all-leads", Label: "全渠道线索与成交", Desc: "表单 + 社媒评论 + 电商问答高意向客户、PV/合规分流与成交", Icon: "users", Kind: "module", ModuleID: "leads-bridge", Query: "filter=all&embed=1", Group: "线索与 ROI 精算"},
				{ID: "all-roi", Label: "ROI 预算与实盘精算", Desc: "via54SocialROIPro 只读精算 · P10/P50/P90 口袋瀑布", Icon: "zap", Kind: "module", ModuleID: "via54-socialroi-pro", Query: "embed=1", Group: "线索与 ROI 精算"},
				{ID: "all-keys", Label: "外挂密钥、Webhook 与埋点", Desc: "TikHub 外挂 · 16 项官方/电商/O2O API Key · 7 路 Webhook · 日志导入", Icon: "key", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=setup&embed=1", Group: "系统配置与治理"},
				{ID: "all-ops", Label: "自动巡检、备份与审计", Desc: "定时排期/社媒/漂移自动调度 · 一键周报 · 全量备份与操作审计日志", Icon: "activity", Kind: "native", View: "ops-center", Group: "系统配置与治理"},
				{ID: "all-rbac", Label: "成员与角色权限 (RBAC)", Desc: "切换单人/团队强鉴权模式 · 管理成员账号、品牌授权与服务端权限矩阵", Icon: "shield", Kind: "native", View: "rbac-admin", Group: "系统配置与治理"},
				{ID: "all-mcp", Label: "AI 助手接入 MCP", Desc: "Cursor / Antigravity / Hermes 一键接入配置与工具权限清单", Icon: "cpu", Kind: "native", View: "agent-mcp", Group: "系统配置与治理"},
				{ID: "all-mods", Label: "可拆解模块管理", Desc: "插件热插拔启停、独立运行健康探测与动态注册", Icon: "box", Kind: "native", View: "modules", Group: "系统配置与治理"},
			},
		},
		{
			ID:        "executive",
			Name:      "老板 / 增长一号位",
			ShortName: "老板视角",
			Tagline:   "全域曝光、独立站访客、全电商 GMV、线索营收与 ROI 经营驾驶舱",
			NavItems: []WorkspaceNavItem{
				{ID: "exec-overview", Label: "全域经营驾驶舱", Desc: "全渠道曝光 · 官网访客 · 电商 GMV · 成交营收 · 全链路归因", Icon: "grid", Kind: "native", View: "overview", Group: "经营决策"},
				{ID: "exec-charts", Label: "多维交互数据看板", Desc: "跨品牌/渠道/指标自由组合筛选 · 柱状对比 · 转化漏斗 · 环形结构", Icon: "activity", Kind: "native", View: "analytics", Group: "经营决策"},
				{ID: "exec-ecom", Label: "全电商漏斗与 GMV", Desc: "19 平台独立站/国内/跨境/O2O 电商流量与实时订单", Icon: "bag", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=ecom&embed=1", Group: "核心业绩"},
				{ID: "exec-leads", Label: "全渠道线索与营收", Desc: "表单 + 社媒评论 + 电商问大家高意向客户与成交", Icon: "users", Kind: "module", ModuleID: "leads-bridge", Query: "embed=1", Group: "核心业绩"},
				{ID: "exec-roi", Label: "ROI 预算与实盘精算", Desc: "via54SocialROIPro 只读精算 · P10/P50/P90 口袋瀑布", Icon: "zap", Kind: "module", ModuleID: "via54-socialroi-pro", Query: "embed=1", Group: "核心业绩"},
				{ID: "exec-geo", Label: "AI 搜索与购物声量", Desc: "官网 & 商品页 SEO/GEO 得分与 11 天留存衰减", Icon: "spark", Kind: "module", ModuleID: "geo-lab", Query: "tab=ecom&embed=1", Group: "增长护城河"},
				{ID: "exec-mcg", Label: "MCG 算法与漂移监控", Desc: "M8 独立算法模块 · 文案 A/B 实验室 · 四层更新节律", Icon: "cpu", Kind: "module", ModuleID: "mcg-engine", Query: "embed=1", Group: "增长护城河"},
			},
		},
		{
			ID:        "content",
			Name:      "内容与社媒运营",
			ShortName: "内容运营",
			Tagline:   "一站式创作、14 端原生预览、多平台排期分发、免短链互动采集与归因短链",
			NavItems: []WorkspaceNavItem{
				{ID: "cnt-home", Label: "内容今日工作台", Desc: "待确认发布工单 · 社媒新增互动 · 评论区线索待办", Icon: "home", Kind: "native", View: "role-home", Group: "今日待办"},
				{ID: "cnt-studio", Label: "创作与 14 端预览", Desc: "母本撰写 · 真机封面 · 一键多端变体 · 广告法与 GEO 自检", Icon: "edit", Kind: "module", ModuleID: "composer", Query: "embed=1", Group: "生产与发布"},
				{ID: "cnt-dispatch", Label: "多平台分发与排期", Desc: "L1 官方直发与 L2 零密码浏览器接力工单队列", Icon: "send", Kind: "module", ModuleID: "dispatch", Query: "view=queue&embed=1", Group: "生产与发布"},
				{ID: "cnt-social", Label: "社媒自动采集与评论", Desc: "14 平台全自动曝光/点赞/评论监控与高意向线索捕获", Icon: "activity", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=engagement&embed=1", Group: "效果复盘"},
				{ID: "cnt-shortlinks", Label: "归因短链与二维码", Desc: "/r/短码 302 自动追踪与高清可扫 SVG 二维码", Icon: "link", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=shortlinks&embed=1", Group: "效果复盘"},
			},
		},
		{
			ID:        "ecommerce",
			Name:      "电商增长运营",
			ShortName: "电商运营",
			Tagline:   "聚合独立站、淘天/京东/抖店/小红书店铺与 Amazon/TikTok Shop 的流量、商详 SEO/GEO 与成交",
			NavItems: []WorkspaceNavItem{
				{ID: "ec-home", Label: "电商今日工作台", Desc: "全电商 GMV · 4 级转化漏斗 · 低分商详与客诉待办", Icon: "home", Kind: "native", View: "role-home", Group: "今日待办"},
				{ID: "ec-funnel", Label: "电商访客漏斗与订单", Desc: "19 平台商详 UV → 加购 → 结账 → 实时订单与卖家同步（含 O2O 美团/饿了么买药）", Icon: "bag", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=ecom&embed=1", Group: "电商运营"},
				{ID: "ec-geoseo", Label: "商详 SEO/GEO 与 AI 雷达", Desc: "19 平台商品页 Schema 体检 · JSON-LD 生成 · AI 购物推荐排名", Icon: "spark", Kind: "module", ModuleID: "geo-lab", Query: "tab=ecom&embed=1", Group: "电商运营"},
				{ID: "ec-leads", Label: "买家问答与中差评预警", Desc: "电商大客户采购问答、问大家与中差评客诉跟进", Icon: "users", Kind: "module", ModuleID: "leads-bridge", Query: "channel=ecom&embed=1", Group: "客户与复购"},
				{ID: "ec-stores", Label: "电商店铺与独立站资产", Desc: "统一管理独立站商城与国内/跨境电商店铺接入", Icon: "store", Kind: "module", ModuleID: "dispatch", Query: "view=sites&embed=1", Group: "资产与测算"},
				{ID: "ec-roi", Label: "种草转化 ROI 测算", Desc: "测算社媒种草带动的 30 天搜索溢出与电商净利", Icon: "zap", Kind: "module", ModuleID: "via54-socialroi-pro", Query: "embed=1", Group: "资产与测算"},
			},
		},
		{
			ID:        "seo_geo",
			Name:      "SEO / GEO 分析师",
			ShortName: "SEO / GEO",
			Tagline:   "独立站真实访客与 IP 质量、38 大 AI 爬虫放行矩阵、技术 SEO/GEO 体检与 11 天衰减刷新",
			NavItems: []WorkspaceNavItem{
				{ID: "geo-home", Label: "GEO 流量态势台", Desc: "官网真人访客 · AI 爬虫抓取 · 14 天衰减告警待办", Icon: "home", Kind: "native", View: "role-home", Group: "今日待办"},
				{ID: "geo-traffic", Label: "访客地图与 AI 爬虫", Desc: "Natural Earth 110m 全球热力图 · 住宅/机房 IP 质量 · AI 爬虫排行", Icon: "globe", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=traffic&embed=1", Group: "流量与爬虫"},
				{ID: "geo-audit", Label: "网页 SEO/GEO 与 SERP", Desc: "HTML/公网 URL 双项体检 · 分级修复手风琴 · SERP 预览抽屉", Icon: "search", Kind: "module", ModuleID: "geo-lab", Query: "tab=audit&embed=1", Group: "技术诊断"},
				{ID: "geo-ecom", Label: "电商商详 Schema 诊断", Desc: "Product/Offer/Rating/ReturnPolicy/FAQPage 专项体检", Icon: "bag", Kind: "module", ModuleID: "geo-lab", Query: "tab=ecom&embed=1", Group: "技术诊断"},
				{ID: "geo-bots", Label: "38-Bot AI 爬虫矩阵", Desc: "robots.txt 38 大海内外 AI 爬虫放行核验与 11 天记忆半衰期", Icon: "shield", Kind: "module", ModuleID: "geo-lab", Query: "tab=crawlers&embed=1", Group: "优化工具"},
				{ID: "geo-decay", Label: "26 引擎 AI 引用与衰减", Desc: "26 大海内外 AI 搜索引擎全景监控、一键实网探测与双周刷新提醒", Icon: "activity", Kind: "module", ModuleID: "geo-lab", Query: "tab=decay&embed=1", Group: "优化工具"},
				{ID: "geo-rewrite", Label: "AutoGEO 结构化改写", Desc: "一键生成 BLUF 直答 + 对比表格 + FAQPage 友好版本", Icon: "edit", Kind: "module", ModuleID: "geo-lab", Query: "tab=rewrite&embed=1", Group: "优化工具"},
				{ID: "geo-mcg", Label: "MCG 算法引擎 (M8)", Desc: "独立可插拔算法实验室 · A/B 对比 · 14 平台热调参 · L1–L4 校准", Icon: "spark", Kind: "module", ModuleID: "mcg-engine", Query: "embed=1", Group: "优化工具"},
			},
		},
		{
			ID:        "sales",
			Name:      "销售与商务",
			ShortName: "销售商务",
			Tagline:   "聚焦全渠道高意向 HOT/WARM 客户线索跟进、商机推进与成交额归因",
			NavItems: []WorkspaceNavItem{
				{ID: "sls-home", Label: "销售今日工作台", Desc: "今日待联系高意向线索 · 成交额与转化率一览", Icon: "home", Kind: "native", View: "role-home", Group: "今日跟进"},
				{ID: "sls-hot", Label: "高意向线索收件箱", Desc: "自动预筛 HOT 级意向客户（表单 + 社媒评论 + 电商问大家）", Icon: "users", Kind: "module", ModuleID: "leads-bridge", Query: "filter=hot&embed=1", Group: "线索转化"},
				{ID: "sls-all", Label: "全部客户与成交管理", Desc: "完整 CRM 线索列表、跟进状态与成交额录入", Icon: "bag", Kind: "module", ModuleID: "leads-bridge", Query: "filter=all&embed=1", Group: "线索转化"},
			},
		},
		{
			ID:        "admin",
			Name:      "系统与连接中心",
			ShortName: "系统配置",
			Tagline:   "统一收口站点店铺接入、TikHub 外挂与 16 项 API 密钥、Webhook、成员 RBAC 权限、MCP 与模块插拔",
			NavItems: []WorkspaceNavItem{
				{ID: "adm-home", Label: "系统状态与连接总览", Desc: "模块健康 · 密钥与通道就绪度 · 安全鉴权状态", Icon: "home", Kind: "native", View: "role-home", Group: "系统状态"},
				{ID: "adm-keys", Label: "外挂密钥、Webhook 与埋点", Desc: "TikHub 外挂 · 16 项官方/电商/O2O API Key · 7 路 Webhook · 日志导入", Icon: "key", Kind: "module", ModuleID: "pulse-analytics", Query: "tab=setup&embed=1", Group: "连接与密钥"},
				{ID: "adm-sites", Label: "站点与电商店铺接入", Desc: "独立站/官网 llms.txt & sitemap + 19 种电商店铺/O2O 门店资产管理", Icon: "store", Kind: "module", ModuleID: "dispatch", Query: "view=sites&embed=1", Group: "连接与密钥"},
				{ID: "adm-mcg", Label: "MCG 算法引擎调参 (M8)", Desc: "独立算法模块热调参、版本快照与外部接入管理", Icon: "spark", Kind: "module", ModuleID: "mcg-engine", Query: "embed=1", Group: "安全与扩展"},
				{ID: "adm-ops", Label: "自动巡检、备份与审计", Desc: "定时排期/社媒/漂移自动调度 · 一键周报 · 全量备份与操作审计日志", Icon: "activity", Kind: "native", View: "ops-center", Group: "安全与扩展"},
				{ID: "adm-rbac", Label: "成员与角色权限 (RBAC)", Desc: "切换单人/团队强鉴权模式 · 管理成员账号、品牌授权与服务端权限矩阵", Icon: "shield", Kind: "native", View: "rbac-admin", Group: "安全与扩展"},
				{ID: "adm-mcp", Label: "AI 助手接入 MCP", Desc: "Cursor / Antigravity / Hermes 一键接入配置与工具权限清单", Icon: "cpu", Kind: "native", View: "agent-mcp", Group: "安全与扩展"},
				{ID: "adm-mods", Label: "可拆解模块管理", Desc: "插件热插拔启停、独立运行健康探测与动态注册", Icon: "box", Kind: "native", View: "modules", Group: "安全与扩展"},
			},
		},
	}
}

func (h *HubServer) fetchModuleJSON(modID, path string) map[string]interface{} {
	h.mu.RLock()
	mod, ok := h.modules[modID]
	h.mu.RUnlock()
	if !ok || !mod.Enabled {
		return nil
	}
	target := strings.TrimRight(mod.BaseURL, "/") + "/" + strings.TrimLeft(path, "/")
	resp, err := moduleFetchClient.Get(target)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	var out map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil
	}
	return out
}

func mapFloat(m map[string]interface{}, key string) float64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return 0
}

func mapMap(m map[string]interface{}, key string) map[string]interface{} {
	if m == nil {
		return nil
	}
	if sub, ok := m[key].(map[string]interface{}); ok {
		return sub
	}
	return nil
}

func mapSlice(m map[string]interface{}, key string) []interface{} {
	if m == nil {
		return nil
	}
	if sl, ok := m[key].([]interface{}); ok {
		return sl
	}
	return nil
}

func (h *HubServer) EnrichOverviewWithLiveModules(ov map[string]interface{}, brandFilter ...string) map[string]interface{} {
	brandQ := ""
	if len(brandFilter) > 0 {
		b := strings.TrimSpace(brandFilter[0])
		if b != "" && b != "all" {
			brandQ = "?brand_id=" + url.QueryEscape(b)
		}
	}
	var wg sync.WaitGroup
	var pulseEcom, geoSum, dispSum map[string]interface{}
	wg.Add(3)
	go func() { defer wg.Done(); pulseEcom = h.fetchModuleJSON("pulse-analytics", "/api/v1/ecom/summary"+brandQ) }()
	go func() { defer wg.Done(); geoSum = h.fetchModuleJSON("geo-lab", "/api/v1/summary"+brandQ) }()
	go func() { defer wg.Done(); dispSum = h.fetchModuleJSON("dispatch", "/api/v1/summary"+brandQ) }()
	wg.Wait()

	kpis := mapMap(ov, "kpis")
	if kpis != nil {
		ecTot := mapMap(pulseEcom, "totals")
		kpis["ecom_gmv_rmb"] = mapFloat(ecTot, "total_gmv_rmb")
		kpis["ecom_orders"] = int(mapFloat(ecTot, "total_orders"))
		kpis["ecom_uv"] = int(mapFloat(ecTot, "total_uv"))
		kpis["ecom_pages_count"] = int(mapFloat(geoSum, "ecom_pages_count"))
		kpis["pending_tickets"] = int(mapFloat(dispSum, "pending_l2_handoff"))
	}
	return ov
}

func fmtComma(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var out []byte
	rem := len(s) % 3
	if rem > 0 {
		out = append(out, s[:rem]...)
		if len(s) > rem {
			out = append(out, ',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		out = append(out, s[i:i+3]...)
		if i+3 < len(s) {
			out = append(out, ',')
		}
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

// BuildWorkspaceSnapshot aggregates real-time role-specific KPIs, Today To-Do cards, and summary rows.
func (h *HubServer) BuildWorkspaceSnapshot(role string, brandFilter ...string) map[string]interface{} {
	if _, ok := ValidRoles[role]; !ok {
		role = "executive"
	}
	brandID := ""
	brandQ := ""
	brandAmp := ""
	if len(brandFilter) > 0 {
		b := strings.TrimSpace(brandFilter[0])
		if b != "" && b != "all" {
			brandID = b
			brandQ = "?brand_id=" + url.QueryEscape(b)
			brandAmp = "&brand_id=" + url.QueryEscape(b)
		}
	}

	var wg sync.WaitGroup
	var compSum, dispSum, dispTkts, pulseSum, pulseEcom, pulseCfg, geoSum, geoPages, leadsSum, leadsList map[string]interface{}
	fetch := func(dst *map[string]interface{}, mod, path string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			*dst = h.fetchModuleJSON(mod, path)
		}()
	}

	switch role {
	case "content":
		fetch(&compSum, "composer", "/api/v1/summary"+brandQ)
		fetch(&dispSum, "dispatch", "/api/v1/summary"+brandQ)
		fetch(&dispTkts, "dispatch", "/api/v1/tickets?status=pending_human_publish"+brandAmp)
		fetch(&pulseSum, "pulse-analytics", "/api/v1/summary"+brandQ)
	case "ecommerce":
		fetch(&pulseEcom, "pulse-analytics", "/api/v1/ecom/summary"+brandQ)
		fetch(&geoSum, "geo-lab", "/api/v1/summary"+brandQ)
		fetch(&geoPages, "geo-lab", "/api/v1/ecom/pages"+brandQ)
		fetch(&leadsSum, "leads-bridge", "/api/v1/summary"+brandQ)
	case "seo_geo":
		fetch(&pulseSum, "pulse-analytics", "/api/v1/summary"+brandQ)
		fetch(&geoSum, "geo-lab", "/api/v1/summary"+brandQ)
		fetch(&geoPages, "geo-lab", "/api/v1/ecom/pages"+brandQ)
	case "sales":
		fetch(&leadsSum, "leads-bridge", "/api/v1/summary"+brandQ)
		fetch(&leadsList, "leads-bridge", "/api/v1/leads"+brandQ)
	case "admin":
		fetch(&pulseCfg, "pulse-analytics", "/api/v1/collector/config")
		fetch(&dispSum, "dispatch", "/api/v1/summary"+brandQ)
		fetch(&pulseEcom, "pulse-analytics", "/api/v1/ecom/summary"+brandQ)
	default: // executive
		fetch(&pulseSum, "pulse-analytics", "/api/v1/summary"+brandQ)
		fetch(&pulseEcom, "pulse-analytics", "/api/v1/ecom/summary"+brandQ)
		fetch(&geoSum, "geo-lab", "/api/v1/summary"+brandQ)
		fetch(&leadsSum, "leads-bridge", "/api/v1/summary"+brandQ)
		fetch(&dispSum, "dispatch", "/api/v1/summary"+brandQ)
	}
	wg.Wait()

	kpis := make([]map[string]interface{}, 0)
	todos := make([]map[string]interface{}, 0)
	tableTitle := ""
	tableCols := []string{}
	tableRows := make([][]string, 0)

	switch role {
	case "content":
		drafts := int(mapFloat(compSum, "drafts_total"))
		pendingL2 := int(mapFloat(dispSum, "pending_l2_handoff"))
		published := int(mapFloat(dispSum, "published"))
		pViews := int64(mapFloat(pulseSum, "platform_views"))
		pCmts := int64(mapFloat(pulseSum, "platform_comments"))
		slClicks := int64(mapFloat(pulseSum, "shortlink_clicks"))
		kpis = []map[string]interface{}{
			{"label": "创作库母本", "value": fmtComma(int64(drafts)), "sub": "支持 14 端像素预览", "badge": "内容资产", "tone": "info", "target_nav": "cnt-studio"},
			{"label": "待确认 L2 工单", "value": fmtComma(int64(pendingL2)), "sub": fmt.Sprintf("已发布 %s 条", fmtComma(int64(published))), "badge": "需浏览器确认", "tone": "warn", "target_nav": "cnt-dispatch"},
			{"label": "社媒累计曝光", "value": fmtComma(pViews), "sub": fmt.Sprintf("捕获评论 %s 条", fmtComma(pCmts)), "badge": "免短链直采", "tone": "ok", "target_nav": "cnt-social"},
			{"label": "归因短链点击", "value": fmtComma(slClicks), "sub": "/r/短码 302 追踪", "badge": "跨平台引流", "tone": "purple", "target_nav": "cnt-shortlinks"},
		}
		if pendingL2 > 0 {
			todos = append(todos, map[string]interface{}{
				"severity": "warn", "title": fmt.Sprintf("有 %d 条 L2 渠道发布工单待浏览器确认", pendingL2),
				"detail": "打开小红书/抖音/知乎创作者后台，使用 Chrome 伴侣一键预填并回传链接即可自动入池采集。",
				"action_label": "去处理工单", "target_nav": "cnt-dispatch",
			})
		}
		todos = append(todos,
			map[string]interface{}{
				"severity": "info", "title": "撰写新内容并一键生成 14 端适配变体与 3:4 封面",
				"detail": "内置广告法违禁词拦截与 GEO 可引用性自检，写完直接推送分发队列。",
				"action_label": "进入创作工坊", "target_nav": "cnt-studio",
			},
			map[string]interface{}{
				"severity": "ok", "title": fmt.Sprintf("巡检 13 平台社媒自动采集与 %s 条评论区互动", fmtComma(pCmts)),
				"detail": "支持粘贴任意 B站/掘金/抖音/小红书作品链接，高意向评论自动转入销售线索库。",
				"action_label": "查看社媒数据", "target_nav": "cnt-social",
			},
		)
		tableTitle = "待确认发布工单队列"
		tableCols = []string{"渠道", "标题", "状态", "创建时间"}
		for _, item := range mapSlice(dispTkts, "tickets") {
			if m, ok := item.(map[string]interface{}); ok {
				platCN := platformLabelCN(fmt.Sprint(m["platform"]))
				ts := fmt.Sprint(m["created_at"])
				if len(ts) > 16 {
					ts = ts[:16]
				}
				tableRows = append(tableRows, []string{
					platCN, fmt.Sprint(m["title"]), "待浏览器确认", strings.ReplaceAll(ts, "T", " "),
				})
				if len(tableRows) >= 6 {
					break
				}
			}
		}

	case "ecommerce":
		ecTot := mapMap(pulseEcom, "totals")
		ecFn := mapMap(pulseEcom, "funnel")
		gmv := mapFloat(ecTot, "total_gmv_rmb")
		uv := int(mapFloat(ecTot, "total_uv"))
		orders := int(mapFloat(ecTot, "total_orders"))
		negRev := int(mapFloat(ecTot, "negative_reviews"))
		atcRate := mapFloat(ecFn, "atc_rate_pct")
		pagesCnt := int(mapFloat(geoSum, "ecom_pages_count"))
		avgGeo := mapFloat(geoSum, "ecom_avg_geo")

		lowPages := 0
		tableTitle = "已监控电商商品页（独立站 / 国内 / 跨境）"
		tableCols = []string{"平台", "商品标题", "价格", "电商 SEO", "AI 购物 GEO"}
		for _, item := range mapSlice(geoPages, "pages") {
			if m, ok := item.(map[string]interface{}); ok {
				seo := int(mapFloat(m, "seo_score"))
				geo := int(mapFloat(m, "geo_score"))
				if seo < 70 || geo < 70 {
					lowPages++
				}
				if len(tableRows) < 8 {
					tableRows = append(tableRows, []string{
						fmt.Sprint(m["platform_name"]), fmt.Sprint(m["title"]), fmt.Sprintf("%s %s", m["currency"], m["price_text"]),
						fmt.Sprintf("%d 分", seo), fmt.Sprintf("%d 分", geo),
					})
				}
			}
		}
		kpis = []map[string]interface{}{
			{"label": "全电商累计 GMV", "value": "¥" + fmtComma(int64(gmv+0.5)), "sub": fmt.Sprintf("%s 笔成交订单", fmtComma(int64(orders))), "badge": "15 平台汇总", "tone": "ok", "target_nav": "ec-funnel"},
			{"label": "商详访客 UV", "value": fmtComma(int64(uv)), "sub": fmt.Sprintf("加购转化率 %.1f%%", atcRate), "badge": "漏斗入口", "tone": "info", "target_nav": "ec-funnel"},
			{"label": "监控商品页健康", "value": fmt.Sprintf("%d 款", pagesCnt), "sub": fmt.Sprintf("AI 购物 GEO 均分 %.0f", avgGeo), "badge": "17 平台识别", "tone": "purple", "target_nav": "ec-geoseo"},
			{"label": "中差评与采购问答", "value": fmtComma(int64(negRev)), "sub": "已联动客户线索池", "badge": "需优先跟进", "tone": "warn", "target_nav": "ec-leads"},
		}
		if lowPages > 0 {
			todos = append(todos, map[string]interface{}{
				"severity": "warn", "title": fmt.Sprintf("发现 %d 款商品页 SEO / AI 购物 GEO 低于 70 分", lowPages),
				"detail": "检查是否缺失 Product/Offer/AggregateRating/退换货政策 Schema，可一键生成标准 JSON-LD 代码。",
				"action_label": "去修复商详", "target_nav": "ec-geoseo",
			})
		}
		if negRev > 0 {
			todos = append(todos, map[string]interface{}{
				"severity": "err", "title": fmt.Sprintf("捕获 %d 条电商中差评/客诉预警", negRev),
				"detail": "已自动转入电商客诉与大客户问答看板，建议及时响应以保店铺 DSR 评分。",
				"action_label": "处理买家客诉", "target_nav": "ec-leads",
			})
		}
		todos = append(todos,
			map[string]interface{}{
				"severity": "info", "title": "查看 15 平台电商转化漏斗与实时订单 Webhook",
				"detail": "独立站自动接 pulse.js + Shopify/WooCommerce 订单秒推；淘天/京东/抖店/Amazon 支持卖家伴侣同步。",
				"action_label": "进入电商漏斗", "target_nav": "ec-funnel",
			},
			map[string]interface{}{
				"severity": "ok", "title": "登记核心品类购买意图词，追踪 AI 购物推荐排名",
				"detail": "监控 ChatGPT Shopping / Perplexity / 豆包购物对主推商品的推荐排名与引用来源。",
				"action_label": "打开 AI 购物雷达", "target_nav": "ec-geoseo",
			},
		)

	case "seo_geo":
		humans := int(mapFloat(pulseSum, "human_visits"))
		uniqIP := int(mapFloat(pulseSum, "unique_human_ips"))
		dcHits := int(mapFloat(pulseSum, "datacenter_ip_hits"))
		aiMap := mapMap(pulseSum, "ai_crawler_breakdown")
		aiTotal := 0
		for _, v := range aiMap {
			if n, ok := v.(float64); ok {
				aiTotal += int(n)
			}
		}
		somPct := mapFloat(geoSum, "overall_som_pct")
		samples := int(mapFloat(geoSum, "samples_total"))
		radarRec := int(mapFloat(geoSum, "shopping_radar_recommended"))
		kpis = []map[string]interface{}{
			{"label": "官网真实访客", "value": fmt.Sprintf("%d", humans), "sub": fmt.Sprintf("%d 独立 IP · 机房 %d", uniqIP, dcHits), "badge": "剔除爬虫", "tone": "info", "target_nav": "geo-traffic"},
			{"label": "AI 爬虫抓取次数", "value": fmt.Sprintf("%d", aiTotal), "sub": "GPT · Perplexity · 豆包", "badge": "21-Bot 监测", "tone": "purple", "target_nav": "geo-traffic"},
			{"label": "AI 搜索引用率", "value": fmt.Sprintf("%.1f%%", somPct), "sub": fmt.Sprintf("共抽检 %d 次", samples), "badge": "11 天半衰期", "tone": "ok", "target_nav": "geo-decay"},
			{"label": "AI 购物推荐上榜", "value": fmt.Sprintf("%d 次", radarRec), "sub": "电商购买意图词", "badge": "Shopping GEO", "tone": "warn", "target_nav": "geo-ecom"},
		}
		todos = append(todos,
			map[string]interface{}{
				"severity": "info", "title": "核验独立站 robots.txt 21 大 AI 爬虫放行策略",
				"detail": "确保 OAI-SearchBot、PerplexityBot、Claude-SearchBot、Bytespider、DeepSeekBot 未被误拦截。",
				"action_label": "检查 21-Bot 矩阵", "target_nav": "geo-bots",
			},
			map[string]interface{}{
				"severity": "warn", "title": "按 11 天半衰期复查老文章并做 AutoGEO 结构化刷新",
				"detail": "内容发布第 14 天 AI 记忆留存降至 41.4%，补充对比表格与量化数据可显著拉回引用率。",
				"action_label": "打开 AutoGEO 改写", "target_nav": "geo-rewrite",
			},
			map[string]interface{}{
				"severity": "ok", "title": "查看全球访客热力图与住宅/机房 IP 分布",
				"detail": "识别真实买家来源国家/城市与云机房 AI 代理节点。",
				"action_label": "进入访客地图", "target_nav": "geo-traffic",
			},
		)
		tableTitle = "AI 爬虫实时抓取排行"
		tableCols = []string{"AI 爬虫", "抓取次数", "建议策略"}
		for k, v := range aiMap {
			tableRows = append(tableRows, []string{k, fmt.Sprintf("%.0f", v), "建议 ALLOW 放行并维护 llms.txt"})
		}

	case "sales":
		totalLeads := int(mapFloat(leadsSum, "leads_total"))
		hotLeads := int(mapFloat(leadsSum, "hot_leads"))
		wonCnt := int(mapFloat(leadsSum, "won_deals"))
		rev := mapFloat(leadsSum, "revenue_rmb")
		convPct := 0.0
		if totalLeads > 0 {
			convPct = float64(wonCnt) * 100.0 / float64(totalLeads)
		}
		kpis = []map[string]interface{}{
			{"label": "高意向 (HOT) 线索", "value": fmtComma(int64(hotLeads)), "sub": "优先 15 分钟内联系", "badge": "高优先级", "tone": "err", "target_nav": "sls-hot"},
			{"label": "线索池总量", "value": fmtComma(int64(totalLeads)), "sub": "表单 + 社媒评论 + 电商问答", "badge": "全渠道汇总", "tone": "info", "target_nav": "sls-all"},
			{"label": "累计成交额", "value": "¥" + fmtComma(int64(rev+0.5)), "sub": fmt.Sprintf("已成单 %d 笔", wonCnt), "badge": "营收归因", "tone": "ok", "target_nav": "sls-all"},
			{"label": "线索成交转化率", "value": fmt.Sprintf("%.1f%%", convPct), "sub": "已归因至内容/平台", "badge": "漏斗效率", "tone": "purple", "target_nav": "sls-all"},
		}
		if hotLeads > 0 {
			todos = append(todos, map[string]interface{}{
				"severity": "err", "title": fmt.Sprintf("有 %d 条高意向 HOT 客户等待立即跟进", hotLeads),
				"detail": "包含询问报价、私有化部署、Demo 预约及企业批量采购的实时线索。",
				"action_label": "立即跟进 HOT 线索", "target_nav": "sls-hot",
			})
		}
		todos = append(todos, map[string]interface{}{
			"severity": "ok", "title": "跟进成单后及时录入成交额，自动回流内容 ROI 账本",
			"detail": "成交数据会实时同步到老板驾驶舱与 SocialROI 实盘回测，精准算出最能出单的内容。",
			"action_label": "打开全部客户库", "target_nav": "sls-all",
		})
		tableTitle = "最新高意向线索速览"
		tableCols = []string{"联系人 / 公司", "来源渠道", "咨询原话", "评级", "状态"}
		for _, item := range mapSlice(leadsList, "leads") {
			if m, ok := item.(map[string]interface{}); ok {
				if len(tableRows) < 8 {
					msg := fmt.Sprint(m["message"])
					if len([]rune(msg)) > 36 {
						msg = string([]rune(msg)[:36]) + "…"
					}
					contact := strings.TrimSpace(fmt.Sprint(m["contact_name"]))
					comp := strings.TrimSpace(fmt.Sprint(m["company"]))
					if comp != "" && comp != "<nil>" {
						contact = fmt.Sprintf("%s (%s)", contact, comp)
					}
					tierMap := map[string]string{"HOT": "高意向 HOT", "WARM": "中意向 WARM", "COLD": "待培育"}
					stageMap := map[string]string{"won": "已成交", "qualified": "跟进中", "open": "跟进中"}
					tierStr := tierMap[fmt.Sprint(m["intent_tier"])]
					if tierStr == "" {
						tierStr = fmt.Sprint(m["intent_tier"])
					}
					stStr := stageMap[fmt.Sprint(m["stage"])]
					if stStr == "" {
						stStr = fmt.Sprint(m["stage"])
					}
					tableRows = append(tableRows, []string{
						contact,
						platformLabelCN(fmt.Sprint(m["source_platform"])), msg, tierStr, stStr,
					})
				}
			}
		}

	case "admin":
		h.mu.RLock()
		modTotal := len(h.modules)
		modHealthy := 0
		for _, m := range h.modules {
			if m.Enabled && m.Healthy {
				modHealthy++
			}
		}
		h.mu.RUnlock()
		tikhubOn := false
		if b, ok := pulseCfg["tikhub_enabled"].(bool); ok {
			tikhubOn = b
		}
		cfgCount := 0
		for _, item := range mapSlice(pulseCfg, "keys") {
			if m, ok := item.(map[string]interface{}); ok {
				if c, ok2 := m["configured"].(bool); ok2 && c {
					cfgCount++
				}
			}
		}
		sitesCnt := int(mapFloat(dispSum, "connected_sites"))
		users := h.rbac.ListUsers()
		modeLabel := "单人快速切换模式"
		if h.rbac.AuthMode() == AuthModeEnforced {
			modeLabel = "团队强鉴权模式"
		}
		kpis = []map[string]interface{}{
			{"label": "可拆解模块健康", "value": fmt.Sprintf("%d / %d", modHealthy, modTotal), "sub": "微服务独立运行中", "badge": "热插拔在线", "tone": "ok", "target_nav": "adm-mods"},
			{"label": "外挂与官方密钥", "value": fmt.Sprintf("%d / 15", cfgCount), "sub": map[bool]string{true: "TikHub 外挂已启用", false: "TikHub 未配置"}[tikhubOn], "badge": "本机脱敏存储", "tone": "info", "target_nav": "adm-keys"},
			{"label": "已接入站点与店铺", "value": fmt.Sprintf("%d 个", sitesCnt), "sub": "官网 + 独立站 + 电商", "badge": "资产接入", "tone": "purple", "target_nav": "adm-sites"},
			{"label": "权限与成员模式", "value": fmt.Sprintf("%d 人", len(users)), "sub": modeLabel, "badge": "RBAC 网关", "tone": "warn", "target_nav": "adm-rbac"},
		}
		todos = append(todos,
			map[string]interface{}{
				"severity": "info", "title": "配置 TikHub 聚合外挂、14 项社媒/电商 API 密钥与 7 路 Webhook",
				"detail": "所有密钥统一收口于此，非管理员角色访问时 Go 网关直接返回 HTTP 403 拦截。",
				"action_label": "管理密钥与 Webhook", "target_nav": "adm-keys",
			},
			map[string]interface{}{
				"severity": "warn", "title": "配置团队成员账号并按需开启 RBAC 强制登录鉴权",
				"detail": fmt.Sprintf("当前处于「%s」，创建管理员账号后即可一键开启团队多角色强隔离。", modeLabel),
				"action_label": "管理成员与权限", "target_nav": "adm-rbac",
			},
			map[string]interface{}{
				"severity": "ok", "title": "将 AI Agent（Cursor / Claude / OpenClaw）接入统一 MCP 网关",
				"detail": "自动聚合全部启用模块的 MCP 工具，只读模块强制拦截一切写操作。",
				"action_label": "查看 MCP 接入", "target_nav": "adm-mcp",
			},
		)
		tableTitle = "系统模块运行健康总表"
		tableCols = []string{"模块 ID", "名称", "版本", "风险分级", "状态"}
		h.mu.RLock()
		mods := make([]*RegisteredModule, 0, len(h.modules))
		for _, m := range h.modules {
			mods = append(mods, m)
		}
		h.mu.RUnlock()
		sort.Slice(mods, func(i, j int) bool { return mods[i].ID < mods[j].ID })
		for _, m := range mods {
			st := "在线"
			if !m.Enabled {
				st = "已停用"
			} else if !m.Healthy {
				st = "异常"
			}
			riskCN := map[string]string{
				"read_only": "严格只读隔离", "internal_write": "内部状态写入", "low_write": "内容与配置写入", "external_write": "外部渠道分发",
			}[m.Manifest.RiskTier]
			if riskCN == "" {
				riskCN = m.Manifest.RiskTier
			}
			tableRows = append(tableRows, []string{m.ID, m.Manifest.Name, "v" + m.Manifest.Version, riskCN, st})
		}

	default: // executive or all
		ecTot := mapMap(pulseEcom, "totals")
		hotLeads := int(mapFloat(leadsSum, "hot_leads"))
		pendingL2 := int(mapFloat(dispSum, "pending_l2_handoff"))
		gmv := mapFloat(ecTot, "total_gmv_rmb")
		leadsNav := "exec-leads"
		ecomNav := "exec-ecom"
		dispatchNav := "switch:content"
		if role == "all" {
			leadsNav = "all-leads"
			ecomNav = "all-ecom"
			dispatchNav = "all-dispatch"
		}
		if hotLeads > 0 {
			todos = append(todos, map[string]interface{}{
				"severity": "err", "title": fmt.Sprintf("%d 条高意向 HOT 线索待销售跟进", hotLeads),
				"detail": "来自官网表单、社媒评论区与电商买家问答的实时商机。",
				"action_label": "查看线索库", "target_nav": leadsNav,
			})
		}
		if gmv > 0 {
			todos = append(todos, map[string]interface{}{
				"severity": "ok", "title": fmt.Sprintf("全电商已汇总 ¥%s 成交 GMV（19 平台）", fmtComma(int64(gmv+0.5))),
				"detail": "包含独立站 Order Webhook 实时订单与国内/跨境/O2O 卖家后台同步成交额。",
				"action_label": "查看电商漏斗", "target_nav": ecomNav,
			})
		}
		if pendingL2 > 0 {
			todos = append(todos, map[string]interface{}{
				"severity": "warn", "title": fmt.Sprintf("内容团队有 %d 条待确认 L2 发布工单", pendingL2),
				"detail": "可立即巡检并确认多平台分发工单进度。",
				"action_label": "查看分发队列", "target_nav": dispatchNav,
			})
		}
	}

	return map[string]interface{}{
		"role":         role,
		"role_label":   ValidRoles[role],
		"brand_id":     brandID,
		"kpis":         kpis,
		"todos":        todos,
		"table_title":  tableTitle,
		"table_cols":   tableCols,
		"table_rows":   tableRows,
		"generated_at": time.Now().UTC().Format(time.RFC3339),
	}
}

func platformLabelCN(code string) string {
	m := map[string]string{
		"xiaohongshu": "小红书", "douyin": "抖音", "wechat_oa": "微信公众号", "wechat_channels": "视频号",
		"kuaishou": "快手", "bilibili": "B站", "zhihu": "知乎", "juejin": "掘金", "youtube": "YouTube",
		"tiktok": "TikTok", "x": "X", "reddit": "Reddit", "facebook": "Facebook", "linkedin": "LinkedIn",
		"instagram": "Instagram", "independent_site": "独立站", "website": "品牌官网", "direct": "直接访问",
		"(direct)": "直接访问", "google": "Google 搜索", "baidu": "百度搜索",
		"shopify": "Shopify", "woocommerce": "WooCommerce", "shopline": "SHOPLINE", "shoplazza": "店匠",
		"taobao_tmall": "淘宝/天猫", "jd": "京东", "pinduoduo": "拼多多", "douyin_shop": "抖音小店",
		"xhs_shop": "小红书店铺", "wechat_shop": "微信小店", "amazon": "Amazon", "tiktok_shop": "TikTok Shop",
		"shopee": "Shopee", "stripe_checkout": "Stripe", "site_via54brand": "品牌官网",
		"ali_health": "阿里健康大药房", "jd_health": "京东健康大药房", "meituan_health": "美团买药 O2O",
		"eleme_health": "饿了么买药 O2O", "web_form": "官网表单", "ecommerce_qa": "电商问答",
		"bing_news": "Bing 实时新闻", "searxng_web": "SearXNG 索引",
		"deepseek (live)": "DeepSeek", "minimax-m2 (live)": "MiniMax 海螺",
		"minimax 海螺 ai (live)": "MiniMax 海螺", "minimax 海螺 ai": "MiniMax 海螺",
		"zhipu glm-4-flash (live)": "智谱清言 GLM", "智谱清言 glm (live)": "智谱清言 GLM",
		"searxng web index (live)": "SearXNG 索引", "searxng 全网实时索引": "SearXNG 索引",
		"perplexity": "Perplexity", "perplexity (live)": "Perplexity",
		"chatgpt": "ChatGPT", "chatgpt search": "ChatGPT", "chatgpt search (live)": "ChatGPT",
		"gemini": "Gemini", "google gemini / ai overviews": "Google Gemini", "google gemini / ai overviews (live)": "Google Gemini",
		"claude": "Claude", "claude search": "Claude", "claude search (live)": "Claude",
		"grok (xai)": "Grok (xAI)", "grok (xai) (live)": "Grok (xAI)",
		"microsoft copilot / bing ai": "Copilot / Bing AI", "meta ai": "Meta AI",
		"apple intelligence": "Apple AI", "mistral le chat": "Mistral",
		"豆包 ai 搜索": "豆包 AI", "豆包 ai 搜索 (live)": "豆包 AI",
		"腾讯元宝": "腾讯元宝", "腾讯元宝 (live)": "腾讯元宝",
		"kimi 智能助手": "Kimi", "kimi 智能助手 (live)": "Kimi",
		"通义千问": "通义千问", "通义千问 (live)": "通义千问",
		"文心一言 / 百度 ai": "文心 / 百度 AI", "秘塔 ai 搜索": "秘塔 AI",
		"夸克 ai 搜索": "夸克 AI", "纳米 ai 搜索": "纳米 AI (360)",
		"讯飞星火": "讯飞星火", "阶跃星辰跃问": "跃问 StepFun", "知乎直答": "知乎直答",
		"you.com ai": "You.com", "brave search ai / duck.ai": "Brave / Duck.ai",
	}
	if cn, ok := m[strings.ToLower(strings.TrimSpace(code))]; ok {
		return cn
	}
	return code
}

func inferEventChannel(ev AttributionEvent) string {
	if ev.Data != nil {
		for _, k := range []string{"platform", "utm_source", "source_platform", "engine", "bot_name"} {
			if s, ok := ev.Data[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.ToLower(strings.TrimSpace(s))
			}
		}
	}
	if ev.Type == "visit.attributed" {
		return "direct"
	}
	return ""
}

// BuildMultiDimAnalytics builds a unified multi-dimensional interactive chart dataset across
// time, brand, channel, funnel stages, AI engines, e-commerce platforms, social platforms, and lead structures.
func (h *HubServer) BuildMultiDimAnalytics(days int, brandFilter, channelFilter string) map[string]interface{} {
	if days <= 0 || days > 90 {
		days = 30
	}
	brandID := strings.TrimSpace(brandFilter)
	if brandID == "all" {
		brandID = ""
	}
	chanID := strings.ToLower(strings.TrimSpace(channelFilter))
	if chanID == "all" {
		chanID = ""
	}
	now := time.Now().UTC()
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)

	type seriesBucket struct {
		Key              string  `json:"full_key"`
		Label            string  `json:"label"`
		Visits           int     `json:"visits"`
		PlatformViews    int     `json:"platform_views"`
		PlatformLikes    int     `json:"platform_likes"`
		PlatformComments int     `json:"platform_comments"`
		AICrawls         int     `json:"ai_crawls"`
		GEOCited         int     `json:"geo_cited"`
		Leads            int     `json:"leads"`
		HotLeads         int     `json:"hot_leads"`
		RevenueRMB       float64 `json:"revenue_rmb"`
	}

	buckets := make([]*seriesBucket, 0)
	bMap := make(map[string]*seriesBucket)
	if days == 1 {
		for i := 23; i >= 0; i-- {
			t := now.Add(-time.Duration(i) * time.Hour)
			k := t.Format("2006-01-02 15:00")
			b := &seriesBucket{Key: k, Label: t.Format("15:00")}
			buckets = append(buckets, b)
			bMap[k] = b
		}
	} else {
		for i := days - 1; i >= 0; i-- {
			t := now.AddDate(0, 0, -i)
			k := t.Format("2006-01-02")
			b := &seriesBucket{Key: k, Label: t.Format("01-02")}
			buckets = append(buckets, b)
			bMap[k] = b
		}
	}

	h.mu.RLock()
	eventsCopy := make([]AttributionEvent, len(h.events))
	copy(eventsCopy, h.events)
	h.mu.RUnlock()

	cidBrand := make(map[string]string)
	seenBrands := make(map[string]bool)
	for _, ev := range eventsCopy {
		b := inferBrandID(ev)
		if b != "" {
			seenBrands[b] = true
			if ev.Canonical.ContentID != "" {
				cidBrand[ev.Canonical.ContentID] = b
			}
		}
	}

	type brandAgg struct {
		BrandID          string  `json:"brand_id"`
		Label            string  `json:"label"`
		Visits           int     `json:"visits"`
		PlatformViews    int     `json:"platform_views"`
		PlatformLikes    int     `json:"platform_likes"`
		PlatformComments int     `json:"platform_comments"`
		AICrawls         int     `json:"ai_crawls"`
		GEOSamples       int     `json:"geo_samples"`
		GEOCited         int     `json:"geo_cited"`
		GEOSomPct        float64 `json:"geo_som_pct"`
		EcomUV           int     `json:"ecom_uv"`
		EcomOrders       int     `json:"ecom_orders"`
		EcomGMVRMB       float64 `json:"ecom_gmv_rmb"`
		EcomPagesCount   int     `json:"ecom_pages_count"`
		EcomAvgSEO       float64 `json:"ecom_avg_seo"`
		EcomAvgGEO       float64 `json:"ecom_avg_geo"`
		Leads            int     `json:"leads"`
		HotLeads         int     `json:"hot_leads"`
		RevenueRMB       float64 `json:"revenue_rmb"`
	}

	displayMap := h.brands.DisplayMap()
	regBrands := h.brands.List()
	brandOrder := make([]string, 0, len(regBrands)+len(seenBrands))
	brandOrderSeen := make(map[string]bool)
	for _, rb := range regBrands {
		brandOrder = append(brandOrder, rb.BrandID)
		brandOrderSeen[rb.BrandID] = true
	}
	for b := range seenBrands {
		if !brandOrderSeen[b] {
			brandOrder = append(brandOrder, b)
			brandOrderSeen[b] = true
		}
	}
	brandMap := make(map[string]*brandAgg)
	activeBrandOrder := make([]string, 0, len(brandOrder))
	for _, bid := range brandOrder {
		if !seenBrands[bid] {
			continue
		}
		lbl := displayMap[bid]
		if lbl == "" {
			lbl = bid
		}
		// Short clean label for bar chart X-axis
		shortLbl := strings.Split(lbl, " ")[0]
		brandMap[bid] = &brandAgg{BrandID: bid, Label: shortLbl}
		activeBrandOrder = append(activeBrandOrder, bid)
	}

	availChannels := make(map[string]int)
	var totVisits, totViews, totLikes, totComments, totAICrawls, totGEOCited, totGEOSamples, totLeads, totHotLeads, totConversions int
	var totRevenue float64

	for _, ev := range eventsCopy {
		t, err := time.Parse(time.RFC3339, ev.Time)
		if err != nil {
			t = now
		}
		if t.Before(cutoff) {
			continue
		}
		evBrand := inferBrandID(ev)
		if evBrand == "" && ev.Canonical.ContentID != "" {
			evBrand = cidBrand[ev.Canonical.ContentID]
		}
		evChan := inferEventChannel(ev)

		// Record available channels within active brand scope BEFORE channel filter
		if (brandID == "" || evBrand == brandID) && evChan != "" {
			availChannels[evChan]++
		}

		if chanID != "" && evChan != chanID {
			continue
		}

		// Accumulate brand comparison (across all brands, respecting days + channel)
		ba := brandMap[evBrand]
		inBrandScope := brandID == "" || evBrand == brandID

		var bKey string
		if days == 1 {
			bKey = t.UTC().Format("2006-01-02 15:00")
		} else {
			bKey = t.UTC().Format("2006-01-02")
		}
		sb := bMap[bKey]

		switch ev.Type {
		case "visit.attributed":
			if ba != nil {
				ba.Visits++
			}
			if inBrandScope {
				totVisits++
				if sb != nil {
					sb.Visits++
				}
			}
		case "aibot.crawled":
			if ba != nil {
				ba.AICrawls++
			}
			if inBrandScope {
				totAICrawls++
				if sb != nil {
					sb.AICrawls++
				}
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
			if ba != nil {
				ba.PlatformViews += v
				ba.PlatformLikes += l
				ba.PlatformComments += cm
			}
			if inBrandScope {
				totViews += v
				totLikes += l
				totComments += cm
				if sb != nil {
					sb.PlatformViews += v
					sb.PlatformLikes += l
					sb.PlatformComments += cm
				}
			}
		case "geo.citation_sampled":
			cited, _ := ev.Data["cited"].(bool)
			if ba != nil {
				ba.GEOSamples++
				if cited {
					ba.GEOCited++
				}
			}
			if inBrandScope {
				totGEOSamples++
				if cited {
					totGEOCited++
					if sb != nil {
						sb.GEOCited++
					}
				}
			}
		case "lead.captured":
			isHot := false
			if tier, ok := ev.Data["intent_tier"].(string); ok && strings.EqualFold(tier, "HOT") {
				isHot = true
			}
			if ba != nil {
				ba.Leads++
				if isHot {
					ba.HotLeads++
				}
			}
			if inBrandScope {
				totLeads++
				if isHot {
					totHotLeads++
				}
				if sb != nil {
					sb.Leads++
					if isHot {
						sb.HotLeads++
					}
				}
			}
		case "deal.converted":
			rev := 0.0
			if r, ok := ev.Data["amount_rmb"].(float64); ok {
				rev = r
			}
			if ba != nil {
				ba.RevenueRMB += rev
			}
			if inBrandScope {
				totConversions++
				totRevenue += rev
				if sb != nil {
					sb.RevenueRMB += rev
				}
			}
		}
	}

	// Parallel fan-out to live modules for rich cross-platform & cross-brand breakdowns
	brandQ := ""
	if brandID != "" {
		brandQ = "?brand_id=" + url.QueryEscape(brandID)
	}
	var wg sync.WaitGroup
	var ecomSum, engData, allCitations, allEcomPages, allLeads, geoEngines map[string]interface{}
	brandEcom := make(map[string]map[string]interface{})
	var beMu sync.Mutex

	wg.Add(6)
	go func() { defer wg.Done(); ecomSum = h.fetchModuleJSON("pulse-analytics", "/api/v1/ecom/summary"+brandQ) }()
	go func() { defer wg.Done(); engData = h.fetchModuleJSON("pulse-analytics", "/api/v1/engagement/summary"+brandQ) }()
	go func() { defer wg.Done(); allCitations = h.fetchModuleJSON("geo-lab", "/api/v1/citations") }()
	go func() { defer wg.Done(); allEcomPages = h.fetchModuleJSON("geo-lab", "/api/v1/ecom/pages") }()
	go func() { defer wg.Done(); allLeads = h.fetchModuleJSON("leads-bridge", "/api/v1/leads") }()
	go func() { defer wg.Done(); geoEngines = h.fetchModuleJSON("geo-lab", "/api/v1/engines"+brandQ) }()

	if brandID == "" {
		for _, bid := range activeBrandOrder {
			wg.Add(1)
			go func(b string) {
				defer wg.Done()
				res := h.fetchModuleJSON("pulse-analytics", "/api/v1/ecom/summary?brand_id="+url.QueryEscape(b))
				beMu.Lock()
				brandEcom[b] = res
				beMu.Unlock()
			}(bid)
		}
	}
	wg.Wait()
	if brandID != "" && ecomSum != nil {
		brandEcom[brandID] = ecomSum
	}

	// Enrich brand_comparison with live e-commerce summary per brand
	for bid, ba := range brandMap {
		if es := brandEcom[bid]; es != nil {
			et := mapMap(es, "totals")
			ba.EcomUV = int(mapFloat(et, "total_uv"))
			ba.EcomOrders = int(mapFloat(et, "total_orders"))
			ba.EcomGMVRMB = mapFloat(et, "total_gmv_rmb")
		}
	}

	// 1) GEO by AI engine (filtered to active brand) + per-brand citation counts
	type geoEngAgg struct {
		Engine  string  `json:"engine"`
		Label   string  `json:"label"`
		Samples int     `json:"samples"`
		Cited   int     `json:"cited"`
		SomPct  float64 `json:"som_pct"`
	}
	geoEngMap := make(map[string]*geoEngAgg)
	brandCitSamples := make(map[string]int)
	brandCitCited := make(map[string]int)
	for _, item := range mapSlice(allCitations, "samples") {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		b := strings.TrimSpace(fmt.Sprint(m["brand_id"]))
		cited, _ := m["cited"].(bool)
		if b != "" && b != "<nil>" {
			brandCitSamples[b]++
			if cited {
				brandCitCited[b]++
			}
		}
		if brandID != "" && b != brandID {
			continue
		}
		eng := strings.TrimSpace(fmt.Sprint(m["engine"]))
		if eng == "" || eng == "<nil>" {
			eng = "Other AI"
		}
		if chanID != "" && !strings.Contains(strings.ToLower(eng), chanID) {
			continue
		}
		slot, ok := geoEngMap[eng]
		if !ok {
			lbl := platformLabelCN(strings.ToLower(eng))
			if lbl == strings.ToLower(eng) {
				lbl = strings.ReplaceAll(eng, " (Live)", "")
			}
			slot = &geoEngAgg{Engine: eng, Label: lbl}
			geoEngMap[eng] = slot
		}
		slot.Samples++
		if cited {
			slot.Cited++
		}
	}
	geoByEngine := make([]*geoEngAgg, 0, len(geoEngMap))
	for _, g := range geoEngMap {
		if g.Samples > 0 {
			g.SomPct = float64(int(float64(g.Cited)*1000.0/float64(g.Samples)+0.5)) / 10.0
		}
		geoByEngine = append(geoByEngine, g)
	}
	sort.Slice(geoByEngine, func(i, j int) bool {
		if geoByEngine[i].Samples == geoByEngine[j].Samples {
			return geoByEngine[i].Engine < geoByEngine[j].Engine
		}
		return geoByEngine[i].Samples > geoByEngine[j].Samples
	})
	for bid, ba := range brandMap {
		if brandCitSamples[bid] > 0 {
			ba.GEOSamples = brandCitSamples[bid]
			ba.GEOCited = brandCitCited[bid]
		}
		if ba.GEOSamples > 0 {
			ba.GEOSomPct = float64(int(float64(ba.GEOCited)*1000.0/float64(ba.GEOSamples)+0.5)) / 10.0
		}
	}

	// 2) E-Com product pages SEO vs GEO by platform + per-brand ecom page health
	type ecomScoreAgg struct {
		Platform string  `json:"platform"`
		Label    string  `json:"label"`
		Tier     string  `json:"tier"`
		Pages    int     `json:"pages"`
		AvgSEO   float64 `json:"avg_seo"`
		AvgGEO   float64 `json:"avg_geo"`
		sumSEO   float64
		sumGEO   float64
	}
	ecScoreMap := make(map[string]*ecomScoreAgg)
	bPageCnt := make(map[string]int)
	bPageSEO := make(map[string]float64)
	bPageGEO := make(map[string]float64)
	for _, item := range mapSlice(allEcomPages, "pages") {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		b := strings.TrimSpace(fmt.Sprint(m["brand_id"]))
		seo := mapFloat(m, "seo_score")
		geo := mapFloat(m, "geo_score")
		if b != "" && b != "<nil>" {
			bPageCnt[b]++
			bPageSEO[b] += seo
			bPageGEO[b] += geo
		}
		if brandID != "" && b != brandID {
			continue
		}
		plat := strings.ToLower(strings.TrimSpace(fmt.Sprint(m["platform"])))
		if chanID != "" && plat != chanID {
			continue
		}
		lbl := strings.TrimSpace(fmt.Sprint(m["platform_name"]))
		if lbl == "" || lbl == "<nil>" {
			lbl = platformLabelCN(plat)
		}
		tier := strings.TrimSpace(fmt.Sprint(m["tier"]))
		if tier == "<nil>" {
			tier = ""
		}
		slot, ok := ecScoreMap[plat]
		if !ok {
			slot = &ecomScoreAgg{Platform: plat, Label: lbl, Tier: tier}
			ecScoreMap[plat] = slot
		}
		slot.Pages++
		slot.sumSEO += seo
		slot.sumGEO += geo
	}
	ecomSEOByPlat := make([]*ecomScoreAgg, 0, len(ecScoreMap))
	for _, s := range ecScoreMap {
		if s.Pages > 0 {
			s.AvgSEO = float64(int(s.sumSEO*10.0/float64(s.Pages)+0.5)) / 10.0
			s.AvgGEO = float64(int(s.sumGEO*10.0/float64(s.Pages)+0.5)) / 10.0
		}
		ecomSEOByPlat = append(ecomSEOByPlat, s)
	}
	sort.Slice(ecomSEOByPlat, func(i, j int) bool {
		if ecomSEOByPlat[i].AvgGEO == ecomSEOByPlat[j].AvgGEO {
			return ecomSEOByPlat[i].Pages > ecomSEOByPlat[j].Pages
		}
		return ecomSEOByPlat[i].AvgGEO > ecomSEOByPlat[j].AvgGEO
	})
	for bid, ba := range brandMap {
		if c := bPageCnt[bid]; c > 0 {
			ba.EcomPagesCount = c
			ba.EcomAvgSEO = float64(int(bPageSEO[bid]*10.0/float64(c)+0.5)) / 10.0
			ba.EcomAvgGEO = float64(int(bPageGEO[bid]*10.0/float64(c)+0.5)) / 10.0
		}
	}

	// 3) E-Com GMV / UV / Orders by platform (from pulse-analytics)
	ecomByPlat := make([]map[string]interface{}, 0)
	for _, item := range mapSlice(ecomSum, "by_platform") {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		plat := strings.ToLower(strings.TrimSpace(fmt.Sprint(m["platform"])))
		if chanID != "" && plat != chanID {
			continue
		}
		lbl := strings.TrimSpace(fmt.Sprint(m["name"]))
		if lbl == "" || lbl == "<nil>" {
			lbl = platformLabelCN(plat)
		}
		tier := strings.TrimSpace(fmt.Sprint(m["tier"]))
		if tier == "<nil>" {
			tier = ""
		}
		ecomByPlat = append(ecomByPlat, map[string]interface{}{
			"platform": plat,
			"label":    lbl,
			"tier":     tier,
			"uv":       int(mapFloat(m, "uv")),
			"orders":   int(mapFloat(m, "orders")),
			"gmv_rmb":  mapFloat(m, "gmv_rmb"),
		})
	}

	// 4) Social engagement by platform (from pulse-analytics)
	socialByPlat := make([]map[string]interface{}, 0)
	for _, item := range mapSlice(engData, "by_platform") {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		plat := strings.ToLower(strings.TrimSpace(fmt.Sprint(m["platform"])))
		if chanID != "" && plat != chanID {
			continue
		}
		socialByPlat = append(socialByPlat, map[string]interface{}{
			"platform": plat,
			"label":    platformLabelCN(plat),
			"views":    int(mapFloat(m, "views")),
			"likes":    int(mapFloat(m, "likes")),
			"comments": int(mapFloat(m, "comments")),
			"shares":   int(mapFloat(m, "shares")),
		})
	}

	// 5) Leads breakdown across 4 dimensions + enrich brand_comparison leads if SQLite has fuller count
	intentCnt := map[string]int{"HOT": 0, "WARM": 0, "COLD": 0}
	compCnt := map[string]int{"pv": 0, "csrc": 0, "normal": 0}
	stageCnt := map[string]int{"won": 0, "pv_reported": 0, "open": 0}
	leadChanCnt := make(map[string]int)
	bLeadTot := make(map[string]int)
	bLeadHot := make(map[string]int)
	bLeadRev := make(map[string]float64)

	for _, item := range mapSlice(allLeads, "leads") {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		b := strings.TrimSpace(fmt.Sprint(m["brand_id"]))
		tier := strings.ToUpper(strings.TrimSpace(fmt.Sprint(m["intent_tier"])))
		st := strings.ToLower(strings.TrimSpace(fmt.Sprint(m["stage"])))
		amt := mapFloat(m, "deal_amount_rmb")
		if b != "" && b != "<nil>" {
			bLeadTot[b]++
			if tier == "HOT" {
				bLeadHot[b]++
			}
			if st == "won" {
				bLeadRev[b] += amt
			}
		}
		if brandID != "" && b != brandID {
			continue
		}
		sp := strings.ToLower(strings.TrimSpace(fmt.Sprint(m["source_platform"])))
		if chanID != "" && sp != chanID {
			continue
		}
		if _, ok := intentCnt[tier]; ok {
			intentCnt[tier]++
		} else {
			intentCnt["COLD"]++
		}
		isPV, _ := m["is_pv_alert"].(bool)
		isFin, _ := m["is_fin_compliance_alert"].(bool)
		if isPV {
			compCnt["pv"]++
		} else if isFin {
			compCnt["csrc"]++
		} else {
			compCnt["normal"]++
		}
		if st == "won" {
			stageCnt["won"]++
		} else if st == "pv_reported" {
			stageCnt["pv_reported"]++
		} else {
			stageCnt["open"]++
		}
		if sp == "" || sp == "<nil>" {
			sp = "web_form"
		}
		leadChanCnt[sp]++
	}
	for bid, ba := range brandMap {
		if bLeadTot[bid] > ba.Leads {
			ba.Leads = bLeadTot[bid]
		}
		if bLeadHot[bid] > ba.HotLeads {
			ba.HotLeads = bLeadHot[bid]
		}
		if bLeadRev[bid] > ba.RevenueRMB {
			ba.RevenueRMB = bLeadRev[bid]
		}
	}

	// Build sorted available_channels
	type chanOpt struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		Count int    `json:"count"`
	}
	chanList := make([]chanOpt, 0, len(availChannels))
	for k, c := range availChannels {
		chanList = append(chanList, chanOpt{ID: k, Label: platformLabelCN(k), Count: c})
	}
	sort.Slice(chanList, func(i, j int) bool {
		if chanList[i].Count == chanList[j].Count {
			return chanList[i].ID < chanList[j].ID
		}
		return chanList[i].Count > chanList[j].Count
	})

	// Build leads_by_channel top slices
	leadChanItems := make([]map[string]interface{}, 0, len(leadChanCnt))
	leadPalette := []string{"#0866FF", "#059669", "#D97706", "#6D28D9", "#DC2626", "#0284C7", "#64748B"}
	type lckv struct {
		k string
		v int
	}
	lcs := make([]lckv, 0, len(leadChanCnt))
	for k, v := range leadChanCnt {
		lcs = append(lcs, lckv{k, v})
	}
	sort.Slice(lcs, func(i, j int) bool { return lcs[i].v > lcs[j].v })
	otherLeadCnt := 0
	for i, it := range lcs {
		if i < 5 {
			leadChanItems = append(leadChanItems, map[string]interface{}{
				"label": platformLabelCN(it.k), "value": it.v, "color": leadPalette[i%len(leadPalette)],
			})
		} else {
			otherLeadCnt += it.v
		}
	}
	if otherLeadCnt > 0 {
		leadChanItems = append(leadChanItems, map[string]interface{}{
			"label": "其他渠道", "value": otherLeadCnt, "color": "#64748B",
		})
	}

	// Build brand_comparison ordered array
	brandComparison := make([]*brandAgg, 0, len(activeBrandOrder))
	for _, bid := range activeBrandOrder {
		brandComparison = append(brandComparison, brandMap[bid])
	}

	// Funnels (Omni 6-stage & E-Com 4-stage)
	ecFn := mapMap(ecomSum, "funnel")
	ecTot := mapMap(ecomSum, "totals")
	ecomUV := int(mapFloat(ecFn, "product_view"))
	ecomATC := int(mapFloat(ecFn, "add_to_cart"))
	ecomChk := int(mapFloat(ecFn, "begin_checkout"))
	ecomPur := int(mapFloat(ecFn, "purchase"))
	ecomGMV := mapFloat(ecTot, "total_gmv_rmb")
	if chanID != "" {
		ecomUV, ecomATC, ecomChk, ecomPur, ecomGMV = 0, 0, 0, 0, 0
		for _, ep := range ecomByPlat {
			ecomUV += int(mapFloat(ep, "uv"))
			ecomPur += int(mapFloat(ep, "orders"))
			ecomGMV += mapFloat(ep, "gmv_rmb")
		}
		ecomATC = ecomPur
		ecomChk = ecomPur
	}

	leadsTotalLive := intentCnt["HOT"] + intentCnt["WARM"] + intentCnt["COLD"]
	hotTotalLive := intentCnt["HOT"]
	wonTotalLive := stageCnt["won"]
	if totLeads > leadsTotalLive {
		leadsTotalLive = totLeads
	}
	if totHotLeads > hotTotalLive {
		hotTotalLive = totHotLeads
	}
	if totConversions > wonTotalLive {
		wonTotalLive = totConversions
	}

	omniFunnel := []map[string]interface{}{
		{"label": "社媒曝光触达", "value": totViews, "color": "#0866FF"},
		{"label": "社媒互动(赞+评)", "value": totLikes + totComments, "color": "#0284C7"},
		{"label": "独立站/商详访客", "value": totVisits + ecomUV, "color": "#0891B2"},
		{"label": "全渠道线索捕获", "value": leadsTotalLive, "color": "#6D28D9"},
		{"label": "高意向 HOT 商机", "value": hotTotalLive, "color": "#D97706"},
		{"label": "成交单量(线索+电商)", "value": wonTotalLive + ecomPur, "color": "#059669", "rate_base_idx": 2, "rate_prefix": "访客 "},
	}
	ecomFunnel := []map[string]interface{}{
		{"label": "商详访客 UV", "value": ecomUV, "color": "#0866FF"},
		{"label": "加入购物车", "value": ecomATC, "color": "#0284C7"},
		{"label": "发起结账", "value": ecomChk, "color": "#D97706"},
		{"label": "支付成交订单", "value": ecomPur, "color": "#059669"},
	}

	return map[string]interface{}{
		"days":               days,
		"brand_id":           brandID,
		"channel":            chanID,
		"generated_at":       now.Format(time.RFC3339),
		"available_channels": chanList,
		"kpis": map[string]interface{}{
			"visits":            totVisits,
			"platform_views":    totViews,
			"platform_likes":    totLikes,
			"platform_comments": totComments,
			"ai_crawls":         totAICrawls,
			"geo_samples":       totGEOSamples,
			"geo_cited":         totGEOCited,
			"leads":             leadsTotalLive,
			"hot_leads":         hotTotalLive,
			"conversions":       wonTotalLive,
			"revenue_rmb":       totRevenue,
			"ecom_uv":           ecomUV,
			"ecom_orders":       ecomPur,
			"ecom_gmv_rmb":      ecomGMV,
		},
		"series":           buckets,
		"brand_comparison": brandComparison,
		"funnels": map[string]interface{}{
			"omni":         omniFunnel,
			"ecom":         ecomFunnel,
			"ecom_gmv_rmb": ecomGMV,
		},
		"breakdowns": map[string]interface{}{
			"geo_by_engine":            geoByEngine,
			"geo_engine_catalog":       mapSlice(geoEngines, "search_engines"),
			"ecom_seo_geo_by_platform": ecomSEOByPlat,
			"ecom_by_platform":         ecomByPlat,
			"social_by_platform":       socialByPlat,
			"leads_by_intent": []map[string]interface{}{
				{"label": "高意向 HOT", "value": intentCnt["HOT"], "color": "#DC2626"},
				{"label": "中意向 WARM", "value": intentCnt["WARM"], "color": "#D97706"},
				{"label": "待培育 COLD", "value": intentCnt["COLD"], "color": "#64748B"},
			},
			"leads_by_compliance": []map[string]interface{}{
				{"label": "药物警戒 PV", "value": compCnt["pv"], "color": "#DC2626"},
				{"label": "证券合规 CSRC", "value": compCnt["csrc"], "color": "#7C3AED"},
				{"label": "常规商业线索", "value": compCnt["normal"], "color": "#059669"},
			},
			"leads_by_stage": []map[string]interface{}{
				{"label": "已成单入账", "value": stageCnt["won"], "color": "#059669"},
				{"label": "PV 已闭环上报", "value": stageCnt["pv_reported"], "color": "#7C3AED"},
				{"label": "跟进中 / 待联系", "value": stageCnt["open"], "color": "#0866FF"},
			},
			"leads_by_channel": leadChanItems,
		},
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
