package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func startMockReadOnlyModule(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, ModuleManifest{
			SchemaVersion: "1.0",
			ID:            "via54-socialroi-pro",
			Name:          "via54SocialROIPro",
			Version:       "4.0.0",
			Category:      "attribution_roi",
			Standalone:    true,
			RiskTier:      "read_only",
			UI:            &ModuleUI{MountMode: "subpath_proxy", BasePath: "/m/via54-socialroi-pro/"},
			MCP: &ModuleMCP{
				Transport:    "streamable-http",
				Endpoint:     "/mcp",
				Policy:       "read_only_enforced",
				AllowedTools: []string{"social_roi_list_presets", "social_roi_evaluate_single"},
			},
		})
	})
	mux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"prefix": r.Header.Get("X-Forwarded-Prefix"),
			"path":   r.URL.Path,
		})
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		var req mcpRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "tools/list" {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]interface{}{
					"tools": []map[string]interface{}{
						{"name": "social_roi_list_presets", "description": "Read presets"},
						{"name": "auto_dm_user", "description": "Forbidden write tool"},
					},
				},
			})
			return
		}
		writeMCPResult(w, req.ID, map[string]string{"ok": "executed_readonly"})
	})
	return httptest.NewServer(mux)
}

func TestHubCoreRegistryProxyAttributionAndMCPPolicy(t *testing.T) {
	tmp := t.TempDir()
	hub, err := NewHubServer(tmp)
	if err != nil {
		t.Fatalf("NewHubServer failed: %v", err)
	}
	mockMod := startMockReadOnlyModule(t)
	defer mockMod.Close()

	hubTS := httptest.NewServer(hub.Handler())
	defer hubTS.Close()

	// 1. Register module via remote manifest discovery
	regBody, _ := json.Marshal(map[string]string{"base_url": mockMod.URL})
	resp, err := http.Post(hubTS.URL+"/api/v1/modules/register", "application/json", bytes.NewReader(regBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("register failed: err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	// 2. Verify Subpath Reverse Proxy strips prefix and passes X-Forwarded-Prefix
	pResp, err := http.Get(hubTS.URL + "/m/via54-socialroi-pro/hello")
	if err != nil || pResp.StatusCode != http.StatusOK {
		t.Fatalf("subpath proxy failed: err=%v status=%v", err, pResp)
	}
	var proxyData map[string]string
	_ = json.NewDecoder(pResp.Body).Decode(&proxyData)
	pResp.Body.Close()
	if proxyData["prefix"] != "/m/via54-socialroi-pro" || proxyData["path"] != "/hello" {
		t.Fatalf("unexpected proxy rewrite: %+v", proxyData)
	}

	// 3. Verify MCP Read-Only Policy blocks forbidden/write tools (-32003) and allows whitelisted tools
	denyReq, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]interface{}{"name": "via54-socialroi-pro__auto_dm_user", "arguments": map[string]interface{}{}},
	})
	dResp, err := http.Post(hubTS.URL+"/mcp", "application/json", bytes.NewReader(denyReq))
	if err != nil || dResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Policy Denied, got err=%v status=%d", err, dResp.StatusCode)
	}
	dResp.Body.Close()

	allowReq, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]interface{}{"name": "via54-socialroi-pro__social_roi_list_presets", "arguments": map[string]interface{}{}},
	})
	aResp, err := http.Post(hubTS.URL+"/mcp", "application/json", bytes.NewReader(allowReq))
	if err != nil || aResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on whitelisted readonly tool, got err=%v status=%d", err, aResp.StatusCode)
	}
	aResp.Body.Close()

	// 4. Verify Attribution Spine WAL persistence & lineage aggregation
	events := []AttributionEvent{
		{Source: "composer", Type: "content.ready", Canonical: CanonicalIDs{CampaignID: "cmp_1", ContentID: "cnt_1"}, Data: map[string]interface{}{"title": "GEO 增长白皮书"}},
		{Source: "dispatch", Type: "post.published", Canonical: CanonicalIDs{ContentID: "cnt_1", PublicationID: "pub_xhs_1"}, Data: map[string]interface{}{"platform": "xiaohongshu", "tier": "l2_browser_handoff", "url": "https://xhs.example/1"}},
		{Source: "pulse", Type: "visit.attributed", Canonical: CanonicalIDs{ContentID: "cnt_1", PublicationID: "pub_xhs_1"}, Data: map[string]interface{}{"ip_hash": "h1"}},
		{Source: "pulse", Type: "aibot.crawled", Canonical: CanonicalIDs{ContentID: "cnt_1"}, Data: map[string]interface{}{"bot_name": "PerplexityBot"}},
		{Source: "pulse-analytics", Type: "engagement.synced", Canonical: CanonicalIDs{ContentID: "cnt_1", PublicationID: "pub_xhs_1"}, Data: map[string]interface{}{"platform": "xiaohongshu", "views": 1280, "likes": 96, "favorites": 42, "comments_count": 15, "shares": 19}},
		{Source: "geo-lab", Type: "geo.citation_sampled", Canonical: CanonicalIDs{ContentID: "cnt_1"}, Data: map[string]interface{}{"cited": true, "engine": "Perplexity"}},
		{Source: "leads", Type: "lead.captured", Canonical: CanonicalIDs{ContentID: "cnt_1", LeadID: "ld_1"}, Data: map[string]interface{}{"intent_tier": "HOT"}},
		{Source: "leads", Type: "deal.converted", Canonical: CanonicalIDs{ContentID: "cnt_1", LeadID: "ld_1"}, Data: map[string]interface{}{"amount_rmb": 19800.0}},
	}
	for _, ev := range events {
		if _, err := hub.PublishEvent(ev); err != nil {
			t.Fatalf("PublishEvent failed: %v", err)
		}
	}

	// Reload from WAL to confirm durability
	hubReloaded, err := NewHubServer(tmp)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	lin := hubReloaded.ComputeAttribution("cnt_1")
	if lin.Title != "GEO 增长白皮书" || len(lin.Publications) != 1 || lin.Visits != 1 || lin.AICrawls != 1 || lin.GEOCitedCount != 1 || lin.HotLeads != 1 || lin.RevenueRMB != 19800.0 || lin.PlatformViews != 1280 || lin.PlatformLikes != 96 || lin.PlatformComments != 15 {
		t.Fatalf("attribution lineage mismatch: %+v", lin)
	}

	// 5. Verify Hub Shell UI uses strictly relative paths (no hardcoded root /api/ or /static/)
	uiBytes, err := staticFiles.ReadFile("static/index.html")
	if err != nil {
		t.Fatalf("read embedded ui failed: %v", err)
	}
	uiStr := string(uiBytes)
	if strings.Contains(uiStr, `'/api/`) || strings.Contains(uiStr, `"/api/`) {
		t.Fatalf("embedded Hub UI must use relative ./api/ paths for subpath reverse-proxy safety")
	}

	// 6. Verify Widget Aggregation endpoint & MCP Clients discovery endpoint
	wResp, err := http.Get(hubTS.URL + "/api/v1/widgets")
	if err != nil || wResp.StatusCode != http.StatusOK {
		t.Fatalf("widgets endpoint failed: err=%v status=%v", err, wResp)
	}
	wResp.Body.Close()

	mcResp, err := http.Get(hubTS.URL + "/api/v1/mcp/clients")
	if err != nil || mcResp.StatusCode != http.StatusOK {
		t.Fatalf("mcp clients endpoint failed: err=%v status=%v", err, mcResp)
	}
	var mcData map[string]interface{}
	_ = json.NewDecoder(mcResp.Body).Decode(&mcData)
	mcResp.Body.Close()
	if !strings.HasSuffix(mcData["mcp_url"].(string), "/mcp") {
		t.Fatalf("unexpected mcp_url: %+v", mcData)
	}

	ovResp, err := http.Get(hubTS.URL + "/api/v1/overview?days=7")
	if err != nil || ovResp.StatusCode != http.StatusOK {
		t.Fatalf("overview endpoint failed: err=%v status=%v", err, ovResp)
	}
	var ovData map[string]interface{}
	_ = json.NewDecoder(ovResp.Body).Decode(&ovData)
	ovResp.Body.Close()
	if len(ovData["series"].([]interface{})) != 7 {
		t.Fatalf("expected 7 daily buckets in overview series, got %+v", ovData["series"])
	}

	// 7. Verify root /r/<code> 302 shortlink proxy forwards directly to pulse-analytics without following redirect
	mockPulse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		case "/manifest.json":
			writeJSON(w, http.StatusOK, ModuleManifest{
				SchemaVersion: "1.0", ID: "pulse-analytics", Name: "Pulse", Version: "0.3.0",
				Category: "analytics", Standalone: true, RiskTier: "internal_write",
			})
		case "/r/abc123":
			w.Header().Set("Location", "https://via54.net/guides/geo?utm_source=xiaohongshu")
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockPulse.Close()
	regPulse, _ := json.Marshal(map[string]string{"base_url": mockPulse.URL})
	rp, err := http.Post(hubTS.URL+"/api/v1/modules/register", "application/json", bytes.NewReader(regPulse))
	if err != nil || rp.StatusCode != http.StatusOK {
		t.Fatalf("register pulse failed: %v", err)
	}
	rp.Body.Close()

	noFollowClient := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	r302, err := noFollowClient.Get(hubTS.URL + "/r/abc123")
	if err != nil || r302.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 from /r/abc123 proxy, got err=%v status=%v", err, r302)
	}
	if loc := r302.Header.Get("Location"); !strings.Contains(loc, "utm_source=xiaohongshu") {
		t.Fatalf("unexpected 302 Location: %q", loc)
	}
	r302.Body.Close()
}

func TestHubCoreOptionalTokenAuth(t *testing.T) {
	hub, err := NewHubServerWithToken(t.TempDir(), "s3cr3t-hub-token")
	if err != nil {
		t.Fatalf("NewHubServerWithToken failed: %v", err)
	}
	ts := httptest.NewServer(hub.Handler())
	defer ts.Close()

	// Unauthenticated POST /mcp must be rejected with 401
	mcpBody := bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	r401, err := http.Post(ts.URL+"/mcp", "application/json", mcpBody)
	if err != nil || r401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got err=%v status=%v", err, r401)
	}
	r401.Body.Close()

	// Authenticated POST /mcp with Bearer token must succeed with 200
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer s3cr3t-hub-token")
	r200, err := http.DefaultClient.Do(req)
	if err != nil || r200.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with Bearer token, got err=%v status=%v", err, r200)
	}
	r200.Body.Close()
}

func TestHubCoreRoleWorkspacesAndRBAC(t *testing.T) {
	hub, err := NewHubServer(t.TempDir())
	if err != nil {
		t.Fatalf("NewHubServer failed: %v", err)
	}
	ts := httptest.NewServer(hub.Handler())
	defer ts.Close()

	// 1. Default workspace_switch mode lists all 7 role workspaces starting with full "all" perspective
	catResp, err := http.Get(ts.URL + "/api/v1/workspaces/catalog")
	if err != nil || catResp.StatusCode != http.StatusOK {
		t.Fatalf("workspaces/catalog failed: err=%v status=%v", err, catResp)
	}
	var catData map[string]interface{}
	_ = json.NewDecoder(catResp.Body).Decode(&catData)
	catResp.Body.Close()
	wsList := catData["workspaces"].([]interface{})
	if len(wsList) != 7 {
		t.Fatalf("expected 7 role workspaces (all + 6 roles), got %d", len(wsList))
	}
	firstWS := wsList[0].(map[string]interface{})
	if firstWS["id"] != "all" || len(firstWS["nav_items"].([]interface{})) < 18 {
		t.Fatalf("expected first workspace to be full 'all' view with >=18 items, got id=%v items=%d", firstWS["id"], len(firstWS["nav_items"].([]interface{})))
	}

	// 2. Lockout guard: enabling rbac_enforced without an admin account must fail with 400
	badMode, _ := http.Post(ts.URL+"/api/v1/rbac/mode", "application/json", bytes.NewReader([]byte(`{"auth_mode":"rbac_enforced"}`)))
	if badMode.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 lockout protection, got %d", badMode.StatusCode)
	}
	badMode.Body.Close()

	// 3. Create admin, sales, and content users
	for _, u := range []string{
		`{"username":"boss","display_name":"老板","role":"admin","password":"BossPassword123"}`,
		`{"username":"alice","display_name":"销售小王","role":"sales","password":"SalesPassword123"}`,
		`{"username":"bob","display_name":"运营小李","role":"content","password":"ContentPassword123"}`,
	} {
		ur, err := http.Post(ts.URL+"/api/v1/rbac/users", "application/json", bytes.NewReader([]byte(u)))
		if err != nil || ur.StatusCode != http.StatusOK {
			t.Fatalf("upsert user failed: err=%v status=%v", err, ur)
		}
		ur.Body.Close()
	}

	// Ensure password hashes never leak in /api/v1/rbac/state
	stResp, _ := http.Get(ts.URL + "/api/v1/rbac/state")
	stBytes, _ := io.ReadAll(stResp.Body)
	stResp.Body.Close()
	if strings.Contains(string(stBytes), "hash_hex") || strings.Contains(string(stBytes), "salt_hex") || strings.Contains(string(stBytes), "BossPassword") {
		t.Fatalf("RBAC state leaked sensitive fields!")
	}

	// 4. Enable rbac_enforced mode
	enResp, _ := http.Post(ts.URL+"/api/v1/rbac/mode", "application/json", bytes.NewReader([]byte(`{"auth_mode":"rbac_enforced"}`)))
	if enResp.StatusCode != http.StatusOK {
		t.Fatalf("enable rbac_enforced failed: %d", enResp.StatusCode)
	}
	enResp.Body.Close()

	// Unauthenticated overview must be rejected with 401
	unauth, _ := http.Get(ts.URL + "/api/v1/overview")
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated under rbac_enforced, got %d", unauth.StatusCode)
	}
	unauth.Body.Close()

	// Helper to login and obtain session cookie
	loginAs := func(uname, pw string) *http.Cookie {
		lr, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json", bytes.NewReader([]byte(`{"username":"`+uname+`","password":"`+pw+`"}`)))
		if err != nil || lr.StatusCode != http.StatusOK {
			t.Fatalf("login %s failed: err=%v status=%v", uname, err, lr)
		}
		defer lr.Body.Close()
		for _, c := range lr.Cookies() {
			if c.Name == SessionCookieKey {
				return c
			}
		}
		t.Fatalf("missing session cookie for %s", uname)
		return nil
	}

	// 5. Sales role enforcement: allowed own workspace, blocked from admin workspace, secret config, and composer writes
	salesCookie := loginAs("alice", "SalesPassword123")
	doWithCookie := func(method, path string, ck *http.Cookie) int {
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(ck)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request %s %s failed: %v", method, path, err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := doWithCookie(http.MethodGet, "/api/v1/workspaces/sales", salesCookie); code != http.StatusOK {
		t.Fatalf("sales own workspace expected 200, got %d", code)
	}
	if code := doWithCookie(http.MethodGet, "/api/v1/workspaces/admin", salesCookie); code != http.StatusForbidden {
		t.Fatalf("sales accessing admin workspace expected 403, got %d", code)
	}
	if code := doWithCookie(http.MethodGet, "/api/v1/workspaces/all", salesCookie); code != http.StatusForbidden {
		t.Fatalf("sales accessing full 'all' workspace expected 403, got %d", code)
	}
	if code := doWithCookie(http.MethodPost, "/m/pulse-analytics/api/v1/collector/config", salesCookie); code != http.StatusForbidden {
		t.Fatalf("sales modifying API keys expected 403, got %d", code)
	}
	if code := doWithCookie(http.MethodPost, "/m/composer/api/v1/contents", salesCookie); code != http.StatusForbidden {
		t.Fatalf("sales writing composer expected 403, got %d", code)
	}

	// 6. Content role blocked from lead deal conversion & API keys
	contentCookie := loginAs("bob", "ContentPassword123")
	if code := doWithCookie(http.MethodPost, "/m/leads-bridge/api/v1/leads/ld_1/convert", contentCookie); code != http.StatusForbidden {
		t.Fatalf("content converting lead expected 403, got %d", code)
	}
	if code := doWithCookie(http.MethodPost, "/m/pulse-analytics/api/v1/collector/config", contentCookie); code != http.StatusForbidden {
		t.Fatalf("content modifying API keys expected 403, got %d", code)
	}

	// 7. Admin has full access and can inspect RBAC state
	adminCookie := loginAs("boss", "BossPassword123")
	if code := doWithCookie(http.MethodGet, "/api/v1/rbac/state", adminCookie); code != http.StatusOK {
		t.Fatalf("admin rbac state expected 200, got %d", code)
	}
	// Sales blocked from ntfy test push
	if code := doWithCookie(http.MethodPost, "/api/v1/ecosystem/ntfy-test", salesCookie); code != http.StatusForbidden {
		t.Fatalf("sales triggering ntfy-test expected 403, got %d", code)
	}
}

func TestEcosystemStatusAndBrandSVG(t *testing.T) {
	hub, err := NewHubServer(t.TempDir())
	if err != nil {
		t.Fatalf("NewHubServer failed: %v", err)
	}
	ts := httptest.NewServer(hub.Handler())
	defer ts.Close()

	// 1. /health reports v3.0.0 with mcg_core v1.1.0
	hr, err := http.Get(ts.URL + "/health")
	if err != nil || hr.StatusCode != http.StatusOK {
		t.Fatalf("health failed: err=%v", err)
	}
	var hd map[string]interface{}
	_ = json.NewDecoder(hr.Body).Decode(&hd)
	hr.Body.Close()
	if hd["version"] != "3.0.0" || hd["mcg_core"] != "1.1.0" {
		t.Fatalf("expected version 3.0.0 / mcg_core 1.1.0, got %v / %v", hd["version"], hd["mcg_core"])
	}

	// 2. /favicon.svg, /favicon.ico & /via54-helm.svg serve authentic via54Helm optical helm SVG
	for _, p := range []string{"/favicon.svg", "/favicon.ico", "/via54-helm.svg"} {
		r, err := http.Get(ts.URL + p)
		if err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("brand icon %s failed: err=%v status=%v", p, err, r)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if !strings.Contains(string(b), "helmBg") {
			t.Fatalf("brand icon %s did not return canonical via54Helm SVG", p)
		}
	}

	// 3. /api/v1/ecosystem/status returns all 9 via54 ecosystem integrations
	er, err := http.Get(ts.URL + "/api/v1/ecosystem/status")
	if err != nil || er.StatusCode != http.StatusOK {
		t.Fatalf("ecosystem status failed: err=%v status=%v", err, er)
	}
	var ed map[string]interface{}
	_ = json.NewDecoder(er.Body).Decode(&ed)
	er.Body.Close()
	if int(ed["total"].(float64)) < 9 {
		t.Fatalf("expected >=9 ecosystem integrations, got %+v", ed)
	}
}

func TestMultiBrandIsolationAnd30DayHistory(t *testing.T) {
	hub, err := NewHubServer(t.TempDir())
	if err != nil {
		t.Fatalf("NewHubServer failed: %v", err)
	}
	now := time.Now().UTC()
	d20 := now.AddDate(0, 0, -20).Format(time.RFC3339)
	d5 := now.AddDate(0, 0, -5).Format(time.RFC3339)

	_, _ = hub.PublishEvent(AttributionEvent{
		Source: "composer", Type: "content.ready", Time: d20,
		Canonical: CanonicalIDs{BrandID: "nova_ev_global", CampaignID: "cmp_nova_2026", ContentID: "cnt_nova_1"},
		Data:      map[string]interface{}{"title": "NovaEV Global Export"},
	})
	_, _ = hub.PublishEvent(AttributionEvent{
		Source: "pulse-analytics", Type: "engagement.synced", Time: d20,
		Canonical: CanonicalIDs{BrandID: "nova_ev_global", CampaignID: "cmp_nova_2026", ContentID: "cnt_nova_1"},
		Data:      map[string]interface{}{"platform": "youtube", "delta_views": float64(12000), "delta_likes": float64(500)},
	})
	_, _ = hub.PublishEvent(AttributionEvent{
		Source: "composer", Type: "content.ready", Time: d5,
		Canonical: CanonicalIDs{BrandID: "crest_fin_cn", CampaignID: "cmp_crest_2026", ContentID: "cnt_crest_1"},
		Data:      map[string]interface{}{"title": "Crest Wealth 2026 投教"},
	})
	_, _ = hub.PublishEvent(AttributionEvent{
		Source: "leads-bridge", Type: "deal.converted", Time: d5,
		Canonical: CanonicalIDs{BrandID: "crest_fin_cn", CampaignID: "cmp_crest_2026", ContentID: "cnt_crest_1"},
		Data:      map[string]interface{}{"amount_rmb": float64(50000)},
	})

	ts := httptest.NewServer(hub.Handler())
	defer ts.Close()

	// Verify /api/v1/brands lists both brands
	br, err := http.Get(ts.URL + "/api/v1/brands")
	if err != nil || br.StatusCode != http.StatusOK {
		t.Fatalf("brands endpoint failed: err=%v", err)
	}
	var bd map[string]interface{}
	_ = json.NewDecoder(br.Body).Decode(&bd)
	br.Body.Close()
	if int(bd["count"].(float64)) < 2 {
		t.Fatalf("expected >=2 registered brands, got %+v", bd)
	}
	activeWithEvents := 0
	for _, raw := range bd["brands"].([]interface{}) {
		if m, ok := raw.(map[string]interface{}); ok && m["has_events"] == true {
			activeWithEvents++
		}
	}
	if activeWithEvents != 2 {
		t.Fatalf("expected 2 brands with has_events=true, got %d", activeWithEvents)
	}

	// Verify 30d overview filtered to nova_ev_global excludes crest_fin_cn revenue
	ovResp, _ := http.Get(ts.URL + "/api/v1/overview?days=30&brand_id=nova_ev_global")
	var ov map[string]interface{}
	_ = json.NewDecoder(ovResp.Body).Decode(&ov)
	ovResp.Body.Close()
	kpis := ov["kpis"].(map[string]interface{})
	if int(kpis["platform_views"].(float64)) != 12000 || kpis["revenue_rmb"].(float64) != 0 {
		t.Fatalf("expected isolated BYD views=12000 rev=0, got %+v", kpis)
	}
	if len(ov["series"].([]interface{})) != 30 {
		t.Fatalf("expected 30 daily buckets, got %d", len(ov["series"].([]interface{})))
	}

	// Verify /api/v1/analytics/multidim supports brand + channel filtering & cross-brand comparison
	mdResp, err := http.Get(ts.URL + "/api/v1/analytics/multidim?days=30&brand_id=nova_ev_global&channel=youtube")
	if err != nil || mdResp.StatusCode != http.StatusOK {
		t.Fatalf("multidim analytics failed: err=%v status=%v", err, mdResp)
	}
	var md map[string]interface{}
	_ = json.NewDecoder(mdResp.Body).Decode(&md)
	mdResp.Body.Close()
	mdKPIs := md["kpis"].(map[string]interface{})
	if int(mdKPIs["platform_views"].(float64)) != 12000 || mdKPIs["revenue_rmb"].(float64) != 0 {
		t.Fatalf("expected multidim BYD+youtube views=12000 rev=0, got %+v", mdKPIs)
	}
	if len(md["brand_comparison"].([]interface{})) != 2 {
		t.Fatalf("expected 2 brands in brand_comparison, got %+v", md["brand_comparison"])
	}
	if len(md["available_channels"].([]interface{})) < 1 {
		t.Fatalf("expected available_channels populated, got %+v", md["available_channels"])
	}
}

func TestBrandCRUDMultiBrandRBACAndOpsAutomation(t *testing.T) {
	hub, err := NewHubServer(t.TempDir())
	if err != nil {
		t.Fatalf("NewHubServer failed: %v", err)
	}
	ts := httptest.NewServer(hub.Handler())
	defer ts.Close()

	// 1. Create custom brand space via POST /api/v1/brands
	bBody := `{"brand_id":"coffee_lab_cn","name":"咖啡实验室 国内","region":"cn","category":"新消费","industry_focus":"promotion","compliance_pack":"general","official_domain":"https://coffee.example.com","aliases":["咖啡实验室","coffeelab"],"competitors":["三顿半","永璞"],"default_price_rmb":129,"default_budget_rmb":80000}`
	resp, err := http.Post(ts.URL+"/api/v1/brands", "application/json", strings.NewReader(bBody))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create brand failed: err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	// 2. Verify empty custom brand immediately appears in GET /api/v1/brands
	gr, _ := http.Get(ts.URL + "/api/v1/brands")
	var bl struct {
		Brands []map[string]interface{} `json:"brands"`
	}
	_ = json.NewDecoder(gr.Body).Decode(&bl)
	gr.Body.Close()
	found := false
	for _, b := range bl.Brands {
		if b["brand_id"] == "coffee_lab_cn" && b["name"] == "咖啡实验室 国内" {
			found = true
		}
	}
	if !found {
		t.Fatalf("newly created brand space not listed in /api/v1/brands")
	}

	// 3. Scheduler + Backup + Audit log + Executive Report
	sr, _ := http.Post(ts.URL+"/api/v1/ops/scheduler/daily_data_backup/run", "application/json", strings.NewReader("{}"))
	if sr.StatusCode != http.StatusOK {
		t.Fatalf("backup scheduler run failed: %d", sr.StatusCode)
	}
	sr.Body.Close()

	ar, _ := http.Get(ts.URL + "/api/v1/ops/audit-log?limit=20")
	var al struct {
		Count int `json:"count"`
	}
	_ = json.NewDecoder(ar.Body).Decode(&al)
	ar.Body.Close()
	if al.Count < 2 {
		t.Fatalf("expected >=2 audit log entries, got %d", al.Count)
	}

	rr, _ := http.Get(ts.URL + "/api/v1/reports/executive?brand_id=coffee_lab_cn&days=30&format=md")
	rb, _ := io.ReadAll(rr.Body)
	rr.Body.Close()
	if rr.StatusCode != http.StatusOK || !strings.Contains(string(rb), "咖啡实验室 国内") {
		t.Fatalf("executive report missing custom brand name: status=%d", rr.StatusCode)
	}

	// 4. Delete custom brand space cleanly
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/brands/coffee_lab_cn", nil)
	dr, _ := http.DefaultClient.Do(delReq)
	if dr.StatusCode != http.StatusOK {
		t.Fatalf("delete brand failed: %d", dr.StatusCode)
	}
	dr.Body.Close()
}

func TestV3LLMGatewayDataIOOpenAPIAndVisualReport(t *testing.T) {
	hub, err := NewHubServer(t.TempDir())
	if err != nil {
		t.Fatalf("NewHubServer failed: %v", err)
	}
	ts := httptest.NewServer(hub.Handler())
	defer ts.Close()

	// 1. OpenAPI 3.1.0 spec
	oResp, err := http.Get(ts.URL + "/api/v1/openapi.json")
	if err != nil || oResp.StatusCode != http.StatusOK {
		t.Fatalf("openapi failed: err=%v status=%v", err, oResp)
	}
	var spec map[string]interface{}
	_ = json.NewDecoder(oResp.Body).Decode(&spec)
	oResp.Body.Close()
	if spec["openapi"] != "3.1.0" {
		t.Fatalf("expected openapi 3.1.0, got %v", spec["openapi"])
	}

	// 2. LLM Gateway config masking + deterministic self-test
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/llm/config", strings.NewReader(`{"provider":"deepseek","base_url":"https://api.deepseek.com/v1","model":"deepseek-chat","api_key":"sk-secret1234567890abcd","enabled":false}`))
	putReq.Header.Set("Content-Type", "application/json")
	pr, err := http.DefaultClient.Do(putReq)
	if err != nil || pr.StatusCode != http.StatusOK {
		t.Fatalf("llm config update failed: err=%v status=%v", err, pr)
	}
	var cfgRes map[string]interface{}
	_ = json.NewDecoder(pr.Body).Decode(&cfgRes)
	pr.Body.Close()
	cfg := cfgRes["config"].(map[string]interface{})
	if cfg["has_api_key"] != true || strings.Contains(fmt.Sprint(cfg["api_key_masked"]), "secret1234") {
		t.Fatalf("expected masked api key, got %+v", cfg)
	}
	testResp, _ := http.Post(ts.URL+"/api/v1/llm/test", "application/json", strings.NewReader("{}"))
	var testRes map[string]interface{}
	_ = json.NewDecoder(testResp.Body).Decode(&testRes)
	testResp.Body.Close()
	if testRes["ok"] != true {
		t.Fatalf("expected deterministic llm test ok, got %+v", testRes)
	}

	// 3. Bulk CSV import for brands + Full JSON Export + Recent Events
	csvBody := "brand_id,name,region,category,industry_focus,compliance_pack,official_domain,aliases,competitors,default_price_rmb,default_budget_rmb\nmatcha_cn,宇治抹茶实验室 国内,cn,新消费,promotion,general,https://matcha.example.com,抹茶实验室|matcha,三顿半|奈雪,89,50000\n"
	impJSON, _ := json.Marshal(map[string]interface{}{"target": "brands", "format": "csv", "data": csvBody})
	ir, err := http.Post(ts.URL+"/api/v1/io/import", "application/json", bytes.NewReader(impJSON))
	if err != nil || ir.StatusCode != http.StatusOK {
		t.Fatalf("bulk brand CSV import failed: err=%v status=%v", err, ir)
	}
	var impOut map[string]interface{}
	_ = json.NewDecoder(ir.Body).Decode(&impOut)
	ir.Body.Close()
	if int(impOut["imported"].(float64)) != 1 {
		t.Fatalf("expected 1 brand imported, got %+v", impOut)
	}

	// 4. Visual HTML Executive Report renders SVG charts & action plan (not raw <pre> markdown)
	repResp, _ := http.Get(ts.URL + "/api/v1/reports/executive?brand_id=matcha_cn&days=30&format=html")
	repBytes, _ := io.ReadAll(repResp.Body)
	repResp.Body.Close()
	repStr := string(repBytes)
	if repResp.StatusCode != http.StatusOK || !strings.Contains(repStr, "宇治抹茶实验室 国内") || !strings.Contains(repStr, "下 7 天经营与 GEO 优先行动清单") || strings.Contains(repStr, "<pre>") {
		t.Fatalf("expected visual HTML executive report, got status=%d len=%d", repResp.StatusCode, len(repStr))
	}

	// 5. Recent events endpoint + Export bundle
	evR, _ := http.Get(ts.URL + "/api/v1/events/recent?limit=20")
	if evR.StatusCode != http.StatusOK {
		t.Fatalf("recent events failed: %d", evR.StatusCode)
	}
	evR.Body.Close()

	exR, _ := http.Get(ts.URL + "/api/v1/io/export?brand_id=matcha_cn&days=7")
	var exOut map[string]interface{}
	_ = json.NewDecoder(exR.Body).Decode(&exOut)
	exR.Body.Close()
	if exOut["schema"] != "via54-helm-export/v3.0" {
		t.Fatalf("unexpected export schema: %+v", exOut["schema"])
	}
}

func TestDemoModeSandboxGuard(t *testing.T) {
	t.Setenv("VIA54_DEMO_MODE", "1")
	hub, err := NewHubServer(t.TempDir())
	if err != nil {
		t.Fatalf("NewHubServer failed: %v", err)
	}
	ts := httptest.NewServer(hub.Handler())
	defer ts.Close()

	// 1. /health reports demo_mode=true
	hr, err := http.Get(ts.URL + "/health")
	if err != nil || hr.StatusCode != http.StatusOK {
		t.Fatalf("health failed: %v", err)
	}
	var hd map[string]interface{}
	_ = json.NewDecoder(hr.Body).Decode(&hd)
	hr.Body.Close()
	if hd["demo_mode"] != true {
		t.Fatalf("expected demo_mode=true, got %+v", hd)
	}

	// 2. Interactive rule-based copilot POST allowed
	cr, err := http.Post(ts.URL+"/api/v1/llm/complete", "application/json", strings.NewReader(`{"prompt":"总览分析"}`))
	if err != nil || cr.StatusCode != http.StatusOK {
		t.Fatalf("expected llm/complete allowed in demo mode, got err=%v status=%v", err, cr)
	}
	cr.Body.Close()

	// 3. Persistent/admin mutations AND Core-IP/config/backup read probes strictly blocked with 403
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{"POST", "/api/v1/llm/config", `{"mode":"openai_compat","base_url":"http://127.0.0.1:9999"}`},
		{"GET", "/api/v1/llm/config", ``},
		{"POST", "/api/v1/brands", `{"brand_id":"hack_cn","name":"Hacker"}`},
		{"DELETE", "/api/v1/brands/acme_health_cn", ``},
		{"POST", "/api/v1/users", `{"username":"evil","role":"owner","password":"password123"}`},
		{"POST", "/api/v1/io/import", `{"target":"leads","format":"csv","data":"a,b"}`},
		{"GET", "/api/v1/io/export", ``},
		{"GET", "/api/v1/ops/backup/download", ``},
		{"GET", "/api/v1/ops/audit-log", ``},
		{"GET", "/api/v1/ops/scheduler", ``},
		{"GET", "/api/v1/rbac/state", ``},
		{"GET", "/m/mcg-engine/api/v1/weights", ``},
		{"GET", "/m/mcg-engine/api/v1/calibrations", ``},
		{"GET", "/m/geo-lab/api/v1/engines/config", ``},
		{"GET", "/m/pulse-analytics/api/v1/collector/config", ``},
		{"GET", "/m/leads-bridge/api/v1/routing", ``},
		{"GET", "/m/mcg-engine/manifest.json", ``},
		{"GET", "/m/mcg-engine/server.py", ``},
		{"GET", "/m/mcg-engine/../../etc/passwd", ``},
	} {
		req, _ := http.NewRequest(tc.method, ts.URL+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("req %s %s failed: %v", tc.method, tc.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for %s %s in demo mode, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// 4. Register mock private engine & confirm /api/v1/modules + proxied /m/ JSON redacts loopback, weights, paper_ref, kb_anchor
	mockMCG := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		case "/api/v1/platforms":
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"algo_version": "1.0.0",
				"platforms": map[string]interface{}{
					"xiaohongshu": map[string]interface{}{
						"name":           "小红书",
						"owner":          "Xiaohongshu",
						"paper_ref":      "SECRET-PAPER-2026",
						"key_rule":       "SECRET-FORMULA-42",
						"weights":        map[string]float64{"save": 0.45},
						"half_life_days": 14,
					},
				},
			})
		case "/api/v1/drift/status":
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"overall_status": "FRESH",
				"kb_anchor":      "via54-kb#175876",
				"weights_sha256": "deadbeef12345678",
				"slop_lambda":    1.25,
				"base_url":       "http://127.0.0.1:9107",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockMCG.Close()
	if _, err := hub.RegisterModule(mockMCG.URL, &ModuleManifest{
		SchemaVersion: "1.0", ID: "mcg-engine", Name: "MCG", Version: "1.0.0", Category: "algo", Standalone: true, RiskTier: "read_only",
	}); err != nil {
		t.Fatalf("RegisterModule failed: %v", err)
	}

	modResp, err := http.Get(ts.URL + "/api/v1/modules")
	if err != nil || modResp.StatusCode != http.StatusOK {
		t.Fatalf("/api/v1/modules failed: %v", err)
	}
	modBytes, _ := io.ReadAll(modResp.Body)
	modResp.Body.Close()
	if strings.Contains(string(modBytes), "127.0.0.1") || !strings.Contains(string(modBytes), "sandbox://mcg-engine") {
		t.Fatalf("expected /api/v1/modules to redact base_url in demo mode, got: %s", string(modBytes))
	}

	ecoResp, err := http.Get(ts.URL + "/api/v1/ecosystem/status")
	if err != nil || ecoResp.StatusCode != http.StatusOK {
		t.Fatalf("/api/v1/ecosystem/status failed: %v", err)
	}
	ecoBytes, _ := io.ReadAll(ecoResp.Body)
	ecoResp.Body.Close()
	if strings.Contains(string(ecoBytes), "127.0.0.1") {
		t.Fatalf("expected /api/v1/ecosystem/status to hide internal ports, got: %s", string(ecoBytes))
	}

	platResp, err := http.Get(ts.URL + "/m/mcg-engine/api/v1/platforms")
	if err != nil || platResp.StatusCode != http.StatusOK {
		t.Fatalf("/m/mcg-engine/api/v1/platforms failed: %v", err)
	}
	platBytes, _ := io.ReadAll(platResp.Body)
	platResp.Body.Close()
	platStr := string(platBytes)
	if strings.Contains(platStr, "SECRET-PAPER-2026") || strings.Contains(platStr, "SECRET-FORMULA-42") || strings.Contains(platStr, `"weights"`) {
		t.Fatalf("expected platforms response to redact Core IP in demo mode, got: %s", platStr)
	}

	drResp, err := http.Get(ts.URL + "/m/mcg-engine/api/v1/drift/status")
	if err != nil || drResp.StatusCode != http.StatusOK {
		t.Fatalf("/m/mcg-engine/api/v1/drift/status failed: %v", err)
	}
	drBytes, _ := io.ReadAll(drResp.Body)
	drResp.Body.Close()
	drStr := string(drBytes)
	if strings.Contains(drStr, "via54-kb#175876") || strings.Contains(drStr, "deadbeef12345678") || strings.Contains(drStr, "slop_lambda") || strings.Contains(drStr, "127.0.0.1") {
		t.Fatalf("expected drift/status to redact Core IP & loopback in demo mode, got: %s", drStr)
	}

	// 5. Bilingual Executive Report (?lang=en) works cleanly in demo mode without weights_sha256
	enRep, err := http.Get(ts.URL + "/api/v1/reports/executive?days=30&format=html&lang=en")
	if err != nil || enRep.StatusCode != http.StatusOK {
		t.Fatalf("EN executive report failed: err=%v status=%v", err, enRep)
	}
	enBytes, _ := io.ReadAll(enRep.Body)
	enRep.Body.Close()
	enStr := string(enBytes)
	if !strings.Contains(enStr, "Executive Growth &amp; GEO Visual Report") && !strings.Contains(enStr, "Executive Growth & GEO Visual Report") {
		t.Fatalf("expected English report headings, got len=%d", len(enStr))
	}
	if !strings.Contains(enStr, "Next 7-Day Strategic Growth") {
		t.Fatalf("expected English 7-day action plan in EN report")
	}
	if strings.Contains(enStr, "¥") || !strings.Contains(enStr, "$") {
		t.Fatalf("expected English executive report to display USD ($) with zero ¥ symbols")
	}

	// 6. Demo internal loopback sync guard: blocks proxied/unauthenticated requests, allows loopback + token
	t.Setenv("VIA54_DEMO_SYNC_TOKEN", "test_sync_token_0123456789abcdef")
	// 6a. Unauthenticated reload-state -> 403
	unauthReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/internal/reload-state", strings.NewReader("{}"))
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil || unauthResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for unauth internal reload-state, got err=%v status=%v", err, unauthResp)
	}
	unauthResp.Body.Close()
	// 6b. Proxied request WITH token (X-Forwarded-For set) -> MUST STILL BE 403!
	proxReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/internal/reload-state", strings.NewReader("{}"))
	proxReq.Header.Set("X-Via54-Internal-Sync", "test_sync_token_0123456789abcdef")
	proxReq.Header.Set("X-Forwarded-For", "203.0.113.10")
	proxResp, err := http.DefaultClient.Do(proxReq)
	if err != nil || proxResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for proxied internal reload-state, got err=%v status=%v", err, proxResp)
	}
	proxResp.Body.Close()
	// 6c. Direct loopback WITH token -> 200 OK
	okReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/internal/reload-state", strings.NewReader("{}"))
	okReq.Header.Set("X-Via54-Internal-Sync", "test_sync_token_0123456789abcdef")
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil || okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for authorized loopback reload-state, got err=%v status=%v", err, okResp)
	}
	okResp.Body.Close()
}
