package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type LLMProviderPreset struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	BaseURL     string `json:"base_url"`
	DefaultModel string `json:"default_model"`
	NeedsKey    bool   `json:"needs_key"`
	Note        string `json:"note"`
}

type LLMConfig struct {
	Enabled     bool    `json:"enabled"`
	Provider    string  `json:"provider"`
	BaseURL     string  `json:"base_url"`
	Model       string  `json:"model"`
	APIKey      string  `json:"api_key,omitempty"`
	Temperature float64 `json:"temperature"`
	TimeoutSec  int     `json:"timeout_sec"`
	UpdatedAt   string  `json:"updated_at"`
}

type LLMGateway struct {
	mu   sync.RWMutex
	path string
	cfg  LLMConfig
}

var llmProviderPresets = []LLMProviderPreset{
	{ID: "deterministic", Name: "纯本地确定性规则引擎 (零成本离线)", BaseURL: "", DefaultModel: "via54-rules-v1", NeedsKey: false, Note: "默认零外网依赖，14端变体改写与AutoGEO确定性执行"},
	{ID: "deepseek", Name: "DeepSeek API (高性价比中文推理)", BaseURL: "https://api.deepseek.com/v1", DefaultModel: "deepseek-chat", NeedsKey: true, Note: "兼容 OpenAI Chat Completions 协议"},
	{ID: "openai", Name: "OpenAI (GPT-4o / GPT-4.1)", BaseURL: "https://api.openai.com/v1", DefaultModel: "gpt-4o-mini", NeedsKey: true, Note: "支持 JSON Mode 结构化输出"},
	{ID: "gemini", Name: "Google Gemini (OpenAI 兼容接口)", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", DefaultModel: "gemini-2.5-flash", NeedsKey: true, Note: "长上下文与多语言出海文案推荐"},
	{ID: "qwen", Name: "阿里百炼 DashScope (通义千问)", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", DefaultModel: "qwen-plus", NeedsKey: true, Note: "国内电商/医药/金融中文语境优化"},
	{ID: "ollama", Name: "本地 Ollama / vLLM (私有化零外泄)", BaseURL: "http://127.0.0.1:11434/v1", DefaultModel: "qwen2.5:14b", NeedsKey: false, Note: "内网私有大模型推理，API Key 可留空"},
	{ID: "via54_router", Name: "via54-core 本地智能路由", BaseURL: "http://127.0.0.1:8540/v1", DefaultModel: "auto", NeedsKey: false, Note: "自动对接 via54OS 统一模型路由网关"},
}

func NewLLMGateway(dataDir string) *LLMGateway {
	g := &LLMGateway{
		path: filepath.Join(dataDir, "llm_config.json"),
		cfg: LLMConfig{
			Enabled:     false,
			Provider:    "deterministic",
			BaseURL:     "",
			Model:       "via54-rules-v1",
			Temperature: 0.4,
			TimeoutSec:  20,
			UpdatedAt:   time.Now().UTC().Format(time.RFC3339),
		},
	}
	// Seed from environment variables if present and no saved file exists
	if raw, err := os.ReadFile(g.path); err == nil && len(raw) > 0 {
		var saved LLMConfig
		if json.Unmarshal(raw, &saved) == nil && saved.Provider != "" {
			g.cfg = saved
			return g
		}
	}
	if envBase := strings.TrimSpace(os.Getenv("VIA54_LLM_BASE_URL")); envBase != "" {
		g.cfg.Enabled = true
		g.cfg.BaseURL = strings.TrimRight(envBase, "/")
		if strings.Contains(g.cfg.BaseURL, "127.0.0.1") || strings.Contains(g.cfg.BaseURL, "localhost") {
			g.cfg.Provider = "via54_router"
		} else {
			g.cfg.Provider = "openai"
		}
		if envKey := strings.TrimSpace(os.Getenv("VIA54_LLM_API_KEY")); envKey != "" {
			g.cfg.APIKey = envKey
		}
		if envModel := strings.TrimSpace(os.Getenv("VIA54_LLM_MODEL")); envModel != "" {
			g.cfg.Model = envModel
		} else {
			if models := discoverModels(g.cfg.BaseURL, g.cfg.APIKey); len(models) > 0 {
				g.cfg.Model = models[0]
			} else {
				g.cfg.Model = "gpt-4o-mini"
			}
		}
	}
	return g
}

func discoverModels(baseURL, apiKey string) []string {
	if strings.TrimSpace(baseURL) == "" {
		return nil
	}
	endpoint := strings.TrimRight(baseURL, "/") + "/models"
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&out); err != nil {
		return nil
	}
	ids := make([]string, 0, len(out.Data))
	for _, d := range out.Data {
		if strings.TrimSpace(d.ID) != "" {
			ids = append(ids, strings.TrimSpace(d.ID))
		}
	}
	return ids
}

func maskSecretKey(k string) string {
	k = strings.TrimSpace(k)
	if k == "" {
		return ""
	}
	if len(k) <= 8 {
		return "****"
	}
	return k[:4] + "••••" + k[len(k)-4:]
}

func (g *LLMGateway) PublicState() map[string]interface{} {
	g.mu.RLock()
	c := g.cfg
	g.mu.RUnlock()
	mode := "deterministic_rules"
	if c.Enabled && c.Provider != "deterministic" && strings.TrimSpace(c.BaseURL) != "" {
		mode = "llm_gateway_active"
	}
	return map[string]interface{}{
		"enabled":        c.Enabled,
		"provider":       c.Provider,
		"base_url":       c.BaseURL,
		"model":          c.Model,
		"temperature":    c.Temperature,
		"timeout_sec":    c.TimeoutSec,
		"has_api_key":    strings.TrimSpace(c.APIKey) != "",
		"api_key_masked": maskSecretKey(c.APIKey),
		"active_mode":    mode,
		"updated_at":     c.UpdatedAt,
		"presets":        llmProviderPresets,
	}
}

type LLMConfigPatch struct {
	Enabled     *bool    `json:"enabled"`
	Provider    string   `json:"provider"`
	BaseURL     string   `json:"base_url"`
	Model       string   `json:"model"`
	APIKey      string   `json:"api_key"`
	ClearKey    bool     `json:"clear_key"`
	Temperature *float64 `json:"temperature"`
	TimeoutSec  *int     `json:"timeout_sec"`
}

func (g *LLMGateway) Update(p LLMConfigPatch) (map[string]interface{}, error) {
	g.mu.Lock()
	c := g.cfg
	if p.Provider != "" {
		c.Provider = strings.TrimSpace(p.Provider)
	}
	if p.Enabled != nil {
		c.Enabled = *p.Enabled
	}
	if c.Provider == "deterministic" {
		c.Enabled = false
	}
	if p.BaseURL != "" || c.Provider == "deterministic" {
		c.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	}
	if p.Model != "" {
		c.Model = strings.TrimSpace(p.Model)
	}
	if p.ClearKey {
		c.APIKey = ""
	} else if strings.TrimSpace(p.APIKey) != "" {
		c.APIKey = strings.TrimSpace(p.APIKey)
	}
	if p.Temperature != nil {
		t := *p.Temperature
		if t < 0 {
			t = 0
		}
		if t > 1.5 {
			t = 1.5
		}
		c.Temperature = t
	}
	if p.TimeoutSec != nil && *p.TimeoutSec >= 3 && *p.TimeoutSec <= 120 {
		c.TimeoutSec = *p.TimeoutSec
	}
	if c.TimeoutSec <= 0 {
		c.TimeoutSec = 20
	}
	c.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	g.cfg = c
	raw, _ := json.MarshalIndent(c, "", "  ")
	err := os.WriteFile(g.path, raw, 0o600)
	g.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return g.PublicState(), nil
}

func (g *LLMGateway) Complete(systemPrompt, userPrompt string, maxTokens int, jsonMode bool) map[string]interface{} {
	g.mu.RLock()
	c := g.cfg
	g.mu.RUnlock()

	t0 := time.Now()
	if !c.Enabled || c.Provider == "deterministic" || strings.TrimSpace(c.BaseURL) == "" {
		return map[string]interface{}{
			"ok":         false,
			"mode":       "deterministic_fallback",
			"provider":   c.Provider,
			"model":      c.Model,
			"latency_ms": 0,
			"message":    "当前处于纯本地确定性规则引擎模式（未启用外部大模型），已自动回退本地规则执行。",
		}
	}
	if maxTokens <= 0 || maxTokens > 4096 {
		maxTokens = 800
	}
	msgs := make([]map[string]string, 0, 2)
	if strings.TrimSpace(systemPrompt) != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": systemPrompt})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": userPrompt})
	reqBody := map[string]interface{}{
		"model":       c.Model,
		"messages":    msgs,
		"temperature": c.Temperature,
		"max_tokens":  maxTokens,
	}
	if jsonMode {
		reqBody["response_format"] = map[string]string{"type": "json_object"}
	}
	b, _ := json.Marshal(reqBody)
	endpoint := strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return map[string]interface{}{"ok": false, "mode": "llm_error", "error": err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(c.APIKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))
	}
	timeout := time.Duration(c.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	latMs := time.Since(t0).Milliseconds()
	if err != nil {
		return map[string]interface{}{
			"ok":         false,
			"mode":       "llm_error",
			"provider":   c.Provider,
			"model":      c.Model,
			"latency_ms": latMs,
			"error":      err.Error(),
		}
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(bodyBytes))
		if len(msg) > 280 {
			msg = msg[:280]
		}
		return map[string]interface{}{
			"ok":         false,
			"mode":       "llm_http_error",
			"status":     resp.StatusCode,
			"provider":   c.Provider,
			"model":      c.Model,
			"latency_ms": latMs,
			"error":      fmt.Sprintf("HTTP %d: %s", resp.StatusCode, msg),
		}
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil || len(parsed.Choices) == 0 {
		return map[string]interface{}{
			"ok":         false,
			"mode":       "llm_parse_error",
			"provider":   c.Provider,
			"model":      c.Model,
			"latency_ms": latMs,
			"error":      errors.New("上游返回缺少 choices[0].message.content").Error(),
		}
	}
	return map[string]interface{}{
		"ok":         true,
		"mode":       "llm_gateway",
		"provider":   c.Provider,
		"model":      c.Model,
		"latency_ms": latMs,
		"content":    parsed.Choices[0].Message.Content,
	}
}

func (g *LLMGateway) TestConnection() map[string]interface{} {
	g.mu.RLock()
	c := g.cfg
	g.mu.RUnlock()
	if !c.Enabled || c.Provider == "deterministic" || strings.TrimSpace(c.BaseURL) == "" {
		return map[string]interface{}{
			"ok":            true,
			"mode":          "deterministic_rules",
			"provider":      "deterministic",
			"model":         "via54-rules-v1",
			"latency_ms":    1,
			"reply_preview": "确定性本地规则引擎自检通过（零成本离线运行；如需大模型增强，请选择预设并填入 Base URL / API Key）。",
		}
	}
	// Auto-heal placeholder model name if upstream /models exposes real models
	if c.Model == "" || c.Model == "via54-rules-v1" || c.Model == "auto" {
		if models := discoverModels(c.BaseURL, c.APIKey); len(models) > 0 {
			g.mu.Lock()
			g.cfg.Model = models[0]
			g.mu.Unlock()
		}
	}
	res := g.Complete("You are a connectivity check probe.", "Reply with exactly: OK", 16, false)
	if ok, _ := res["ok"].(bool); ok {
		txt := strings.TrimSpace(fmt.Sprint(res["content"]))
		if len(txt) > 80 {
			txt = txt[:80]
		}
		res["reply_preview"] = txt
		return res
	}
	// If /chat/completions returned model error, retry once with first model discovered from /models
	if models := discoverModels(c.BaseURL, c.APIKey); len(models) > 0 {
		res["available_models"] = models
		if models[0] != c.Model {
			g.mu.Lock()
			g.cfg.Model = models[0]
			g.mu.Unlock()
			retry := g.Complete("You are a connectivity check probe.", "Reply with exactly: OK", 16, false)
			retry["available_models"] = models
			if ok, _ := retry["ok"].(bool); ok {
				txt := strings.TrimSpace(fmt.Sprint(retry["content"]))
				if len(txt) > 80 {
					txt = txt[:80]
				}
				retry["reply_preview"] = txt
				return retry
			}
		}
	}
	return res
}
