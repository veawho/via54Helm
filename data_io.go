package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// RecentEvents returns newest-first attribution events filtered by optional brand_id and event type.
func (h *HubServer) RecentEvents(limit int, brandFilter, typeFilter string) map[string]interface{} {
	if limit <= 0 || limit > 300 {
		limit = 60
	}
	bFilter := strings.TrimSpace(brandFilter)
	if bFilter == "all" {
		bFilter = ""
	}
	tFilter := strings.ToLower(strings.TrimSpace(typeFilter))
	if tFilter == "all" {
		tFilter = ""
	}

	h.mu.RLock()
	eventsCopy := make([]AttributionEvent, len(h.events))
	copy(eventsCopy, h.events)
	h.mu.RUnlock()

	cidBrand := make(map[string]string)
	for _, ev := range eventsCopy {
		if b := inferBrandID(ev); b != "" && ev.Canonical.ContentID != "" {
			cidBrand[ev.Canonical.ContentID] = b
		}
	}

	displayMap := h.brands.DisplayMap()
	items := make([]map[string]interface{}, 0, limit)
	typeCounts := make(map[string]int)

	for i := len(eventsCopy) - 1; i >= 0; i-- {
		ev := eventsCopy[i]
		evBrand := inferBrandID(ev)
		if evBrand == "" && ev.Canonical.ContentID != "" {
			evBrand = cidBrand[ev.Canonical.ContentID]
		}
		if bFilter != "" && evBrand != bFilter {
			continue
		}
		typeCounts[ev.Type]++
		if tFilter != "" && strings.ToLower(ev.Type) != tFilter {
			continue
		}
		if len(items) >= limit {
			continue
		}
		bLabel := displayMap[evBrand]
		if bLabel == "" {
			bLabel = evBrand
		}
		items = append(items, map[string]interface{}{
			"event_id":    ev.ID,
			"time":        ev.Time,
			"source":      ev.Source,
			"type":        ev.Type,
			"brand_id":    evBrand,
			"brand_label": bLabel,
			"channel":     inferEventChannel(ev),
			"content_id":  ev.Canonical.ContentID,
			"summary":     summarizeEventCN(ev),
			"data":        ev.Data,
		})
	}
	return map[string]interface{}{
		"count":       len(items),
		"total_store": len(eventsCopy),
		"brand_id":    bFilter,
		"type_counts": typeCounts,
		"events":      items,
	}
}

func summarizeEventCN(ev AttributionEvent) string {
	d := ev.Data
	str := func(k string) string {
		if v, ok := d[k]; ok && v != nil {
			s := strings.TrimSpace(fmt.Sprint(v))
			if s != "<nil>" {
				return s
			}
		}
		return ""
	}
	switch ev.Type {
	case "visit.attributed":
		return fmt.Sprintf("真人访问 %s · %s", nonEmpty(str("path"), "/"), nonEmpty(str("country"), str("channel")))
	case "aibot.crawled":
		return fmt.Sprintf("AI 爬虫 %s 抓取 %s", nonEmpty(str("bot"), "AI-Bot"), nonEmpty(str("path"), "/"))
	case "engagement.synced":
		return fmt.Sprintf("%s 互动同步：曝光 %v · 点赞 %v · 评论 %v", nonEmpty(str("platform"), "社媒"), asInt(d["views"]), asInt(d["likes"]), asInt(d["comments_count"]))
	case "geo.citation_sampled":
		cited, _ := d["cited"].(bool)
		tag := "未引用"
		if cited {
			tag = "已引用"
		}
		return fmt.Sprintf("AI 抽检 %s (%s)：%s", nonEmpty(str("engine"), "LLM"), tag, truncateRunes(nonEmpty(str("query"), str("brand")), 36))
	case "lead.captured":
		return fmt.Sprintf("捕获线索 [%s] %s · %s", nonEmpty(str("intent_tier"), "WARM"), nonEmpty(str("name"), str("contact")), truncateRunes(str("message"), 34))
	case "deal.converted":
		return fmt.Sprintf("归因成交 ¥%.0f · %s", toFloat64(d["amount_rmb"]), nonEmpty(str("platform"), str("source")))
	case "post.published", "site.published":
		return fmt.Sprintf("发布成功 → %s · %s", nonEmpty(str("platform"), str("site_id")), truncateRunes(str("title"), 34))
	case "content.ready":
		return fmt.Sprintf("母本更新：%s", truncateRunes(str("title"), 42))
	default:
		return fmt.Sprintf("%s (%s)", ev.Type, ev.Source)
	}
}

func nonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return "-"
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}

// CSVTemplate returns a UTF-8 BOM CSV template for one-click bulk import.
func CSVTemplate(target string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "leads":
		return "via54-template-leads.csv", "\xEF\xBB\xBFbrand_id,name,company,contact,source_platform,message,intent_tier,deal_amount_rmb\r\nacme_health_cn,张明,示例连锁渠道,13800001234,xiaohongshu,咨询产品集采与渠道合作政策,HOT,28000\r\n"
	case "ecom_snapshots":
		return "via54-template-ecom.csv", "\xEF\xBB\xBFbrand_id,platform,store_name,product_title,uv,add_to_cart,orders,gmv_rmb\r\nacme_health_cn,shopify,Acme Official Store,Acme Demo SKU 40mg,1240,260,156,21060\r\n"
	case "social_posts":
		return "via54-template-social.csv", "\xEF\xBB\xBFbrand_id,platform,title,post_url,views,likes,comments_count,shares\r\nacme_health_cn,xiaohongshu,30天实测内容种草复盘清单,https://www.xiaohongshu.com/explore/demo1,48200,1920,184,310\r\n"
	case "brands":
		return "via54-template-brands.csv", "\xEF\xBB\xBFbrand_id,name,region,category,industry_focus,compliance_pack,official_domain,aliases,competitors,default_price_rmb,default_budget_rmb\r\ncoffee_lab_cn,咖啡实验室 国内,cn,新消费,promotion,general,https://coffee.example.com,咖啡实验室|coffeelab,三顿半|永璞,129,80000\r\n"
	default:
		return "via54-template-leads.csv", "\xEF\xBB\xBFbrand_id,name,company,contact,source_platform,message,intent_tier,deal_amount_rmb\r\n"
	}
}

func parseRowsFromCSVOrJSON(format, rawData string) ([]map[string]interface{}, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(rawData), "\xEF\xBB\xBF")
	if clean == "" {
		return nil, fmt.Errorf("导入内容为空")
	}
	fmtLow := strings.ToLower(strings.TrimSpace(format))
	if fmtLow == "json" || (fmtLow == "" && (strings.HasPrefix(clean, "[") || strings.HasPrefix(clean, "{"))) {
		if strings.HasPrefix(clean, "[") {
			var arr []map[string]interface{}
			if err := json.Unmarshal([]byte(clean), &arr); err != nil {
				return nil, fmt.Errorf("JSON 数组解析失败: %w", err)
			}
			return arr, nil
		}
		var obj map[string]interface{}
		if err := json.Unmarshal([]byte(clean), &obj); err != nil {
			return nil, fmt.Errorf("JSON 对象解析失败: %w", err)
		}
		for _, k := range []string{"rows", "items", "data", "records", "brands", "leads"} {
			if sub, ok := obj[k].([]interface{}); ok {
				out := make([]map[string]interface{}, 0, len(sub))
				for _, x := range sub {
					if m, ok := x.(map[string]interface{}); ok {
						out = append(out, m)
					}
				}
				return out, nil
			}
		}
		return []map[string]interface{}{obj}, nil
	}

	r := csv.NewReader(strings.NewReader(clean))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	recs, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("CSV 解析失败: %w", err)
	}
	if len(recs) < 2 {
		return nil, fmt.Errorf("CSV 至少需要 1 行表头和 1 行数据")
	}
	headers := make([]string, len(recs[0]))
	for i, h := range recs[0] {
		headers[i] = strings.TrimSpace(strings.TrimPrefix(h, "\xEF\xBB\xBF"))
	}
	out := make([]map[string]interface{}, 0, len(recs)-1)
	for _, row := range recs[1:] {
		m := make(map[string]interface{})
		nonEmptyCells := 0
		for i, col := range headers {
			if col == "" {
				continue
			}
			val := ""
			if i < len(row) {
				val = strings.TrimSpace(row[i])
			}
			if val != "" {
				nonEmptyCells++
			}
			m[col] = val
		}
		if nonEmptyCells > 0 {
			out = append(out, m)
		}
	}
	return out, nil
}

func (h *HubServer) postModuleJSON(modID, path string, payload map[string]interface{}) (int, map[string]interface{}, error) {
	h.mu.RLock()
	mod, ok := h.modules[modID]
	h.mu.RUnlock()
	if !ok || !mod.Enabled {
		return 0, nil, fmt.Errorf("模块 %s 未注册或已停用", modID)
	}
	b, _ := json.Marshal(payload)
	target := strings.TrimRight(mod.BaseURL, "/") + "/" + strings.TrimLeft(path, "/")
	resp, err := moduleFetchClient.Post(target, "application/json", bytes.NewReader(b))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out map[string]interface{}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, out, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return resp.StatusCode, out, nil
}

func rowStr(m map[string]interface{}, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			s := strings.TrimSpace(fmt.Sprint(v))
			if s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func rowFloat(m map[string]interface{}, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if f := toFloat64(v); f != 0 {
				return f
			}
			if s, ok := v.(string); ok {
				if p, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
					return p
				}
			}
		}
	}
	return 0
}

func rowInt(m map[string]interface{}, keys ...string) int {
	return int(rowFloat(m, keys...))
}

// HandleBulkImport ingests CSV or JSON records into brands, leads, ecom_snapshots, or social_posts.
func (h *HubServer) HandleBulkImport(target, format, rawData, defaultBrand, actor, role string) map[string]interface{} {
	rows, err := parseRowsFromCSVOrJSON(format, rawData)
	if err != nil {
		return map[string]interface{}{"ok": false, "error": err.Error()}
	}
	if len(rows) > 500 {
		return map[string]interface{}{"ok": false, "error": "单次批量导入上限为 500 行，请分批导入"}
	}
	tgt := strings.ToLower(strings.TrimSpace(target))
	imported := 0
	skipped := 0
	errs := make([]string, 0)

	for idx, row := range rows {
		bid := rowStr(row, "brand_id")
		if bid == "" && defaultBrand != "" && defaultBrand != "all" {
			bid = defaultBrand
		}
		switch tgt {
		case "brands":
			splitPipes := func(s string) []string {
				if s == "" {
					return nil
				}
				sep := "|"
				if !strings.Contains(s, "|") && strings.Contains(s, ",") {
					sep = ","
				}
				parts := strings.Split(s, sep)
				out := make([]string, 0, len(parts))
				for _, p := range parts {
					if t := strings.TrimSpace(p); t != "" {
						out = append(out, t)
					}
				}
				return out
			}
			bp := BrandProfile{
				BrandID:          bid,
				Name:             rowStr(row, "name", "brand_name"),
				Region:           nonEmpty(rowStr(row, "region"), "cn"),
				Category:         rowStr(row, "category"),
				IndustryFocus:    nonEmpty(rowStr(row, "industry_focus"), "promotion"),
				CompliancePack:   nonEmpty(rowStr(row, "compliance_pack"), "general"),
				OfficialDomain:   rowStr(row, "official_domain"),
				Aliases:          splitPipes(rowStr(row, "aliases")),
				Competitors:      splitPipes(rowStr(row, "competitors")),
				DefaultPriceRMB:  rowFloat(row, "default_price_rmb"),
				DefaultBudgetRMB: rowFloat(row, "default_budget_rmb"),
			}
			if _, err := h.brands.Upsert(bp); err != nil {
				skipped++
				errs = append(errs, fmt.Sprintf("第 %d 行: %v", idx+1, err))
			} else {
				imported++
			}
		case "leads":
			cName := nonEmpty(rowStr(row, "contact_name", "name"), "批量导入线索")
			payload := map[string]interface{}{
				"brand_id":        bid,
				"contact_name":    cName,
				"name":            cName,
				"company":         rowStr(row, "company"),
				"contact":         rowStr(row, "contact", "phone", "email"),
				"source_platform": nonEmpty(rowStr(row, "source_platform", "platform"), "csv_import"),
				"message":         nonEmpty(rowStr(row, "message", "note"), "批量导入线索记录"),
				"intent_tier":     rowStr(row, "intent_tier"),
				"deal_amount_rmb": rowFloat(row, "deal_amount_rmb", "amount_rmb"),
			}
			if _, _, err := h.postModuleJSON("leads-bridge", "/api/v1/leads", payload); err != nil {
				skipped++
				errs = append(errs, fmt.Sprintf("第 %d 行: %v", idx+1, err))
			} else {
				imported++
			}
		case "ecom_snapshots":
			payload := map[string]interface{}{
				"brand_id":      bid,
				"platform":      nonEmpty(rowStr(row, "platform"), "shopify"),
				"store_name":    nonEmpty(rowStr(row, "store_name"), "默认店铺"),
				"product_title": nonEmpty(rowStr(row, "product_title", "title"), "批量导入商品"),
				"uv":            rowInt(row, "uv", "visitors"),
				"add_to_cart":   rowInt(row, "add_to_cart", "cart"),
				"orders":        rowInt(row, "orders"),
				"gmv_rmb":       rowFloat(row, "gmv_rmb", "gmv"),
				"source":        "hub_csv_import",
			}
			if _, _, err := h.postModuleJSON("pulse-analytics", "/api/v1/ecom/snapshots", payload); err != nil {
				skipped++
				errs = append(errs, fmt.Sprintf("第 %d 行: %v", idx+1, err))
			} else {
				imported++
			}
		case "social_posts":
			payload := map[string]interface{}{
				"brand_id":       bid,
				"platform":       nonEmpty(rowStr(row, "platform"), "xiaohongshu"),
				"title":          nonEmpty(rowStr(row, "title"), "批量导入社媒作品"),
				"post_url":       rowStr(row, "post_url", "url"),
				"views":          rowInt(row, "views"),
				"likes":          rowInt(row, "likes"),
				"comments_count": rowInt(row, "comments_count", "comments"),
				"shares":         rowInt(row, "shares"),
				"source":         "hub_csv_import",
			}
			if _, _, err := h.postModuleJSON("pulse-analytics", "/api/v1/engagement/sync", payload); err != nil {
				skipped++
				errs = append(errs, fmt.Sprintf("第 %d 行: %v", idx+1, err))
			} else {
				imported++
			}
		default:
			return map[string]interface{}{"ok": false, "error": "不支持的导入目标（可选：leads / ecom_snapshots / social_posts / brands）"}
		}
	}

	h.AppendAuditLog(actor, role, "io.bulk_import", tgt, fmt.Sprintf("total=%d imported=%d skipped=%d", len(rows), imported, skipped), nil)
	return map[string]interface{}{
		"ok":       imported > 0 || len(errs) == 0,
		"target":   tgt,
		"total":    len(rows),
		"imported": imported,
		"skipped":  skipped,
		"errors":   errs,
	}
}

// BuildFullExportBundle builds a clean, self-contained JSON data package for the active brand/window.
func (h *HubServer) BuildFullExportBundle(days int, brandID string) map[string]interface{} {
	if days <= 0 {
		days = 30
	}
	ov := h.EnrichOverviewWithLiveModules(h.ComputeOverview(days, brandID), brandID)
	md := h.BuildMultiDimAnalytics(days, brandID, "")
	recent := h.RecentEvents(120, brandID, "")
	return map[string]interface{}{
		"schema":        "via54-omnihub-export/v3.0",
		"exported_at":   time.Now().UTC().Format(time.RFC3339),
		"brand_id":      nonEmpty(brandID, "all"),
		"days":          days,
		"brands":        h.brands.List(),
		"overview":      ov,
		"multidim":      md,
		"recent_events": recent,
		"scheduler":     h.scheduler.List(),
	}
}

// BuildOpenAPISpec returns a machine-readable OpenAPI 3.1.0 specification for external integrations & AI Agents.
func (h *HubServer) BuildOpenAPISpec(baseURL string) map[string]interface{} {
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8100"
	}
	ep := func(method, summary, tag string) map[string]interface{} {
		return map[string]interface{}{
			strings.ToLower(method): map[string]interface{}{
				"summary": summary,
				"tags":    []string{tag},
				"responses": map[string]interface{}{
					"200": map[string]interface{}{"description": "OK"},
				},
			},
		}
	}
	return map[string]interface{}{
		"openapi": "3.1.0",
		"info": map[string]interface{}{
			"title":       "via54Helm API",
			"version":     "3.0.0",
			"description": "可拆解、可组合的全域内容增长、全电商监测、SEO/GEO、归因精算与独立 MCG 算法引擎统一网关 API。",
		},
		"servers": []map[string]string{{"url": baseURL}},
		"paths": map[string]interface{}{
			"/health":                   ep("GET", "Hub 网关与核心状态自检", "System"),
			"/api/v1/overview":          ep("GET", "全域经营总览 KPI、环比、趋势与内容归因账单", "Analytics"),
			"/api/v1/analytics/multidim": ep("GET", "多维交互图表与跨品牌/渠道/AI 引擎对比", "Analytics"),
			"/api/v1/brands":            map[string]interface{}{"get": ep("GET", "查询所有品牌空间注册表", "Brands")["get"], "post": ep("POST", "新建或更新品牌空间", "Brands")["post"]},
			"/api/v1/events/recent":     ep("GET", "按品牌/事件类型拉取实时归因事件流历史", "Realtime"),
			"/api/v1/events/stream":     ep("GET", "SSE 实时归因事件推送流", "Realtime"),
			"/api/v1/events":            ep("POST", "向 Hub WAL 总线写入标准归因事件", "Realtime"),
			"/api/v1/llm/config":        map[string]interface{}{"get": ep("GET", "读取统一大模型网关脱敏配置", "AI Gateway")["get"], "put": ep("PUT", "更新统一大模型接入配置 (BYOK)", "AI Gateway")["put"]},
			"/api/v1/llm/test":          ep("POST", "探测已配置大模型连通性与延迟", "AI Gateway"),
			"/api/v1/llm/complete":      ep("POST", "供内部模块调用的统一大模型代理接口", "AI Gateway"),
			"/api/v1/io/import":         ep("POST", "CSV/JSON 批量导入线索/电商/社媒/品牌数据", "Data I/O"),
			"/api/v1/io/export":         ep("GET", "一键导出完整品牌/全域结构化 JSON 数据包", "Data I/O"),
			"/api/v1/io/template":       ep("GET", "下载标准 CSV 批量导入模板", "Data I/O"),
			"/api/v1/reports/executive": ep("GET", "生成董事会级可视化 HTML/PDF 或 Markdown 复盘周报", "Reports"),
			"/api/v1/ops/scheduler":     ep("GET", "查询后台自动化调度任务列表", "Ops"),
			"/api/v1/ops/audit":         ep("GET", "查询操作审计日志 (Audit Trail)", "Ops"),
			"/api/v1/ops/backup/download": ep("GET", "下载全库 .tar.gz 快照（自动剔除密钥文件）", "Ops"),
			"/api/v1/modules":           ep("GET", "查询已挂载微服务模块与健康状态", "Modules"),
			"/mcp":                      ep("POST", "Streamable HTTP MCP 统一工具聚合网关", "AI Agent"),
		},
	}
}
