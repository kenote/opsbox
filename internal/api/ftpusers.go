package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/packages"
)

func ftpUserViews(users []packages.FTPUser) []map[string]any {
	out := make([]map[string]any, 0, len(users))
	for _, u := range users {
		out = append(out, map[string]any{"username": u.Username, "folder": u.Folder})
	}
	return out
}

// ftpUsers：GET /api/deployments/{id}/ftp/users
func (s *Server) ftpUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.Deploy.FTPUsers(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": ftpUserViews(users)})
}

// saveFTPUsers：PUT /api/deployments/{id}/ftp/users
func (s *Server) saveFTPUsers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Users      []packages.FTPUser `json:"users"`
		Passphrase string             `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	id := chi.URLParam(r, "id")
	current, err := s.Deploy.FTPUsers(r.Context(), id)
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
	if err := s.Deploy.SyncFTPUsers(ctx, id, req.Users, req.Passphrase); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	users, _ := s.Deploy.FTPUsers(r.Context(), id)
	s.log(r.Context(), "ftp.users.save", "deployment", id, "FTP 用户已更新", "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"users": ftpUserViews(users)})
}
