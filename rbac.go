package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	AuthModeSwitch   = "workspace_switch"
	AuthModeEnforced = "rbac_enforced"
	SessionCookieKey = "via54_session"
)

var ValidRoles = map[string]string{
	"all":       "全量总控视角（全部信息）",
	"executive": "老板 / 增长一号位",
	"content":   "内容与社媒运营",
	"ecommerce": "电商增长运营",
	"seo_geo":   "SEO / GEO 分析师",
	"sales":     "销售与商务",
	"admin":     "系统与连接中心",
}

func isPrivilegedRole(role string) bool {
	return role == "all" || role == "admin" || role == "executive"
}

type RBACUser struct {
	Username      string   `json:"username"`
	DisplayName   string   `json:"display_name"`
	Role          string   `json:"role"`
	AllowedBrands []string `json:"allowed_brands,omitempty"`
	Enabled       bool     `json:"enabled"`
	SaltHex       string   `json:"salt_hex"`
	HashHex       string   `json:"hash_hex"`
	CreatedAt     string   `json:"created_at"`
}

type PublicUser struct {
	Username      string   `json:"username"`
	DisplayName   string   `json:"display_name"`
	Role          string   `json:"role"`
	RoleLabel     string   `json:"role_label"`
	AllowedBrands []string `json:"allowed_brands,omitempty"`
	Enabled       bool     `json:"enabled"`
	CreatedAt     string   `json:"created_at"`
}

type RBACPersistedState struct {
	AuthMode      string      `json:"auth_mode"`
	SigningSecret string      `json:"signing_secret"`
	Users         []*RBACUser `json:"users"`
}

type RBACStore struct {
	mu            sync.RWMutex
	filePath      string
	authMode      string
	signingSecret []byte
	users         map[string]*RBACUser
}

func NewRBACStore(dataDir string) (*RBACStore, error) {
	st := &RBACStore{
		filePath: filepath.Join(dataDir, "rbac.json"),
		authMode: AuthModeSwitch,
		users:    make(map[string]*RBACUser),
	}
	if raw, err := os.ReadFile(st.filePath); err == nil {
		var p RBACPersistedState
		if jErr := json.Unmarshal(raw, &p); jErr == nil {
			if p.AuthMode == AuthModeEnforced || p.AuthMode == AuthModeSwitch {
				st.authMode = p.AuthMode
			}
			if sec, hErr := hex.DecodeString(p.SigningSecret); hErr == nil && len(sec) >= 16 {
				st.signingSecret = sec
			}
			for _, u := range p.Users {
				if u != nil && u.Username != "" {
					st.users[strings.ToLower(u.Username)] = u
				}
			}
		}
	}
	if len(st.signingSecret) < 32 {
		sec := make([]byte, 32)
		if _, err := rand.Read(sec); err != nil {
			return nil, err
		}
		st.signingSecret = sec
		_ = st.saveLocked()
	}
	return st, nil
}

func (s *RBACStore) saveLocked() error {
	list := make([]*RBACUser, 0, len(s.users))
	for _, u := range s.users {
		list = append(list, u)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Username < list[j].Username })
	p := RBACPersistedState{
		AuthMode:      s.authMode,
		SigningSecret: hex.EncodeToString(s.signingSecret),
		Users:         list,
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

// RFC 2898 PBKDF2-HMAC-SHA256 using Go stdlib only (zero external deps).
func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := func(key, data []byte) []byte {
		mac := hmac.New(sha256.New, key)
		mac.Write(data)
		return mac.Sum(nil)
	}
	hashLen := 32
	numBlocks := (keyLen + hashLen - 1) / hashLen
	var out []byte
	for block := 1; block <= numBlocks; block++ {
		buf := make([]byte, len(salt)+4)
		copy(buf, salt)
		buf[len(salt)] = byte(block >> 24)
		buf[len(salt)+1] = byte(block >> 16)
		buf[len(salt)+2] = byte(block >> 8)
		buf[len(salt)+3] = byte(block)
		u := prf(password, buf)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iter; i++ {
			u = prf(password, u)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

func hashPassword(password string) (saltHex, hashHex string, err error) {
	salt := make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return "", "", err
	}
	dk := pbkdf2SHA256([]byte(password), salt, 60000, 32)
	return hex.EncodeToString(salt), hex.EncodeToString(dk), nil
}

func verifyPassword(password, saltHex, hashHex string) bool {
	salt, err := hex.DecodeString(saltHex)
	if err != nil {
		return false
	}
	want, err := hex.DecodeString(hashHex)
	if err != nil || len(want) == 0 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, 60000, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func (s *RBACStore) AuthMode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.authMode
}

func (s *RBACStore) SetAuthMode(mode string) error {
	if mode != AuthModeSwitch && mode != AuthModeEnforced {
		return errors.New("mode must be workspace_switch or rbac_enforced")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if mode == AuthModeEnforced {
		hasAdmin := false
		for _, u := range s.users {
			if u.Enabled && isPrivilegedRole(u.Role) && u.HashHex != "" {
				hasAdmin = true
				break
			}
		}
		if !hasAdmin {
			return errors.New("开启团队强鉴权前，请先创建至少 1 个启用中的「老板/管理员」账号并设置密码，防止锁定")
		}
	}
	s.authMode = mode
	return s.saveLocked()
}

func (s *RBACStore) UpsertUser(username, displayName, role, password string, enabled bool) (*PublicUser, error) {
	return s.UpsertUserWithBrands(username, displayName, role, password, enabled, nil)
}

func (s *RBACStore) UpsertUserWithBrands(username, displayName, role, password string, enabled bool, allowedBrands []string) (*PublicUser, error) {
	uname := strings.ToLower(strings.TrimSpace(username))
	if len(uname) < 2 || len(uname) > 40 {
		return nil, errors.New("用户名长度需在 2–40 字符之间")
	}
	if _, ok := ValidRoles[role]; !ok {
		return nil, fmt.Errorf("无效角色 %q", role)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, exists := s.users[uname]
	if !exists && len(strings.TrimSpace(password)) < 6 {
		return nil, errors.New("新成员密码长度至少 6 位")
	}
	u := &RBACUser{
		Username:      uname,
		DisplayName:   strings.TrimSpace(displayName),
		Role:          role,
		AllowedBrands: cleanStringList(allowedBrands),
		Enabled:       enabled,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	if u.DisplayName == "" {
		u.DisplayName = uname
	}
	if exists {
		u.SaltHex = existing.SaltHex
		u.HashHex = existing.HashHex
		u.CreatedAt = existing.CreatedAt
		if allowedBrands == nil {
			u.AllowedBrands = existing.AllowedBrands
		}
	}
	if strings.TrimSpace(password) != "" {
		if len(strings.TrimSpace(password)) < 6 {
			return nil, errors.New("密码长度至少 6 位")
		}
		saltHex, hashHex, err := hashPassword(password)
		if err != nil {
			return nil, err
		}
		u.SaltHex = saltHex
		u.HashHex = hashHex
	}
	// Safety check: prevent disabling the last active admin while rbac_enforced
	if s.authMode == AuthModeEnforced && (!u.Enabled || !isPrivilegedRole(u.Role)) {
		otherAdmin := false
		for k, ou := range s.users {
			if k != uname && ou.Enabled && isPrivilegedRole(ou.Role) {
				otherAdmin = true
				break
			}
		}
		if !otherAdmin {
			return nil, errors.New("团队强鉴权模式下必须保留至少 1 个活跃的老板/管理员账号")
		}
	}
	s.users[uname] = u
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	pub := toPublicUser(u)
	return &pub, nil
}

func (s *RBACStore) DeleteUser(username string) error {
	uname := strings.ToLower(strings.TrimSpace(username))
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[uname]; !ok {
		return errors.New("成员不存在")
	}
	if s.authMode == AuthModeEnforced {
		otherAdmin := false
		for k, ou := range s.users {
			if k != uname && ou.Enabled && isPrivilegedRole(ou.Role) {
				otherAdmin = true
				break
			}
		}
		if !otherAdmin {
			return errors.New("团队强鉴权模式下不能删除最后一个老板/管理员账号")
		}
	}
	delete(s.users, uname)
	return s.saveLocked()
}

func (s *RBACStore) ListUsers() []PublicUser {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PublicUser, 0, len(s.users))
	for _, u := range s.users {
		out = append(out, toPublicUser(u))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out
}

func (s *RBACStore) Authenticate(username, password string) (*PublicUser, string, error) {
	uname := strings.ToLower(strings.TrimSpace(username))
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[uname]
	if !ok || !u.Enabled || !verifyPassword(password, u.SaltHex, u.HashHex) {
		return nil, "", errors.New("用户名或密码错误，或账号已停用")
	}
	tok := s.issueSessionTokenLocked(u.Username, u.Role)
	pub := toPublicUser(u)
	return &pub, tok, nil
}

func (s *RBACStore) issueSessionTokenLocked(username, role string) string {
	exp := time.Now().UTC().Add(7 * 24 * time.Hour).Unix()
	payload := fmt.Sprintf("%s|%s|%d", username, role, exp)
	mac := hmac.New(sha256.New, s.signingSecret)
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	raw := payload + "|" + sig
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func (s *RBACStore) VerifySessionToken(token string) (*PublicUser, bool) {
	if strings.TrimSpace(token) == "" {
		return nil, false
	}
	dec, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(token))
	if err != nil {
		return nil, false
	}
	parts := strings.Split(string(dec), "|")
	if len(parts) != 4 {
		return nil, false
	}
	uname, role, expStr, sigHex := parts[0], parts[1], parts[2], parts[3]
	var exp int64
	if _, err := fmt.Sscanf(expStr, "%d", &exp); err != nil || time.Now().UTC().Unix() > exp {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	payload := fmt.Sprintf("%s|%s|%s", uname, role, expStr)
	mac := hmac.New(sha256.New, s.signingSecret)
	mac.Write([]byte(payload))
	expected := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(sigHex), []byte(expected)) != 1 {
		return nil, false
	}
	u, ok := s.users[strings.ToLower(uname)]
	if !ok || !u.Enabled {
		return nil, false
	}
	pub := toPublicUser(u)
	return &pub, true
}

func toPublicUser(u *RBACUser) PublicUser {
	return PublicUser{
		Username:      u.Username,
		DisplayName:   u.DisplayName,
		Role:          u.Role,
		RoleLabel:     ValidRoles[u.Role],
		AllowedBrands: u.AllowedBrands,
		Enabled:       u.Enabled,
		CreatedAt:     u.CreatedAt,
	}
}

func UserAllowsBrand(user *PublicUser, brandID string) bool {
	if user == nil || isPrivilegedRole(user.Role) || len(user.AllowedBrands) == 0 {
		return true
	}
	bid := strings.TrimSpace(brandID)
	if bid == "" || bid == "all" {
		return false
	}
	for _, b := range user.AllowedBrands {
		if strings.EqualFold(strings.TrimSpace(b), bid) {
			return true
		}
	}
	return false
}

// Public routes that external visitors, sites, shortlinks, and webhooks must always reach.
func IsPublicBypassPath(method, path string) bool {
	if path == "/" || path == "/index.html" || path == "/favicon.ico" || path == "/favicon.svg" || path == "/via54-omnihub.svg" || path == "/health" || path == "/omni-ui.css" || path == "/omni-charts.js" {
		return true
	}
	if strings.HasPrefix(path, "/r/") || strings.HasPrefix(path, "/api/v1/auth/") {
		return true
	}
	if strings.HasSuffix(path, "/omni-ui.css") || strings.HasSuffix(path, "/omni-charts.js") || strings.HasSuffix(path, "/world-map-data.json") || strings.HasSuffix(path, "/via54-omnihub.svg") {
		return true
	}
	if path == "/m/pulse-analytics/pulse.js" || path == "/m/leads-bridge/lead-form.js" {
		return true
	}
	if method == http.MethodPost && (path == "/m/pulse-analytics/api/v1/collect" ||
		path == "/m/pulse-analytics/api/v1/ecom/event" ||
		strings.HasPrefix(path, "/m/pulse-analytics/api/v1/webhooks/") ||
		path == "/m/leads-bridge/api/v1/leads" ||
		strings.HasPrefix(path, "/m/leads-bridge/api/v1/webhooks/") ||
		path == "/api/v1/events") {
		return true
	}
	if method == http.MethodGet && strings.HasPrefix(path, "/m/pulse-analytics/api/v1/webhooks/") {
		return true
	}
	return false
}

// Server-side Role-Based Access Control Matrix.
func RoleAllowsRequest(role, method, path string) (bool, string) {
	if isPrivilegedRole(role) {
		return true, ""
	}
	isWrite := method == http.MethodPost || method == http.MethodPut || method == http.MethodDelete || method == http.MethodPatch

	// Secret keys, TikHub config, AI engine API keys, modules registry, RBAC config -> admin / executive / all ONLY
	if strings.HasPrefix(path, "/m/pulse-analytics/api/v1/collector/config") ||
		strings.HasPrefix(path, "/m/pulse-analytics/api/v1/collector/tikhub") ||
		strings.HasPrefix(path, "/m/geo-lab/api/v1/engines/config") {
		return false, fmt.Sprintf("权限不足：角色 [%s] 不可查看或修改外挂、AI 引擎或官方 API 密钥（仅老板/管理员）", role)
	}
	if strings.HasPrefix(path, "/api/v1/rbac/") || strings.HasPrefix(path, "/api/v1/ecosystem/ntfy-test") || (strings.HasPrefix(path, "/api/v1/modules") && isWrite) || (strings.HasPrefix(path, "/api/v1/brands") && isWrite) || (strings.HasPrefix(path, "/api/v1/llm/config") && isWrite) || (strings.HasPrefix(path, "/api/v1/ops/") && (isWrite || strings.Contains(path, "backup"))) || (strings.HasPrefix(path, "/m/mcg-engine/api/v1/weights") && isWrite) || (strings.HasPrefix(path, "/m/leads-bridge/api/v1/routing/") && isWrite) {
		return false, fmt.Sprintf("权限不足：角色 [%s] 不可修改系统权限、品牌空间、大模型网关、算法热权重、备份/调度或模块配置（仅老板/管理员）", role)
	}

	// Lead conversion (financial deal recording) -> sales / executive / admin ONLY
	if isWrite && strings.HasPrefix(path, "/m/leads-bridge/api/v1/leads/") && strings.HasSuffix(path, "/convert") {
		if role != "sales" {
			return false, fmt.Sprintf("权限不足：角色 [%s] 不可录入成交金额（仅销售/老板/管理员）", role)
		}
	}

	// Composer & Dispatch writes -> content / ecommerce / executive / admin
	if isWrite && (strings.HasPrefix(path, "/m/composer/") || strings.HasPrefix(path, "/m/dispatch/")) {
		if role != "content" && role != "ecommerce" {
			return false, fmt.Sprintf("权限不足：角色 [%s] 无权编辑草稿或发起渠道分发", role)
		}
	}

	// GEO Lab writes -> seo_geo / ecommerce / executive / admin
	if isWrite && strings.HasPrefix(path, "/m/geo-lab/") {
		if role != "seo_geo" && role != "ecommerce" && role != "content" {
			return false, fmt.Sprintf("权限不足：角色 [%s] 无权执行 SEO/GEO 诊断写入操作", role)
		}
	}

	// E-Commerce seller ingest -> ecommerce / executive / admin
	if isWrite && strings.HasPrefix(path, "/m/pulse-analytics/api/v1/ecom/") {
		if role != "ecommerce" {
			return false, fmt.Sprintf("权限不足：角色 [%s] 无权修改电商漏斗或卖家数据", role)
		}
	}

	return true, ""
}

func RBACPermissionMatrix() []map[string]interface{} {
	return []map[string]interface{}{
		{"capability": "全域经营驾驶舱与归因总账", "executive": "读写", "content": "只读", "ecommerce": "只读", "seo_geo": "只读", "sales": "只读", "admin": "读写"},
		{"capability": "内容创作、14 端预览与社媒分发", "executive": "读写", "content": "读写", "ecommerce": "店铺/商详", "seo_geo": "只读", "sales": "禁止", "admin": "读写"},
		{"capability": "全电商漏斗、商详 SEO/GEO 与卖家同步", "executive": "读写", "content": "只读", "ecommerce": "读写", "seo_geo": "体检读写", "sales": "只读", "admin": "读写"},
		{"capability": "网站访客地图、21-Bot 与 11 天衰减", "executive": "读写", "content": "只读", "ecommerce": "商详 GEO", "seo_geo": "读写", "sales": "只读", "admin": "读写"},
		{"capability": "客户线索跟进与成交金额录入", "executive": "读写", "content": "只看评论", "ecommerce": "电商客诉", "seo_geo": "禁止", "sales": "读写", "admin": "读写"},
		{"capability": "TikHub 外挂、14 项 API 密钥与 RBAC/模块", "executive": "读写", "content": "禁止 (403)", "ecommerce": "禁止 (403)", "seo_geo": "禁止 (403)", "sales": "禁止 (403)", "admin": "读写"},
	}
}

type AuthContext struct {
	AuthMode       string      `json:"auth_mode"`
	Authenticated  bool        `json:"authenticated"`
	User           *PublicUser `json:"user,omitempty"`
	EffectiveRole  string      `json:"effective_role"`
	RoleLabel      string      `json:"role_label"`
	CanSwitchRoles bool        `json:"can_switch_roles"`
}

func (h *HubServer) ResolveAuthContext(r *http.Request) AuthContext {
	mode := h.rbac.AuthMode()
	// Check session cookie first
	if ck, err := r.Cookie(SessionCookieKey); err == nil && ck.Value != "" {
		if user, ok := h.rbac.VerifySessionToken(ck.Value); ok {
			canSwitch := isPrivilegedRole(user.Role)
			effRole := user.Role
			if canSwitch {
				if reqRole := strings.TrimSpace(r.Header.Get("X-Via54-Role")); reqRole != "" {
					if _, valid := ValidRoles[reqRole]; valid {
						effRole = reqRole
					}
				}
			}
			return AuthContext{
				AuthMode:       mode,
				Authenticated:  true,
				User:           user,
				EffectiveRole:  effRole,
				RoleLabel:      ValidRoles[effRole],
				CanSwitchRoles: canSwitch,
			}
		}
	}
	// Check Hub API bearer token (maps to admin)
	if h.apiToken != "" && h.checkAuthorized(r) {
		effRole := "admin"
		if reqRole := strings.TrimSpace(r.Header.Get("X-Via54-Role")); reqRole != "" {
			if _, valid := ValidRoles[reqRole]; valid {
				effRole = reqRole
			}
		}
		return AuthContext{
			AuthMode:       mode,
			Authenticated:  true,
			User:           &PublicUser{Username: "api-token", DisplayName: "API Admin", Role: "admin", RoleLabel: ValidRoles["admin"], Enabled: true},
			EffectiveRole:  effRole,
			RoleLabel:      ValidRoles[effRole],
			CanSwitchRoles: true,
		}
	}

	if mode == AuthModeEnforced {
		return AuthContext{
			AuthMode:       mode,
			Authenticated:  false,
			EffectiveRole:  "",
			RoleLabel:      "未登录",
			CanSwitchRoles: false,
		}
	}

	// Default workspace_switch mode: allow switching seamlessly on trusted LAN (starts in full all-in-one view)
	effRole := "all"
	if reqRole := strings.TrimSpace(r.Header.Get("X-Via54-Role")); reqRole != "" {
		if _, valid := ValidRoles[reqRole]; valid {
			effRole = reqRole
		}
	} else if ck, err := r.Cookie("via54_role"); err == nil {
		if _, valid := ValidRoles[ck.Value]; valid {
			effRole = ck.Value
		}
	}
	return AuthContext{
		AuthMode:       mode,
		Authenticated:  true,
		EffectiveRole:  effRole,
		RoleLabel:      ValidRoles[effRole],
		CanSwitchRoles: true,
	}
}

// EnforceRBAC returns (allowed, statusCode, errMsg).
func (h *HubServer) EnforceRBAC(r *http.Request) (bool, int, string) {
	if IsPublicBypassPath(r.Method, r.URL.Path) {
		return true, http.StatusOK, ""
	}
	ctx := h.ResolveAuthContext(r)
	if ctx.AuthMode == AuthModeEnforced {
		if !ctx.Authenticated {
			return false, http.StatusUnauthorized, "团队强鉴权已开启，请先登录后访问"
		}
		// Logged-in user: enforce their real bound role (not spoofed header)
		realRole := ctx.EffectiveRole
		if ctx.User != nil && !isPrivilegedRole(ctx.User.Role) {
			realRole = ctx.User.Role
		}
		if ok, msg := RoleAllowsRequest(realRole, r.Method, r.URL.Path); !ok {
			return false, http.StatusForbidden, msg
		}
		// Brand-level data isolation for brand-scoped team members
		if ctx.User != nil && len(ctx.User.AllowedBrands) > 0 && !isPrivilegedRole(ctx.User.Role) {
			reqBrand := strings.TrimSpace(r.URL.Query().Get("brand_id"))
			if reqBrand != "" && reqBrand != "all" && !UserAllowsBrand(ctx.User, reqBrand) {
				return false, http.StatusForbidden, fmt.Sprintf("品牌空间隔离拦截：成员 [%s] 未被授权访问品牌空间 [%s]", ctx.User.Username, reqBrand)
			}
		}
		return true, http.StatusOK, ""
	}

	// In workspace_switch mode, only enforce strict role denials if explicitly requested via header (role sandbox/tests)
	if r.Header.Get("X-Via54-Enforce-Role") == "1" {
		if ok, msg := RoleAllowsRequest(ctx.EffectiveRole, r.Method, r.URL.Path); !ok {
			return false, http.StatusForbidden, msg
		}
	}
	return true, http.StatusOK, ""
}
