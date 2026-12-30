package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	reDemoLoopback = regexp.MustCompile(`https?://(127\.0\.0\.1|localhost)(:\d+)?(/[^\s"']*)?`)
	reDemoKBAnchor = regexp.MustCompile(`via54-kb#[A-Za-z0-9_-]+`)
	reDemoUnixHome = regexp.MustCompile(`/home/[A-Za-z0-9_.-]+/[^\s"']*`)
)

// demoBlockedExtensions blocks direct/traversal probes for source, DB, config, or backup files in public demo mode.
var demoBlockedExtensions = []string{
	".py", ".pyc", ".pyo", ".go", ".db", ".sqlite", ".sqlite3", ".sh", ".ps1",
	".env", ".sql", ".toml", ".mod", ".sum", ".wal", ".jsonl", ".bak", ".log",
	".map", ".key", ".pem", ".crt", ".yaml", ".yml",
}

// demoBlockedReadPrefixes blocks admin, ops, config, manifest, and proprietary weight endpoints even on GET.
var demoBlockedReadPrefixes = []string{
	"/api/v1/internal/",
	"/api/v1/ops/",
	"/api/v1/rbac/",
	"/api/v1/users",
	"/api/v1/auth/login",
	"/api/v1/auth/logout",
	"/api/v1/llm/config",
	"/api/v1/io/export",
	"/m/geo-lab/api/v1/engines/config",
	"/m/pulse-analytics/api/v1/collector/config",
	"/m/leads-bridge/api/v1/routing",
	"/m/mcg-engine/api/v1/weights",
	"/m/mcg-engine/api/v1/calibrations",
}

// demoDropKeys are completely removed from proxied JSON responses when VIA54_DEMO_MODE=1.
var demoDropKeys = map[string]bool{
	"slop_lambda":        true,
	"custom_slop_terms":  true,
	"geo_weight_note":    true,
	"weights":            true,
	"raw_weights":        true,
	"weights_used":       true,
	"formula":            true,
	"formula_detail":     true,
	"signals":            true,
	"decay_params":       true,
	"slop_lexicon":       true,
	"calibration_params": true,
	"calibration":        true,
	"coupling_weights":   true,
	"thresholds":         true,
	"internal_path":      true,
	"source_file":        true,
	"db_path":            true,
	"api_key":            true,
	"api_key_masked":     true,
	"secret":             true,
	"env_var":            true,
}

// demoRedactValues replaces specific Core-IP metadata values with safe public labels so UI renders cleanly.
var demoRedactValues = map[string]string{
	"kb_anchor":      "via54Lab Protected Core IP",
	"weights_sha256": "demo-protected",
	"paper_ref":      "Commercial Core IP (via54MCG Private)",
	"key_rule":       "Protected in Public Demo · Live Scoring Enabled",
	"drift_trigger":  "Protected drift threshold",
}

func demoHasUnsafePath(rawPath string) bool {
	p := strings.ToLower(strings.TrimSpace(rawPath))
	if strings.Contains(p, "..") || strings.Contains(p, "\\") || strings.Contains(p, "\x00") || strings.Contains(p, "/.") {
		return true
	}
	if strings.HasSuffix(p, "/dockerfile") || strings.HasSuffix(p, "/makefile") {
		return true
	}
	if strings.HasPrefix(p, "/m/") && strings.HasSuffix(p, "/manifest.json") {
		return true
	}
	for _, ext := range demoBlockedExtensions {
		if strings.HasSuffix(p, ext) {
			return true
		}
	}
	return false
}

func demoIsBlockedEndpoint(rawPath string) bool {
	p := strings.ToLower(strings.TrimSpace(rawPath))
	for _, pref := range demoBlockedReadPrefixes {
		if p == pref || strings.HasPrefix(p, pref) {
			return true
		}
	}
	return false
}

// isDemoInternalSyncAuthorized permits ONLY direct loopback (127.0.0.1/::1) requests
// carrying the process-local VIA54_DEMO_SYNC_TOKEN with zero reverse-proxy headers.
// Public/Nginx traffic always has X-Forwarded-For or lacks the token and is strictly denied.
func isDemoInternalSyncAuthorized(r *http.Request) bool {
	tok := strings.TrimSpace(os.Getenv("VIA54_DEMO_SYNC_TOKEN"))
	if len(tok) < 24 {
		return false
	}
	if strings.TrimSpace(r.Header.Get("X-Forwarded-For")) != "" || strings.TrimSpace(r.Header.Get("X-Real-IP")) != "" {
		return false
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	if host != "127.0.0.1" && host != "::1" {
		return false
	}
	got := strings.TrimSpace(r.Header.Get("X-Via54-Internal-Sync"))
	return len(got) == len(tok) && subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1
}

func demoSandboxAllow(r *http.Request) bool {
	p := r.URL.Path
	if demoHasUnsafePath(p) {
		return false
	}
	if isDemoInternalSyncAuthorized(r) {
		switch p {
		case "/api/v1/events", "/api/v1/brands", "/api/v1/internal/reload-state", "/api/v1/modules/register":
			return r.Method == http.MethodPost
		}
	}
	if demoIsBlockedEndpoint(p) {
		return false
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	if r.Method != http.MethodPost {
		return false
	}
	// Strict allowlist of read-only / pure compute / simulation / preview endpoints in public demo
	allowed := []string{
		"/api/v1/llm/complete",
		"/mcp",
		"/m/mcg-engine/api/v1/analyze",
		"/m/mcg-engine/api/v1/ab-compare",
		"/m/geo-lab/api/v1/all-eo/evaluate",
		"/m/geo-lab/api/v1/audit/html",
		"/m/geo-lab/api/v1/audit/readiness",
		"/m/geo-lab/api/v1/autogeo/rewrite",
		"/m/geo-lab/api/v1/ecom/audit",
		"/m/geo-lab/api/v1/ecom/jsonld/generate",
		"/m/composer/api/v1/preview/render",
		"/m/composer/api/v1/variants/generate",
		"/m/composer/api/v1/audit/preflight",
		"/m/composer/api/v1/mcg/analyze",
		"/m/composer/api/v1/creative/alchemy",
		"/m/composer/api/v1/visual/prompt",
		"/m/via54-socialroi-pro/api/v1/evaluate",
		"/m/socialroi-pro/api/v1/evaluate",
	}
	for _, a := range allowed {
		if p == a {
			return true
		}
	}
	return false
}

// demoSanitizeModules returns cloned module records with internal loopback URLs & webhook paths redacted.
func demoSanitizeModules(list []*RegisteredModule) []*RegisteredModule {
	out := make([]*RegisteredModule, 0, len(list))
	for _, m := range list {
		if m == nil {
			continue
		}
		cp := *m
		cp.BaseURL = "sandbox://" + m.ID
		if m.Manifest.Events != nil {
			evCp := *m.Manifest.Events
			evCp.WebhookPath = ""
			cp.Manifest.Events = &evCp
		}
		out = append(out, &cp)
	}
	return out
}

// demoEcosystemStatus returns an instant (<1ms) sandbox-safe ecosystem view without probing internal ports.
func demoEcosystemStatus() map[string]interface{} {
	items := []EcosystemIntegration{
		{
			ID: "via54-mcg", Name: "via54MCG Core v1.1", Category: "Core Algorithm Engine",
			Status: "connected", StatusLabel: "Sandbox Active",
			Endpoint: "sandbox://mcg-engine",
			Detail:   "6D media psychology + 14-platform scoring running server-side (weights & calibration protected).",
			UsedIn:   "M1 Studio / M5 GEO / M8 Lab",
		},
		{
			ID: "via54-helm-geo", Name: "via54HelmGEO Suite", Category: "SEO / GEO & E-Com",
			Status: "connected", StatusLabel: "Sandbox Active",
			Endpoint: "sandbox://geo-lab",
			Detail:   "26 AI search engines, 38-Bot crawler matrix, All-EO evaluator & 19-platform Schema audit.",
			UsedIn:   "M5 GEO Lab / Executive Cockpit",
		},
		{
			ID: "via54-socialroi-pro", Name: "via54SocialROIPro Bridge", Category: "ROI & Attribution",
			Status: "builtin_ready", StatusLabel: "Read-Only Active",
			Endpoint: "sandbox://via54-socialroi-pro",
			Detail:   "Strict read-only P10/P50/P90 waterfall and 30-day search spillover calculator.",
			UsedIn:   "Executive / E-Com Workspace",
		},
		{
			ID: "via54-brand", Name: "via54Brand Design System", Category: "Visual & UI Tokens",
			Status: "connected", StatusLabel: "Unified",
			Endpoint: "sandbox://design-tokens",
			Detail:   "Light/Dark dual-mode HIG tokens + instant ZH/EN bilingual switching across all modules.",
			UsedIn:   "M0 Shell + All 7 Modules",
		},
		{
			ID: "via54-private-connectors", Name: "Self-Hosted Connectors (KB / ntfy / CRM / BYOK)", Category: "Private Deployment",
			Status: "offline", StatusLabel: "Private Only",
			Endpoint: "self-hosted",
			Detail:   "Private knowledge base, ntfy webhooks, CRM sync & BYOK LLM keys are enabled in self-hosted deployments.",
			UsedIn:   "Self-Hosted / Enterprise",
		},
	}
	return map[string]interface{}{
		"demo_mode":    true,
		"total":        len(items),
		"ready_count":  4,
		"integrations": items,
		"checked_at":   time.Now().UTC().Format(time.RFC3339),
	}
}

func demoScrubString(s string) string {
	if s == "" {
		return s
	}
	out := reDemoLoopback.ReplaceAllString(s, "sandbox://internal")
	out = reDemoKBAnchor.ReplaceAllString(out, "via54Lab-protected")
	out = reDemoUnixHome.ReplaceAllString(out, "sandbox://protected")
	return out
}

func demoRedactJSON(v interface{}) interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(x))
		for k, val := range x {
			lk := strings.ToLower(k)
			if demoDropKeys[lk] {
				continue
			}
			if repl, ok := demoRedactValues[lk]; ok {
				out[k] = repl
				continue
			}
			if lk == "base_url" {
				if s, ok := val.(string); ok && (strings.Contains(s, "127.0.0.1") || strings.Contains(s, "localhost")) {
					out[k] = "sandbox://internal"
					continue
				}
			}
			out[k] = demoRedactJSON(val)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(x))
		for i, item := range x {
			out[i] = demoRedactJSON(item)
		}
		return out
	case string:
		return demoScrubString(x)
	default:
		return v
	}
}

func demoSanitizeProxyResponse(resp *http.Response) error {
	resp.Header.Del("Server")
	resp.Header.Del("X-Powered-By")
	resp.Header.Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.Contains(ct, "application/json") || resp.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	_ = resp.Body.Close()
	if err != nil {
		resp.Body = io.NopCloser(bytes.NewReader(raw))
		return nil
	}
	var parsed interface{}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		resp.Body = io.NopCloser(bytes.NewReader(raw))
		return nil
	}
	sanitized := demoRedactJSON(parsed)
	encoded, err := json.Marshal(sanitized)
	if err != nil {
		resp.Body = io.NopCloser(bytes.NewReader(raw))
		return nil
	}
	resp.Body = io.NopCloser(bytes.NewReader(encoded))
	resp.ContentLength = int64(len(encoded))
	resp.Header.Set("Content-Length", strconv.Itoa(len(encoded)))
	resp.Header.Del("Content-Encoding")
	return nil
}

func isDemoReadOnlyMCPTool(toolName string) bool {
	switch toolName {
	case "hub__list_modules", "hub__list_contents", "hub__get_attribution",
		"via54-socialroi-pro__social_roi_list_presets", "via54-socialroi-pro__social_roi_evaluate_single",
		"mcg-engine__mcg_evaluate_copy", "geo-lab__geo_audit_html":
		return true
	}
	return false
}
