package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/kenote/opsbox/internal/store"
)

// hostExport 是主机导出的 JSON 结构；密码默认不导出，显式加 secrets=1 才带明文。
type hostExport struct {
	App        string           `json:"app"`
	Version    int              `json:"version"`
	ExportedAt int64            `json:"exportedAt"`
	Hosts      []hostExportItem `json:"hosts"`
}

type hostExportItem struct {
	Alias       string `json:"alias"`
	IP          string `json:"ip"`
	Port        int    `json:"port"`
	Protocol    string `json:"protocol"`
	Username    string `json:"username"`
	AuthType    string `json:"authType"`
	Group       string `json:"group,omitempty"`
	KeyFinger   string `json:"keyFingerprint,omitempty"`
	KeyName     string `json:"keyName,omitempty"`
	HostKeyFP   string `json:"hostKeyFp,omitempty"`
	Password    string `json:"password,omitempty"`
	NeedsSecret bool   `json:"needsSecret,omitempty"`
	Source      string `json:"source,omitempty"`
}

func (s *Server) exportHosts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	hosts, err := s.Store.ListHosts(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	keys, _ := s.Store.ListKeys(ctx)
	keyByID := map[string]store.SSHKey{}
	for _, k := range keys {
		keyByID[k.ID] = k
	}
	want := map[string]bool{}
	for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			want[id] = true
		}
	}
	withSecrets := r.URL.Query().Get("secrets") == "1"
	out := hostExport{App: "opsbox", Version: 1, ExportedAt: nowUnix(), Hosts: []hostExportItem{}}
	for _, h := range hosts {
		if len(want) > 0 && !want[h.ID] {
			continue
		}
		it := hostExportItem{
			Alias: h.Alias, IP: h.IP, Port: h.Port, Protocol: h.Protocol,
			Username: h.Username, AuthType: h.AuthType, Group: h.Group,
			HostKeyFP: h.HostKeyFP,
		}
		if h.Protocol == "" {
			it.Protocol = "ssh"
		}
		if h.AuthType == "key" {
			if k, ok := keyByID[h.KeyID]; ok {
				it.KeyFinger = k.Fingerprint
				it.KeyName = filepath.Base(k.Path)
			}
			it.NeedsSecret = true
		}
		if h.AuthType == "password" {
			if withSecrets {
				if pw, err := s.Store.Decrypt(h.PasswordEnc); err == nil {
					it.Password = pw
				}
			}
			if it.Password == "" {
				it.NeedsSecret = true
			}
		}
		out.Hosts = append(out.Hosts, it)
	}
	name := "opsbox-hosts-" + fmt.Sprintf("%d", out.ExportedAt) + ".json"
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	writeJSON(w, http.StatusOK, out)
}

type hostImportReq struct {
	Hosts []hostExportItem `json:"hosts"`
}

func (s *Server) importHosts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	var req hostImportReq
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "导入文件格式不正确: "+err.Error())
		return
	}
	if len(req.Hosts) == 0 {
		writeErr(w, http.StatusBadRequest, "文件里没有主机")
		return
	}
	if len(req.Hosts) > 1000 {
		writeErr(w, http.StatusBadRequest, "一次最多导入 1000 台主机")
		return
	}
	existing, _ := s.Store.ListHosts(ctx)
	seen := map[string]bool{}
	for _, h := range existing {
		seen[hostKey(h.IP, h.Port)] = true
	}
	keys, _ := s.Store.ListKeys(ctx)
	keyByFP := map[string]store.SSHKey{}
	for _, k := range keys {
		keyByFP[k.Fingerprint] = k
	}
	imported, skipped := 0, 0
	var warnings []string
	for i, it := range req.Hosts {
		it.Alias = strings.TrimSpace(it.Alias)
		it.IP = strings.TrimSpace(it.IP)
		if it.IP == "" {
			skipped++
			warnings = append(warnings, fmt.Sprintf("第 %d 项缺少 IP，已跳过", i+1))
			continue
		}
		if it.Alias == "" {
			it.Alias = it.IP
		}
		if it.Protocol != "ftp" && it.Protocol != "ftps" {
			it.Protocol = "ssh"
		}
		if it.Port <= 0 || it.Port > 65535 {
			if it.Protocol == "ssh" {
				it.Port = 22
			} else {
				it.Port = 21
			}
		}
		if seen[hostKey(it.IP, it.Port)] {
			skipped++
			continue
		}
		h := store.Host{
			Alias: it.Alias, IP: it.IP, Port: it.Port, Protocol: it.Protocol,
			Username: it.Username, HostKeyFP: it.HostKeyFP, Group: it.Group,
		}
		if h.Username == "" {
			if it.Protocol == "ssh" {
				h.Username = "root"
			} else {
				h.Username = "anonymous"
			}
		}
		if it.Protocol != "ssh" {
			h.AuthType = "password"
			if it.Password == "" {
				warnings = append(warnings, fmt.Sprintf("%s（%s）需要补填 FTP 密码", it.Alias, it.IP))
			} else if enc, err := s.Store.Encrypt(it.Password); err == nil {
				h.PasswordEnc = enc
			}
		} else if it.AuthType == "password" {
			h.AuthType = "password"
			if it.Password == "" {
				warnings = append(warnings, fmt.Sprintf("%s（%s）需要补填密码", it.Alias, it.IP))
			} else if enc, err := s.Store.Encrypt(it.Password); err == nil {
				h.PasswordEnc = enc
			}
		} else {
			h.AuthType = "key"
			if it.KeyFinger != "" {
				if k, ok := keyByFP[it.KeyFinger]; ok {
					h.KeyID = k.ID
				}
			}
			if h.KeyID == "" {
				warnings = append(warnings, fmt.Sprintf("%s（%s）未匹配到私钥（%s），请导入后补选", it.Alias, it.IP, it.KeyName))
			}
		}
		if err := s.Store.CreateHost(ctx, &h); err != nil {
			skipped++
			if strings.Contains(err.Error(), "UNIQUE") {
				warnings = append(warnings, fmt.Sprintf("%s: %s:%d 已存在", it.Alias, it.IP, it.Port))
			} else {
				warnings = append(warnings, fmt.Sprintf("%s 导入失败: %v", it.Alias, err))
			}
			continue
		}
		seen[hostKey(it.IP, it.Port)] = true
		imported++
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"imported": imported, "skipped": skipped, "warnings": warnings,
	})
}

func hostKey(ip string, port int) string {
	return strings.ToLower(strings.TrimSpace(ip)) + ":" + fmt.Sprint(port)
}

func nowUnix() int64 {
	return time.Now().Unix()
}
