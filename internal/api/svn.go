package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/deploy"
)

// svnInfo：GET /api/deployments/{id}/svn?repo=xxx
func (s *Server) svnInfo(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	repo := strings.TrimSpace(r.URL.Query().Get("repo"))
	pp := r.URL.Query().Get("passphrase")
	repos, err := s.Deploy.SVNRepos(r.Context(), id, pp)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if repo == "" {
		repo = "repo"
	}
	users, err := s.Deploy.SVNUsers(r.Context(), id, repo, pp)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	views := make([]map[string]any, 0, len(users))
	for _, u := range users {
		views = append(views, map[string]any{"username": u.Username})
	}
	writeJSON(w, http.StatusOK, map[string]any{"repos": repos, "repo": repo, "users": views})
}

// saveSVNUsers：PUT /api/deployments/{id}/svn/users
func (s *Server) saveSVNUsers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Repo       string           `json:"repo"`
		Users      []deploy.SVNUser `json:"users"`
		Passphrase string           `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Deploy.SaveSVNUsers(r.Context(), chi.URLParam(r, "id"), req.Repo, req.Users, req.Passphrase); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// createSVNRepo：POST /api/deployments/{id}/svn/repos
func (s *Server) createSVNRepo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name       string `json:"name"`
		From       string `json:"from"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Deploy.CreateSVNRepo(r.Context(), chi.URLParam(r, "id"), strings.TrimSpace(req.Name), req.From, req.Passphrase); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// deleteSVNRepo：DELETE /api/deployments/{id}/svn/repos?name=xxx
func (s *Server) deleteSVNRepo(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	pp := r.URL.Query().Get("passphrase")
	if err := s.Deploy.DeleteSVNRepo(r.Context(), chi.URLParam(r, "id"), name, pp); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
