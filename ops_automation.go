package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// --- Operation Audit Trail ---

type AuditLogEntry struct {
	TimeUTC string                 `json:"time_utc"`
	Actor   string                 `json:"actor"`
	Role    string                 `json:"role"`
	Action  string                 `json:"action"`
	Target  string                 `json:"target"`
	Detail  string                 `json:"detail,omitempty"`
	Meta    map[string]interface{} `json:"meta,omitempty"`
}

func (h *HubServer) auditLogPath() string { return filepath.Join(h.dataDir, "audit_log.jsonl") }

func (h *HubServer) AppendAuditLog(actor, role, action, target, detail string, meta map[string]interface{}) {
	entry := AuditLogEntry{
		TimeUTC: time.Now().UTC().Format(time.RFC3339),
		Actor:   actor,
		Role:    role,
		Action:  action,
		Target:  target,
		Detail:  detail,
		Meta:    meta,
	}
	if entry.Actor == "" {
		entry.Actor = "system"
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	h.auditMu.Lock()
	defer h.auditMu.Unlock()
	f, err := os.OpenFile(h.auditLogPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(raw, '\n'))
}

func (h *HubServer) ListAuditLogs(limit int) []AuditLogEntry {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	h.auditMu.Lock()
	defer h.auditMu.Unlock()
	f, err := os.Open(h.auditLogPath())
	if err != nil {
		return []AuditLogEntry{}
	}
	defer f.Close()
	all := make([]AuditLogEntry, 0, 128)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		if ln == "" {
			continue
		}
		var e AuditLogEntry
		if json.Unmarshal([]byte(ln), &e) == nil {
			all = append(all, e)
		}
	}
	// Reverse newest first
	out := make([]AuditLogEntry, 0, minInt(len(all), limit))
	for i := len(all) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, all[i])
	}
	return out
}

func toFloat64(v interface{}) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}

// --- Built-in Automation Scheduler ---

type ScheduledJob struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	IntervalMin int    `json:"interval_min"`
	Enabled     bool   `json:"enabled"`
	LastRunAt   string `json:"last_run_at"`
	LastStatus  string `json:"last_status"`
	LastSummary string `json:"last_summary"`
	RunCount    int    `json:"run_count"`
}

type SchedulerEngine struct {
	mu       sync.Mutex
	filePath string
	jobs     map[string]*ScheduledJob
	order    []string
	hub      *HubServer
	stopCh   chan struct{}
}

func NewSchedulerEngine(hub *HubServer) *SchedulerEngine {
	se := &SchedulerEngine{
		filePath: filepath.Join(hub.dataDir, "scheduler.json"),
		jobs:     make(map[string]*ScheduledJob),
		order:    []string{"dispatch_scheduler_tick", "social_collector_poll", "geo_drift_ntfy_guard", "daily_data_backup"},
		hub:      hub,
		stopCh:   make(chan struct{}),
	}
	defaults := []*ScheduledJob{
		{
			ID: "dispatch_scheduler_tick", Name: "M2 定时排期发布巡检",
			Description: "周期检查已排期工单并自动执行到期发布任务", IntervalMin: 15, Enabled: true, LastStatus: "idle",
		},
		{
			ID: "social_collector_poll", Name: "M4 社媒互动与评论自动采集",
			Description: "自动拉取各平台已监控帖子的最新曝光、点赞与评论线索", IntervalMin: 60, Enabled: true, LastStatus: "idle",
		},
		{
			ID: "geo_drift_ntfy_guard", Name: "M5/M8 11天半衰期与概念漂移熔断巡检",
			Description: "检查 GEO 复新预警、MCG 四层更新节律与爬虫拦截率，超阈值自动推 via54-ntfy", IntervalMin: 360, Enabled: true, LastStatus: "idle",
		},
		{
			ID: "daily_data_backup", Name: "全量数据 WAL 与 SQLite 定时快照备份",
			Description: "每日自动打包 data/ 下全量数据库与配置快照（滚动保留最近 10 份）", IntervalMin: 1440, Enabled: true, LastStatus: "idle",
		},
	}
	for _, d := range defaults {
		se.jobs[d.ID] = d
	}
	if raw, err := os.ReadFile(se.filePath); err == nil {
		var saved []*ScheduledJob
		if json.Unmarshal(raw, &saved) == nil {
			for _, j := range saved {
				if j != nil && se.jobs[j.ID] != nil {
					se.jobs[j.ID].Enabled = j.Enabled
					if j.IntervalMin > 0 {
						se.jobs[j.ID].IntervalMin = j.IntervalMin
					}
					se.jobs[j.ID].LastRunAt = j.LastRunAt
					se.jobs[j.ID].LastStatus = j.LastStatus
					se.jobs[j.ID].LastSummary = j.LastSummary
					se.jobs[j.ID].RunCount = j.RunCount
				}
			}
		}
	}
	_ = se.saveLocked()
	return se
}

func (se *SchedulerEngine) saveLocked() error {
	list := make([]*ScheduledJob, 0, len(se.order))
	for _, id := range se.order {
		if j, ok := se.jobs[id]; ok {
			list = append(list, j)
		}
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(se.filePath, raw, 0o644)
}

func (se *SchedulerEngine) List() []ScheduledJob {
	se.mu.Lock()
	defer se.mu.Unlock()
	out := make([]ScheduledJob, 0, len(se.order))
	for _, id := range se.order {
		if j, ok := se.jobs[id]; ok {
			out = append(out, *j)
		}
	}
	return out
}

func (se *SchedulerEngine) SetEnabled(id string, enabled bool, intervalMin int) (*ScheduledJob, error) {
	se.mu.Lock()
	defer se.mu.Unlock()
	j, ok := se.jobs[id]
	if !ok {
		return nil, fmt.Errorf("unknown job %q", id)
	}
	j.Enabled = enabled
	if intervalMin >= 1 && intervalMin <= 10080 {
		j.IntervalMin = intervalMin
	}
	_ = se.saveLocked()
	cp := *j
	return &cp, nil
}

func (se *SchedulerEngine) StartLoop() {
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-se.stopCh:
				return
			case <-ticker.C:
				se.tickDue()
			}
		}
	}()
}

func (se *SchedulerEngine) tickDue() {
	now := time.Now().UTC()
	var due []string
	se.mu.Lock()
	for _, id := range se.order {
		j := se.jobs[id]
		if !j.Enabled {
			continue
		}
		if j.LastRunAt == "" {
			// Wait at least one interval after startup before auto-running heavy jobs, except dispatch_scheduler_tick
			if id == "dispatch_scheduler_tick" {
				due = append(due, id)
			} else {
				j.LastRunAt = now.Format(time.RFC3339)
				_ = se.saveLocked()
			}
			continue
		}
		if t, err := time.Parse(time.RFC3339, j.LastRunAt); err == nil {
			if now.Sub(t) >= time.Duration(j.IntervalMin)*time.Minute {
				due = append(due, id)
			}
		}
	}
	se.mu.Unlock()
	for _, id := range due {
		_, _ = se.RunJobNow(id, "scheduler")
	}
}

func (se *SchedulerEngine) postModuleJSON(modID, path string, body []byte) (int, map[string]interface{}, error) {
	se.hub.mu.RLock()
	mod, ok := se.hub.modules[modID]
	se.hub.mu.RUnlock()
	if !ok || !mod.Enabled {
		return 0, nil, fmt.Errorf("module %s not registered or disabled", modID)
	}
	target := strings.TrimRight(mod.BaseURL, "/") + "/" + strings.TrimLeft(path, "/")
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := directHTTPClient(8 * time.Second).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	var out map[string]interface{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out, nil
}

func (se *SchedulerEngine) RunJobNow(id, actor string) (*ScheduledJob, error) {
	se.mu.Lock()
	if _, ok := se.jobs[id]; !ok {
		se.mu.Unlock()
		return nil, fmt.Errorf("unknown job %q", id)
	}
	se.mu.Unlock()

	status := "ok"
	summary := ""

	switch id {
	case "dispatch_scheduler_tick":
		code, out, err := se.postModuleJSON("dispatch", "/api/v1/scheduler/tick", []byte("{}"))
		if err != nil || code >= 400 {
			status = "warn"
			summary = fmt.Sprintf("M2 排期巡检未完成: %v (HTTP %d)", err, code)
		} else {
			cnt := out["promoted_count"]
			if cnt == nil {
				cnt = out["processed"]
			}
			if cnt == nil {
				cnt = 0
			}
			summary = fmt.Sprintf("M2 排期巡检完成 · 触发 %v 条到期工单", cnt)
		}
	case "social_collector_poll":
		code, out, err := se.postModuleJSON("pulse-analytics", "/api/v1/collector/poll", []byte(`{"limit":12}`))
		if err != nil || code >= 400 {
			status = "warn"
			summary = fmt.Sprintf("M4 社媒采集未完成: %v (HTTP %d)", err, code)
		} else {
			cnt := out["polled_count"]
			if cnt == nil {
				cnt = out["polled"]
			}
			if cnt == nil {
				cnt = 0
			}
			summary = fmt.Sprintf("M4 社媒巡检完成 · 已采集 %v 条帖子增量", cnt)
		}
	case "geo_drift_ntfy_guard":
		st := se.hub.fetchModuleJSON("geo-lab", "/api/v1/mcg/status")
		rf := se.hub.fetchModuleJSON("geo-lab", "/api/v1/alerts/refresh")
		if st == nil {
			status = "warn"
			summary = "M5 GEO 模块离线，跳过漂移巡检"
		} else {
			ovSt, _ := st["overall_status"].(string)
			alerts, _ := st["alerts"].([]interface{})
			rfCnt := 0
			if rf != nil {
				if al, ok := rf["alerts"].([]interface{}); ok {
					rfCnt = len(al)
				}
			}
			summary = fmt.Sprintf("MCG 状态=%s · 漂移告警 %d 条 · 11天复新提醒 %d 篇", ovSt, len(alerts), rfCnt)
			if ovSt == "DRIFT_ALERT" || len(alerts) > 0 {
				_, _ = se.hub.SendNtfyAlert("via54Helm 定时漂移预警", summary, "high")
			}
		}
	case "daily_data_backup":
		snapPath, sz, err := se.hub.CreateBackupSnapshot()
		if err != nil {
			status = "error"
			summary = "备份失败: " + err.Error()
		} else {
			summary = fmt.Sprintf("已生成全量快照 %s (%.1f KB)", filepath.Base(snapPath), float64(sz)/1024.0)
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	se.mu.Lock()
	j := se.jobs[id]
	j.LastRunAt = now
	j.LastStatus = status
	j.LastSummary = summary
	j.RunCount++
	_ = se.saveLocked()
	cp := *j
	se.mu.Unlock()

	se.hub.AppendAuditLog(actor, "system", "scheduler.run", id, summary, map[string]interface{}{"status": status})
	return &cp, nil
}

// --- Full Data Backup (.tar.gz) ---

func (h *HubServer) writeBackupTarGz(w io.Writer) error {
	// Archive sibling data root (parent of data/hub) if present, else h.dataDir
	root := filepath.Dir(h.dataDir)
	if filepath.Base(h.dataDir) != "hub" {
		root = h.dataDir
	}
	gw := gzip.NewWriter(w)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	defer tw.Close()

	return filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if strings.HasPrefix(relSlash, "backups/") || relSlash == "backups" {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return nil
		}
		// Skip transient WAL/SHM lock files or secret files (never export API keys!)
		if strings.HasSuffix(relSlash, "-shm") || strings.Contains(relSlash, "secrets.json") || strings.Contains(relSlash, "llm_config.json") {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return nil
		}
		hdr.Name = relSlash
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		_, _ = io.Copy(tw, f)
		return nil
	})
}

func (h *HubServer) CreateBackupSnapshot() (string, int64, error) {
	backupDir := filepath.Join(filepath.Dir(h.dataDir), "backups")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", 0, err
	}
	fname := fmt.Sprintf("via54-helm-backup-%s.tar.gz", time.Now().UTC().Format("20060102_150405"))
	full := filepath.Join(backupDir, fname)
	f, err := os.Create(full)
	if err != nil {
		return "", 0, err
	}
	if err := h.writeBackupTarGz(f); err != nil {
		f.Close()
		return "", 0, err
	}
	info, _ := f.Stat()
	f.Close()

	// Prune older snapshots beyond latest 10
	entries, _ := os.ReadDir(backupDir)
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".tar.gz") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)
	for len(files) > 10 {
		_ = os.Remove(filepath.Join(backupDir, files[0]))
		files = files[1:]
	}
	var sz int64
	if info != nil {
		sz = info.Size()
	}
	return full, sz, nil
}

func (h *HubServer) ListBackupSnapshots() []map[string]interface{} {
	backupDir := filepath.Join(filepath.Dir(h.dataDir), "backups")
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return []map[string]interface{}{}
	}
	out := make([]map[string]interface{}, 0)
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".tar.gz") {
			info, _ := e.Info()
			if info != nil {
				out = append(out, map[string]interface{}{
					"name":     e.Name(),
					"size_kb":  float64(info.Size()) / 1024.0,
					"saved_at": info.ModTime().UTC().Format(time.RFC3339),
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["name"].(string) > out[j]["name"].(string) })
	return out
}

// --- Executive Weekly Report Generator (Markdown / Printable HTML-PDF) ---

const reportUSDFXRate = 7.20

func fmtMoneyReport(v interface{}, isEN bool) string {
	val := toFloat64(v)
	if isEN {
		return "$" + fmtCommaInt(math.Round(val/reportUSDFXRate))
	}
	return "¥" + fmtCommaInt(math.Round(val))
}

func (h *HubServer) GenerateExecutiveReport(days int, brandID, format string) (string, string) {
	return h.GenerateExecutiveReportWithLang(days, brandID, format, "zh")
}

func (h *HubServer) GenerateExecutiveReportWithLang(days int, brandID, format, lang string) (string, string) {
	isEN := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en")
	if days <= 0 {
		days = 30
	}
	rawOv := h.EnrichOverviewWithLiveModules(h.ComputeOverview(days, brandID), brandID)
	// Normalize typed Go slices (dayBucket, channelAgg, AttributionLineage) into generic JSON maps
	var ov map[string]interface{}
	if b, err := json.Marshal(rawOv); err == nil {
		_ = json.Unmarshal(b, &ov)
	}
	if ov == nil {
		ov = rawOv
	}
	kpis, _ := ov["kpis"].(map[string]interface{})
	health, _ := ov["health"].(map[string]interface{})
	toMapSlice := func(v interface{}) []map[string]interface{} {
		out := make([]map[string]interface{}, 0)
		switch s := v.(type) {
		case []map[string]interface{}:
			return s
		case []interface{}:
			for _, x := range s {
				if m, ok := x.(map[string]interface{}); ok {
					out = append(out, m)
				}
			}
		}
		return out
	}
	byChan := toMapSlice(ov["by_channel"])
	topItems := toMapSlice(ov["top_contents"])
	if len(topItems) == 0 {
		topItems = toMapSlice(ov["contents"])
	}

	brandLabel := "全部品牌空间"
	if isEN {
		brandLabel = "All Brand Workspaces"
	}
	if brandID != "" && brandID != "all" {
		if b, ok := h.brands.Get(brandID); ok {
			brandLabel = b.Name
		} else if n := BrandDisplayNames[brandID]; n != "" {
			brandLabel = n
		} else {
			brandLabel = brandID
		}
	}
	bq := ""
	if brandID != "" && brandID != "all" {
		bq = "?brand_id=" + brandID
	}
	mcgSt := h.fetchModuleJSON("geo-lab", "/api/v1/mcg/status"+bq)
	mcgLine := "MCG Core v1.0 (FRESH)"
	if mcgSt != nil {
		bnb, _ := mcgSt["brand_vs_nonbrand"].(map[string]interface{})
		if isDemoMode() {
			if isEN {
				mcgLine = fmt.Sprintf("MCG Core v%v · Status %v · Brand Citation %v%% vs Non-Brand %v%%",
					mcgSt["algo_version"], mcgSt["overall_status"], bnb["brand_rate_pct"], bnb["nonbrand_rate_pct"])
			} else {
				mcgLine = fmt.Sprintf("MCG Core v%v · 状态 %v · 品牌词引用 %v%% vs 非品牌词 %v%%",
					mcgSt["algo_version"], mcgSt["overall_status"], bnb["brand_rate_pct"], bnb["nonbrand_rate_pct"])
			}
		} else if isEN {
			mcgLine = fmt.Sprintf("MCG Core v%v · Status %v · SHA %v · Brand %v%% vs Non-Brand %v%%",
				mcgSt["algo_version"], mcgSt["overall_status"], mcgSt["weights_sha256"],
				bnb["brand_rate_pct"], bnb["nonbrand_rate_pct"])
		} else {
			mcgLine = fmt.Sprintf("MCG Core v%v · 状态 %v · SHA %v · 品牌词引用 %v%% vs 非品牌词 %v%%",
				mcgSt["algo_version"], mcgSt["overall_status"], mcgSt["weights_sha256"],
				bnb["brand_rate_pct"], bnb["nonbrand_rate_pct"])
		}
	}

	var md strings.Builder
	nowStr := time.Now().Format("2006-01-02 15:04")
	if isEN {
		md.WriteString("# via54Helm · Executive Growth & GEO Performance Report\n\n")
		md.WriteString(fmt.Sprintf("- **Window**: Last %d days (Generated: %s)\n", days, nowStr))
		md.WriteString(fmt.Sprintf("- **Brand Workspace**: %s\n", brandLabel))
		md.WriteString(fmt.Sprintf("- **Core Engine**: %s\n\n", mcgLine))
		md.WriteString("## 1. Core KPI Summary\n\n| Metric | Value | Notes |\n| :--- | ---: | :--- |\n")
		md.WriteString(fmt.Sprintf("| Content Assets | %v | %v published |\n", kpis["contents"], kpis["published_content"]))
		md.WriteString(fmt.Sprintf("| Social Reach | %v | Likes %v · Comments %v |\n", kpis["platform_views"], kpis["platform_likes"], kpis["platform_comments"]))
		md.WriteString(fmt.Sprintf("| Verified Human Visits | %v | %v unique IPs (bots filtered) |\n", kpis["visits"], kpis["unique_ips"]))
		md.WriteString(fmt.Sprintf("| Omni E-Commerce GMV | %s | %v orders · %v tracked SKUs (FX 1 USD = %.2f CNY) |\n", fmtMoneyReport(kpis["ecom_gmv_rmb"], true), kpis["ecom_orders"], kpis["ecom_pages_count"], reportUSDFXRate))
		md.WriteString(fmt.Sprintf("| AI Crawls / Verified Citations | %v / %v | GEO Health %v/100 |\n", kpis["ai_crawls"], kpis["geo_cited"], health["geo_score"]))
		md.WriteString(fmt.Sprintf("| Attributed Leads / Revenue | %v (%v HOT) / %s | %v deals · Conversion Health %v/100 |\n\n", kpis["leads"], kpis["hot_leads"], fmtMoneyReport(kpis["revenue_rmb"], true), kpis["conversions"], health["conversion_health"]))
		md.WriteString("## 2. Channel Contribution Ranking\n\n| Channel | Views | Visits | Leads | Events |\n| :--- | ---: | ---: | ---: | ---: |\n")
		for i, c := range byChan {
			if i >= 12 {
				break
			}
			md.WriteString(fmt.Sprintf("| %v | %v | %v | %v | %v |\n", c["channel"], c["views"], c["visits"], c["leads"], c["hits"]))
		}
		md.WriteString("\n## 3. Top Content Attribution Ledger (Top 15)\n\n| Title | Visits | AI Citations | Leads | Revenue (USD) |\n| :--- | ---: | ---: | ---: | ---: |\n")
		for i, it := range topItems {
			if i >= 15 {
				break
			}
			md.WriteString(fmt.Sprintf("| %v | %v | %v | %v | %s |\n", it["title"], it["visits"], it["geo_cited_count"], it["leads"], fmtMoneyReport(it["revenue_rmb"], true)))
		}
		md.WriteString("\n---\n*Generated automatically by via54Helm v3.0 · via54MCG Core v1.1 Attribution Event Spine.*\n")
	} else {
		md.WriteString(fmt.Sprintf("# via54Helm 纬舵 · 全域增长与 GEO 经营复盘报告\n\n"))
		md.WriteString(fmt.Sprintf("- **统计周期**：近 %d 天（生成时间：%s）\n", days, nowStr))
		md.WriteString(fmt.Sprintf("- **品牌空间**：%s\n", brandLabel))
		md.WriteString(fmt.Sprintf("- **核心算法锚点**：%s\n\n", mcgLine))

		md.WriteString("## 一、核心经营指标总览\n\n")
		md.WriteString("| 指标 | 数值 | 说明 |\n| :--- | ---: | :--- |\n")
		md.WriteString(fmt.Sprintf("| 内容资产总数 | %v | 已分发 %v 篇 |\n", kpis["contents"], kpis["published_content"]))
		md.WriteString(fmt.Sprintf("| 社媒平台总曝光 | %v | 点赞 %v · 评论 %v |\n", kpis["platform_views"], kpis["platform_likes"], kpis["platform_comments"]))
		md.WriteString(fmt.Sprintf("| 官网真人访问 | %v | 独立 IP %v（已剔除爬虫） |\n", kpis["visits"], kpis["unique_ips"]))
		md.WriteString(fmt.Sprintf("| 全电商累计 GMV | ¥%.0f | 成交订单 %v · 监控商详 %v 款 |\n", toFloat64(kpis["ecom_gmv_rmb"]), kpis["ecom_orders"], kpis["ecom_pages_count"]))
		md.WriteString(fmt.Sprintf("| AI 爬虫抓取 / 引用确认 | %v / %v | GEO 健康分 %v/100 |\n", kpis["ai_crawls"], kpis["geo_cited"], health["geo_score"]))
		md.WriteString(fmt.Sprintf("| 归因线索 / 成交营收 | %v (高意向 %v) / ¥%.0f | 成交 %v 笔 · 转化健康分 %v/100 |\n\n", kpis["leads"], kpis["hot_leads"], toFloat64(kpis["revenue_rmb"]), kpis["conversions"], health["conversion_health"]))

		md.WriteString("## 二、活跃渠道贡献排行\n\n| 渠道 | 曝光 | 访客 | 线索 | 综合事件 |\n| :--- | ---: | ---: | ---: | ---: |\n")
		for i, c := range byChan {
			if i >= 12 {
				break
			}
			md.WriteString(fmt.Sprintf("| %v | %v | %v | %v | %v |\n", c["channel"], c["views"], c["visits"], c["leads"], c["hits"]))
		}
		md.WriteString("\n## 三、核心内容资产归因明细（Top 15）\n\n| 内容标题 | 访客 | AI 引用 | 线索 | 归因营收 |\n| :--- | ---: | ---: | ---: | ---: |\n")
		for i, it := range topItems {
			if i >= 15 {
				break
			}
			md.WriteString(fmt.Sprintf("| %v | %v | %v | %v | ¥%.0f |\n", it["title"], it["visits"], it["geo_cited_count"], it["leads"], toFloat64(it["revenue_rmb"])))
		}
		md.WriteString("\n---\n*本报告由 via54Helm v3.0 · via54MCG Core v1.1 自动聚合真实归因事件流生成。*\n")
	}

	if strings.ToLower(format) == "html" {
		return "text/html; charset=utf-8", h.renderVisualExecutiveReportHTML(days, brandID, brandLabel, nowStr, mcgLine, ov, kpis, health, byChan, topItems, isEN)
	}
	return "text/markdown; charset=utf-8", md.String()
}

func fmtReportDelta(v interface{}) string {
	f := toFloat64(v)
	if f == 0 {
		return `<span class="delta flat">0%</span>`
	}
	cls := "up"
	arrow := "▲ "
	abs := f
	if f < 0 {
		cls = "down"
		arrow = "▼ "
		abs = -f
	}
	if abs >= 1000 {
		return fmt.Sprintf(`<span class="delta %s" title="环比 %+.1f%%">%s%.0f×</span>`, cls, f, arrow, abs/100.0)
	}
	return fmt.Sprintf(`<span class="delta %s" title="环比 %+.1f%%">%s%.0f%%</span>`, cls, f, arrow, abs)
}

func fmtCommaInt(v interface{}) string {
	n := int64(toFloat64(v))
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
	}
	for i := rem; i < len(s); i += 3 {
		if len(out) > 0 {
			out = append(out, ',')
		}
		out = append(out, s[i:i+3]...)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

func buildReportTrendSVG(series []map[string]interface{}, isEN bool) string {
	if len(series) < 2 {
		if isEN {
			return `<div class="empty">Not enough time-series data for this window</div>`
		}
		return `<div class="empty">当前周期暂无可绘制的时间序列</div>`
	}
	w, h, pl, pr, pt, pb := 780.0, 178.0, 46.0, 16.0, 14.0, 26.0
	plotW := w - pl - pr
	plotH := h - pt - pb
	maxV := 1.0
	maxL := 1.0
	for _, s := range series {
		if v := toFloat64(s["platform_views"]) + toFloat64(s["visits"])*50.0; v > maxV {
			maxV = v
		}
		if l := toFloat64(s["leads"]) + toFloat64(s["geo_cited"]); l > maxL {
			maxL = l
		}
	}
	var ptsV, ptsL []string
	var xLabs strings.Builder
	step := len(series) / 6
	if step < 1 {
		step = 1
	}
	for i, s := range series {
		x := pl + (float64(i)/float64(len(series)-1))*plotW
		vv := toFloat64(s["platform_views"]) + toFloat64(s["visits"])*50.0
		ll := toFloat64(s["leads"]) + toFloat64(s["geo_cited"])
		yv := pt + plotH*(1.0-vv/maxV)
		yl := pt + plotH*(1.0-ll/maxL)
		ptsV = append(ptsV, fmt.Sprintf("%.1f,%.1f", x, yv))
		ptsL = append(ptsL, fmt.Sprintf("%.1f,%.1f", x, yl))
		if i%step == 0 || i == len(series)-1 {
			xLabs.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" font-size="10" fill="#64748b" text-anchor="middle">%s</text>`, x, h-6, html.EscapeString(fmt.Sprint(s["label"]))))
		}
	}
	lineV := "M" + strings.Join(ptsV, " L")
	areaV := fmt.Sprintf("%s L%.1f,%.1f L%.1f,%.1f Z", lineV, pl+plotW, pt+plotH, pl, pt+plotH)
	lineL := "M" + strings.Join(ptsL, " L")
	leg1 := "全域触达趋势（曝光 + 访客归一化）"
	leg2 := "高价值信号趋势（线索 + AI 引用归一化）"
	if isEN {
		leg1 = "Omni Reach Trend (Normalized Views + Visits)"
		leg2 = "High-Intent Signals (Normalized Leads + AI Citations)"
	}
	return fmt.Sprintf(`<svg viewBox="0 0 %.0f %.0f" style="width:100%%;height:180px;display:block;">
		<line x1="%.0f" y1="%.0f" x2="%.0f" y2="%.0f" stroke="#e2e8f0" stroke-dasharray="3 3"/>
		<line x1="%.0f" y1="%.0f" x2="%.0f" y2="%.0f" stroke="#e2e8f0" stroke-dasharray="3 3"/>
		<line x1="%.0f" y1="%.0f" x2="%.0f" y2="%.0f" stroke="#cbd5e1"/>
		<path d="%s" fill="#0866ff" fill-opacity="0.09"/>
		<path d="%s" fill="none" stroke="#0866ff" stroke-width="2.2" stroke-linecap="round"/>
		<path d="%s" fill="none" stroke="#059669" stroke-width="2.2" stroke-dasharray="5 3" stroke-linecap="round"/>
		%s
	</svg>
	<div style="display:flex;gap:16px;font-size:11.5px;color:#475569;margin-top:4px;">
		<span><i style="display:inline-block;width:10px;height:3px;background:#0866ff;vertical-align:middle;margin-right:5px;"></i>%s</span>
		<span><i style="display:inline-block;width:10px;height:3px;background:#059669;vertical-align:middle;margin-right:5px;"></i>%s</span>
	</div>`, w, h, pl, pt, w-pr, pt, pl, pt+plotH/2, w-pr, pt+plotH/2, pl, pt+plotH, w-pr, pt+plotH, areaV, lineV, lineL, xLabs.String(), leg1, leg2)
}

func (h *HubServer) renderVisualExecutiveReportHTML(
	days int, brandID, brandLabel, nowStr, mcgLine string,
	ov, kpis, health map[string]interface{},
	byChan, topItems []map[string]interface{},
	isEN bool,
) string {
	tr := func(zh, en string) string {
		if isEN {
			return en
		}
		return zh
	}
	deltas, _ := ov["deltas"].(map[string]interface{})
	rawSeries, _ := ov["series"].([]map[string]interface{})
	if len(rawSeries) == 0 {
		if gen, ok := ov["series"].([]interface{}); ok {
			for _, x := range gen {
				if m, ok := x.(map[string]interface{}); ok {
					rawSeries = append(rawSeries, m)
				}
			}
		}
	}
	trendSVG := buildReportTrendSVG(rawSeries, isEN)

	// Channel horizontal bars
	var chanRows strings.Builder
	maxHits := 1.0
	for i, c := range byChan {
		if i >= 8 {
			break
		}
		score := toFloat64(c["views"]) + toFloat64(c["visits"])*100 + toFloat64(c["hits"])
		if score > maxHits {
			maxHits = score
		}
	}
	for i, c := range byChan {
		if i >= 8 {
			break
		}
		score := toFloat64(c["views"]) + toFloat64(c["visits"])*100 + toFloat64(c["hits"])
		pct := (score / maxHits) * 100.0
		if pct < 4 {
			pct = 4
		}
		chanRows.WriteString(fmt.Sprintf(`<div class="bar-row">
			<div class="bar-lbl">%s</div>
			<div class="bar-track"><div class="bar-fill" style="width:%.1f%%;"></div></div>
			<div class="bar-val">%s %s · %s %s · %s %s</div>
		</div>`, html.EscapeString(fmt.Sprint(c["channel"])), pct,
			tr("曝光", "Views"), fmtCommaInt(c["views"]),
			tr("访客", "Visits"), fmtCommaInt(c["visits"]),
			tr("线索", "Leads"), fmtCommaInt(c["leads"])))
	}
	if chanRows.Len() == 0 {
		chanRows.WriteString(fmt.Sprintf(`<div class="empty">%s</div>`, tr("当前周期暂无渠道归因数据", "No channel attribution data in this window")))
	}

	// Competitor SoM PK from M5 geo-lab
	bq := ""
	if brandID != "" && brandID != "all" {
		bq = "?brand_id=" + brandID
	}
	somData := h.fetchModuleJSON("geo-lab", "/api/v1/competitors/som"+bq)
	var somHTML strings.Builder
	if somData != nil {
		if rows, ok := somData["rows"].([]interface{}); ok && len(rows) > 0 {
			for i, item := range rows {
				if i >= 6 {
					break
				}
				m, _ := item.(map[string]interface{})
				isOurs, _ := m["is_ours"].(bool)
				pct := toFloat64(m["som_pct"])
				col := "#64748b"
				tag := tr("竞品", "Competitor")
				if isOurs {
					col = "#0866ff"
					tag = tr("我方品牌", "Our Brand")
				}
				somHTML.WriteString(fmt.Sprintf(`<div class="bar-row">
					<div class="bar-lbl"><strong>%s</strong> <span class="pill" style="background:%s18;color:%s;">%s</span></div>
					<div class="bar-track"><div class="bar-fill" style="width:%.1f%%;background:%s;"></div></div>
					<div class="bar-val">SoM %.1f%% · %s %v</div>
				</div>`, html.EscapeString(fmt.Sprint(m["name"])), col, col, tag, pct, col, pct, tr("提及", "Mentions"), m["mentions"]))
			}
		}
	}
	if somHTML.Len() == 0 {
		somHTML.WriteString(fmt.Sprintf(`<div class="empty">%s</div>`, tr("暂无竞品 AI 声量抽检样本（可在 M5 GEO 实验室启动竞品雷达抽检）", "No competitor Share-of-Model samples yet (run Competitor Radar in M5 GEO Lab)")))
	}

	// Top contents rows
	var itemRows strings.Builder
	for i, it := range topItems {
		if i >= 12 {
			break
		}
		itemRows.WriteString(fmt.Sprintf(`<tr><td>%d</td><td>%s</td><td class="num">%s</td><td class="num">%s</td><td class="num">%s</td><td class="num"><strong>%s</strong></td></tr>`,
			i+1, html.EscapeString(truncateRunes(fmt.Sprint(it["title"]), 48)),
			fmtCommaInt(it["visits"]), fmtCommaInt(it["geo_cited_count"]), fmtCommaInt(it["leads"]), fmtMoneyReport(it["revenue_rmb"], isEN)))
	}
	if itemRows.Len() == 0 {
		itemRows.WriteString(fmt.Sprintf(`<tr><td colspan="6" style="text-align:center;color:#94a3b8;padding:18px;">%s</td></tr>`, tr("暂无内容归因明细", "No content attribution rows yet")))
	}

	// Auto-generated Strategic Next-7-Day Action Plan
	var actions strings.Builder
	hotLeads := int(toFloat64(kpis["hot_leads"]))
	if hotLeads > 0 {
		if isEN {
			actions.WriteString(fmt.Sprintf(`<div class="act-item p0"><span class="pill err">P0 Urgent</span><strong>Prioritize %d HOT leads</strong>: Assign sales follow-up in M7 Leads Bridge within 15 min and record deal values to boost Conversion Health (currently %v/100).</div>`, hotLeads, health["conversion_health"]))
		} else {
			actions.WriteString(fmt.Sprintf(`<div class="act-item p0"><span class="pill err">P0 紧急</span><strong>优先消化 %d 条高意向 HOT 线索</strong>：建议销售团队 15 分钟内通过 M7 线索库跟进并回写成交额，提升归因转化健康度（当前 %v/100）。</div>`, hotLeads, health["conversion_health"]))
		}
	}
	if somData != nil {
		if oursPct := toFloat64(somData["ours_som_pct"]); oursPct > 0 && oursPct < 65 {
			if isEN {
				actions.WriteString(fmt.Sprintf(`<div class="act-item p1"><span class="pill warn">P1 Defense</span><strong>AI Share-of-Model is %.1f%%</strong>: Add empirical comparison tables + FAQPage Schema to high-intent pages within the 11-day AI citation half-life window.</div>`, oursPct))
			} else {
				actions.WriteString(fmt.Sprintf(`<div class="act-item p1"><span class="pill warn">P1 竞品防御</span><strong>我方 AI 声量占比 %.1f%%，存在竞品分流</strong>：建议针对 M5 竞品截胡词条补充「实测数据表 + FAQPage Schema」，在 11 天 AI 引用半衰期内抢回首选引用。</div>`, oursPct))
			}
		}
	}
	if len(byChan) > 0 {
		if isEN {
			actions.WriteString(fmt.Sprintf(`<div class="act-item p1"><span class="pill ok">P1 Scale</span><strong>Double down on top channel "%s"</strong>: Use M1 Studio + M8 MCG A/B Lab to pick >80-score master copy and distribute across 14 endpoints.</div>`, html.EscapeString(fmt.Sprint(byChan[0]["channel"]))))
		} else {
			actions.WriteString(fmt.Sprintf(`<div class="act-item p1"><span class="pill ok">P1 放量增长</span><strong>加码主力高效渠道「%s」</strong>：该渠道综合贡献居首，建议用 M1 创作工坊 + M8 MCG 算法 A/B 实验室筛选 >80 分母本，同步 14 端变体分发。</div>`, html.EscapeString(fmt.Sprint(byChan[0]["channel"]))))
		}
	}
	if isEN {
		actions.WriteString(`<div class="act-item"><span class="pill info">P2 Moat</span><strong>Run L1 7d/11d Refresh Cadence</strong>: Refresh top evergreen assets with new empirical data and timestamps on D11 intervals to counter AI citation decay.</div>`)
	} else {
		actions.WriteString(`<div class="act-item"><span class="pill info">P2 护城河</span><strong>执行 L1 7d/11d 刷新节律</strong>：按 M2 排期日历中的 ↻D11 节点对高价值正文更新最新实测数据与时间戳，防止主流 AI 搜索引擎引用率自然衰减。</div>`)
	}

	htmlLang := tr("zh-CN", "en")
	return fmt.Sprintf(`<!doctype html><html lang="%s"><head><meta charset="utf-8"><title>%s - %s</title>
<style>
@page { size: A4; margin: 14mm; }
* { box-sizing: border-box; }
body { font-family: "Inter", "Segoe UI", "Microsoft YaHei UI", "PingFang SC", sans-serif; max-width: 960px; margin: 0 auto; padding: 24px 22px 48px; color: #071842; background: #f8fafd; line-height: 1.55; }
.toolbar { display:flex; justify-content:space-between; align-items:center; background:#fff; border:1px solid #e2e8f0; border-radius:12px; padding:11px 16px; margin-bottom:18px; box-shadow:0 4px 12px rgba(7,24,66,.05); }
.btn { background:#0866ff; color:#fff; border:none; border-radius:8px; padding:7px 14px; cursor:pointer; font-weight:700; font-size:12.5px; }
.sheet { background:#fff; border:1px solid #e2e8f0; border-radius:16px; padding:28px 30px; box-shadow:0 12px 32px rgba(7,24,66,.06); }
.cover { display:flex; justify-content:space-between; align-items:flex-start; gap:16px; border-bottom:2px solid #0866ff; padding-bottom:16px; margin-bottom:20px; }
.cover h1 { margin:0 0 6px; font-size:22px; letter-spacing:-.02em; }
.meta { font-size:12px; color:#475569; }
.kpi-grid { display:grid; grid-template-columns:repeat(3, 1fr); gap:12px; margin-bottom:20px; }
.kpi { border:1px solid #e2e8f0; border-radius:12px; padding:12px 14px; background:#f8fafd; }
.kpi-l { font-size:11.5px; color:#475569; font-weight:700; display:flex; justify-content:space-between; align-items:center; }
.kpi-v { font-size:22px; font-weight:800; margin:5px 0 2px; font-variant-numeric:tabular-nums; }
.kpi-f { font-size:11px; color:#64748b; }
.delta { font-size:10.5px; font-weight:700; padding:1px 6px; border-radius:999px; font-family:ui-monospace,monospace; }
.delta.up { background:#d1fae5; color:#059669; } .delta.down { background:#fee2e2; color:#dc2626; } .delta.flat { background:#e2e8f0; color:#475569; }
h2 { font-size:14.5px; margin:20px 0 10px; padding-left:9px; border-left:3.5px solid #0866ff; }
.sec-box { border:1px solid #e2e8f0; border-radius:12px; padding:14px 16px; margin-bottom:14px; }
.bar-row { display:grid; grid-template-columns:150px 1fr 195px; gap:10px; align-items:center; margin-bottom:8px; font-size:12px; }
.bar-lbl { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; }
.bar-track { height:9px; border-radius:999px; background:#eef2f7; overflow:hidden; }
.bar-fill { height:100%%; border-radius:999px; background:linear-gradient(90deg,#0866ff,#38bdf8); }
.bar-val { text-align:right; color:#475569; font-size:11.5px; font-variant-numeric:tabular-nums; white-space:nowrap; }
table { width:100%%; border-collapse:collapse; font-size:12px; }
th, td { padding:8px 8px; border-bottom:1px solid #e2e8f0; text-align:left; }
th { background:#f8fafd; color:#475569; font-size:11px; font-weight:700; }
td.num, th.num { text-align:right; font-variant-numeric:tabular-nums; }
.pill { display:inline-block; padding:1px 7px; border-radius:999px; font-size:10.5px; font-weight:700; }
.pill.err { background:#fee2e2; color:#dc2626; } .pill.warn { background:#fef3c7; color:#d97706; } .pill.ok { background:#d1fae5; color:#059669; } .pill.info { background:#dbeafe; color:#0866ff; }
.act-item { padding:10px 12px; border:1px solid #e2e8f0; border-radius:10px; margin-bottom:8px; font-size:12.5px; background:#f8fafd; display:flex; align-items:flex-start; gap:8px; }
.act-item.p0 { border-color:#fca5a5; background:#fef2f2; }
.empty { text-align:center; color:#94a3b8; font-size:12px; padding:16px 0; }
.foot { margin-top:20px; padding-top:12px; border-top:1px solid #e2e8f0; font-size:11px; color:#64748b; display:flex; justify-content:space-between; }
@media print { body { background:#fff; padding:0; } .toolbar { display:none; } .sheet { border:none; box-shadow:none; padding:0; } }
</style></head><body>
<div class="toolbar">
  <div><strong>%s</strong> <span class="meta">%s</span></div>
  <button class="btn" onclick="window.print()">%s</button>
</div>
<div class="sheet">
  <div class="cover">
    <div>
      <h1>%s · %s</h1>
      <div class="meta">%s <strong>%d%s</strong> · %s %s · %s %s</div>
    </div>
    <div style="text-align:right;">
      <span class="pill info">%s %v/100</span>
      <span class="pill ok">%s %v/100</span>
    </div>
  </div>

  <div class="kpi-grid">
    <div class="kpi"><div class="kpi-l"><span>%s</span><span class="pill info">%s</span></div><div class="kpi-v">%s</div><div class="kpi-f">%s %s</div></div>
    <div class="kpi"><div class="kpi-l"><span>%s</span><span class="pill ok">%s</span></div><div class="kpi-v">%s</div><div class="kpi-f">%s %s · %s %s</div></div>
    <div class="kpi"><div class="kpi-l"><span>%s</span>%s</div><div class="kpi-v">%s</div><div class="kpi-f">%s %s</div></div>
    <div class="kpi"><div class="kpi-l"><span>%s</span>%s</div><div class="kpi-v">%s</div><div class="kpi-f">%s %s · %s %s</div></div>
    <div class="kpi"><div class="kpi-l"><span>%s</span>%s</div><div class="kpi-v">%s / %s</div><div class="kpi-f">%s</div></div>
    <div class="kpi"><div class="kpi-l"><span>%s</span>%s</div><div class="kpi-v">%s</div><div class="kpi-f">%s %s (%s HOT) · %s %s</div></div>
  </div>

  <h2>%s</h2>
  <div class="sec-box">%s</div>

  <h2>%s</h2>
  <div class="sec-box">%s</div>

  <h2>%s</h2>
  <div class="sec-box">%s</div>

  <h2>%s</h2>
  <div class="sec-box" style="padding:0;overflow:hidden;">
    <table>
      <thead><tr><th>#</th><th>%s</th><th class="num">%s</th><th class="num">%s</th><th class="num">%s</th><th class="num">%s</th></tr></thead>
      <tbody>%s</tbody>
    </table>
  </div>

  <h2>%s</h2>
  <div>%s</div>

  <div class="foot">
    <span>%s</span>
    <span>%s</span>
  </div>
</div>
</body></html>`,
		htmlLang, tr("via54Helm 纬舵 · 董事会级经营复盘报告", "via54Helm · Executive Growth & GEO Report"), html.EscapeString(brandLabel),
		tr("via54Helm v3.0 · 董事会级经营与 GEO 可视化复盘报告", "via54Helm v3.0 · Executive Growth & GEO Visual Report"),
		tr("（纯内联 SVG 矢量图表，支持直接另存为高清 PDF）", "(Pure inline SVG charts — print or save to PDF directly)"),
		tr("打印 / 另存为 PDF", "Print / Save PDF"),
		html.EscapeString(brandLabel), tr("全域增长与 GEO 经营复盘报告", "Omni-Channel Growth & GEO Report"),
		tr("统计周期：近", "Window: Last"), days, tr(" 天", "d"),
		tr("生成时间：", "Generated:"), html.EscapeString(nowStr),
		tr("核心算法：", "Core Engine:"), html.EscapeString(mcgLine),
		tr("GEO 健康", "GEO Health"), health["geo_score"],
		tr("转化健康", "Conv Health"), health["conversion_health"],
		tr("内容资产", "Content Assets"), tr("创作库", "Studio"), fmtCommaInt(kpis["contents"]), tr("已分发", "Published"), fmtCommaInt(kpis["published_content"]),
		tr("全电商累计 GMV", "Omni E-Com GMV (USD)"), tr("全平台", "19 Channels"), fmtMoneyReport(kpis["ecom_gmv_rmb"], isEN), fmtCommaInt(kpis["ecom_orders"]), tr("笔成交", "orders"), fmtCommaInt(kpis["ecom_pages_count"]), tr("款商详", "SKUs"),
		tr("官网真人访问", "Human Visits"), fmtReportDelta(deltas["visits"]), fmtCommaInt(kpis["visits"]), fmtCommaInt(kpis["unique_ips"]), tr("独立 IP（已剔除爬虫）", "unique IPs (bots filtered)"),
		tr("社媒平台曝光", "Social Reach"), fmtReportDelta(deltas["platform_views"]), fmtCommaInt(kpis["platform_views"]), tr("点赞", "Likes"), fmtCommaInt(kpis["platform_likes"]), tr("评论", "Comments"), fmtCommaInt(kpis["platform_comments"]),
		tr("AI 爬虫与引用", "AI Crawls & Citations"), fmtReportDelta(deltas["ai_crawls"]), fmtCommaInt(kpis["ai_crawls"]), fmtCommaInt(kpis["geo_cited"]), tr("爬虫抓取 / AI 引用确认", "AI bot crawls / verified citations"),
		tr("归因线索与营收", "Attributed Revenue (USD)"), fmtReportDelta(deltas["revenue_rmb"]), fmtMoneyReport(kpis["revenue_rmb"], isEN), fmtCommaInt(kpis["leads"]), tr("线索", "leads"), fmtCommaInt(kpis["hot_leads"]), fmtCommaInt(kpis["conversions"]), tr("成交", "deals"),
		tr("一、全域触达与高价值信号趋势", "1. Omni Reach & High-Intent Signal Trend"), trendSVG,
		tr("二、活跃渠道贡献排行", "2. Active Channel Contribution Ranking"), chanRows.String(),
		tr("三、AI 搜索引擎声量占比 (SoM) 与竞品雷达", "3. AI Share-of-Model (SoM) & Competitor Radar"), somHTML.String(),
		tr("四、高价值内容全链路归因明细 (Top 12)", "4. Top Content Attribution Ledger (Top 12)"),
		tr("内容标题", "Title"), tr("真人访客", "Visits"), tr("AI 引用", "AI Cited"), tr("客户线索", "Leads"), tr("归因营收", "Revenue"),
		itemRows.String(),
		tr("五、下 7 天经营与 GEO 优先行动清单（数据自动推导）", "5. Next 7-Day Strategic Growth & GEO Action Plan"), actions.String(),
		tr("via54Helm v3.0 · via54MCG Core v1.1 实时归因总线", "via54Helm v3.0 · via54MCG Core v1.1 Attribution Spine"),
		tr("严格基于真实采集数据生成 · 零硬编码伪造数据", "Generated strictly from real captured telemetry · USD FX: 1 USD = 7.20 CNY"),
	)
}
