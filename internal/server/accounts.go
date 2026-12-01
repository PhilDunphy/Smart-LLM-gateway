package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/PhilDunphy/Smart-LLM-gateway/internal/config"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/router"
	"github.com/PhilDunphy/Smart-LLM-gateway/internal/tenant"
)

// info is public: the web UI uses it to show which models are live and
// whether self-service signup is open. No secrets in here.
func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	type prov struct {
		Name      string   `json:"name"`
		Tier      string   `json:"tier"`
		Model     string   `json:"model"`
		Tasks     []string `json:"tasks"`
		KeyName   string   `json:"key_name,omitempty"` // send your own as X-Provider-Key-<key_name>
		ServerKey bool     `json:"server_key"`         // false = only works with your own key
	}
	ps := []prov{}
	for _, p := range s.cfg.Providers {
		ps = append(ps, prov{p.Name, p.Tier, p.Model, p.Tasks, p.KeyName(), !p.NoServerKey})
	}
	writeJSON(w, 200, map[string]any{
		"signup_enabled": s.cfg.SignupCode != "",
		"providers":      ps,
		"tasks":          router.Tasks,
		"free_tier": map[string]any{
			"requests_per_minute": s.cfg.FreeTier.RequestsPerMinute,
			"daily_tokens":        s.cfg.FreeTier.DailyTokenBudget,
		},
	})
}

// signup lets someone with the invite code create their own API key with
// free-tier limits. The invite code keeps random bots from draining the
// provider quotas; signups are also rate-limited per IP.
func (s *Server) signup(w http.ResponseWriter, r *http.Request) {
	if s.cfg.SignupCode == "" {
		writeErr(w, 404, "not_found", "signup is disabled on this gateway")
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" { // behind Render/Fly proxy
		ip = strings.TrimSpace(strings.Split(fwd, ",")[0])
	}
	if ok, _, err := s.limiter.Allow(r.Context(), "signup:"+ip, 5, 3); err == nil && !ok {
		writeErr(w, 429, "rate_limited", "too many signups from this address, try later")
		return
	}
	var body struct {
		Name       string `json:"name"`
		InviteCode string `json:"invite_code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeErr(w, 400, "invalid_request", "need name and invite_code")
		return
	}
	if subtle.ConstantTimeCompare([]byte(body.InviteCode), []byte(s.cfg.SignupCode)) != 1 {
		writeErr(w, 403, "invalid_invite", "wrong invite code")
		return
	}
	s.createTenant(w, r, body.Name, s.cfg.FreeTier, "signup")
}

func (s *Server) createTenant(w http.ResponseWriter, r *http.Request, name string, limits config.Tenant, source string) {
	key, err := s.tenants.Create(r.Context(), name, limits, source)
	switch {
	case errors.Is(err, tenant.ErrExists):
		writeErr(w, 409, "name_taken", err.Error())
	case errors.Is(err, tenant.ErrBadName):
		writeErr(w, 400, "invalid_name", err.Error())
	case err != nil:
		s.log.Error("create tenant", "err", err)
		writeErr(w, 500, "internal_error", "could not create key")
	default:
		s.log.Info("tenant created", "name", name, "source", source)
		writeJSON(w, 201, map[string]any{
			"name": name, "api_key": key,
			"requests_per_minute": limits.RequestsPerMinute, "daily_token_budget": limits.DailyTokenBudget,
			"note": "Save this key now. It is shown only once.",
		})
	}
}

func (s *Server) isAdmin(w http.ResponseWriter, r *http.Request) bool {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if s.cfg.AdminToken == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.AdminToken)) != 1 {
		writeErr(w, 401, "unauthorized", "admin token required")
		return false
	}
	return true
}

func (s *Server) adminCreate(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(w, r) {
		return
	}
	var t config.Tenant
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&t); err != nil {
		writeErr(w, 400, "invalid_request", "body: {name, requests_per_minute, burst, daily_token_budget, priority}")
		return
	}
	if t.RequestsPerMinute == 0 {
		t.RequestsPerMinute, t.Burst = s.cfg.FreeTier.RequestsPerMinute, s.cfg.FreeTier.Burst
	}
	if t.DailyTokenBudget == 0 {
		t.DailyTokenBudget = s.cfg.FreeTier.DailyTokenBudget
	}
	s.createTenant(w, r, t.Name, t, "admin")
}

func (s *Server) adminList(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(w, r) {
		return
	}
	list, err := s.tenants.List(r.Context())
	if err != nil {
		writeErr(w, 500, "internal_error", err.Error())
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) adminRevoke(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(w, r) {
		return
	}
	ok, err := s.tenants.Revoke(r.Context(), r.PathValue("name"))
	if err != nil {
		writeErr(w, 500, "internal_error", err.Error())
		return
	}
	if !ok {
		writeErr(w, 404, "not_found", "no runtime tenant with that name (file tenants are removed from tenants.json)")
		return
	}
	writeJSON(w, 200, map[string]string{"status": "revoked"})
}
