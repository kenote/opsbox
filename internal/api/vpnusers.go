package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/packages"
)

func vpnUserViews(users []packages.VPNUser) []map[string]any {
	out := make([]map[string]any, 0, len(users))
	for _, u := range users {
		out = append(out, map[string]any{"username": u.Username})
	}
	return out
}

// vpnUsers：GET /api/deployments/{id}/vpn/users
func (s *Server) vpnUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.Deploy.VPNUsers(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": vpnUserViews(users)})
}

// vpnConfig：POST /api/deployments/{id}/vpn/config
func (s *Server) vpnConfig(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	cfg, err := s.Deploy.VPNConfig(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	dep, err := s.Store.GetDeployment(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "部署记录不存在")
		return
	}
	host, err := s.Store.GetHost(r.Context(), dep.HostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"server": host.IP,
		"psk":    cfg.PSK,
		"users":  cfg.Users,
		"net":    cfg.Net,
		"pool":   cfg.Pool,
		"local":  cfg.Local,
	})
}

// saveVPNUsers：PUT /api/deployments/{id}/vpn/users
func (s *Server) saveVPNUsers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Users      []packages.VPNUser `json:"users"`
		Passphrase string             `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	id := chi.URLParam(r, "id")
	current, err := s.Deploy.VPNUsers(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	oldPass := map[string]string{}
	for _, u := range current {
		oldPass[u.Username] = u.Password
	}
	for i := range req.Users {
		if strings.TrimSpace(req.Users[i].Password) == "" {
			req.Users[i].Password = oldPass[req.Users[i].Username]
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if err := s.Deploy.SyncVPNUsers(ctx, id, req.Users, req.Passphrase); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	users, _ := s.Deploy.VPNUsers(r.Context(), id)
	s.log(r.Context(), "vpn.users.save", "deployment", id, "VPN 用户已更新", "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"users": vpnUserViews(users)})
}
