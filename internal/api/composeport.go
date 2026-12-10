package api

import (
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type portCand struct {
	target int
	proto  string
	loop   bool // 绑定 127.0.0.1 的发布端口（通常是 Web 面板）
}

// composePort 从 compose 内容里推断应用端口：优先 TCP、优先 127.0.0.1 绑定，其次 UDP。
func composePort(compose string) int {
	var doc struct {
		Services map[string]struct {
			Ports []any `yaml:"ports"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(compose), &doc); err != nil {
		return 0
	}
	var cands []portCand
	for _, svc := range doc.Services {
		for _, p := range svc.Ports {
			cands = append(cands, portCandidates(p)...)
		}
	}
	best := func(match func(portCand) bool) int {
		for _, c := range cands {
			if match(c) && c.target > 0 && c.target < 65536 {
				return c.target
			}
		}
		return 0
	}
	if n := best(func(c portCand) bool { return c.proto != "udp" && c.loop }); n > 0 {
		return n
	}
	if n := best(func(c portCand) bool { return c.proto != "udp" }); n > 0 {
		return n
	}
	if n := best(func(c portCand) bool { return true }); n > 0 {
		return n
	}
	return 0
}

func portCandidates(p any) []portCand {
	switch v := p.(type) {
	case int:
		return []portCand{{target: v}}
	case string:
		host := ""
		proto := "tcp"
		spec := v
		if i := strings.LastIndex(spec, "/"); i >= 0 {
			proto = strings.ToLower(spec[i+1:])
			spec = spec[:i]
		}
		parts := strings.Split(spec, ":")
		if len(parts) >= 2 {
			host = parts[len(parts)-2]
		}
		last := parts[len(parts)-1]
		n, err := strconv.Atoi(last)
		if err != nil {
			return nil
		}
		return []portCand{{target: n, proto: proto, loop: host == "127.0.0.1"}}
	case map[string]any:
		var c portCand
		c.proto = "tcp"
		if s, ok := v["protocol"].(string); ok {
			c.proto = strings.ToLower(s)
		}
		if ip, ok := v["host_ip"].(string); ok {
			c.loop = ip == "127.0.0.1"
		}
		switch t := v["target"].(type) {
		case int:
			c.target = t
		case string:
			c.target, _ = strconv.Atoi(t)
		}
		return []portCand{c}
	}
	return nil
}

// composeVersion 从 compose 的镜像里取版本（tag），如 ghcr.io/x/y:v1.2.3 → v1.2.3。
func composeVersion(compose string) string {
	var doc struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(compose), &doc); err != nil {
		return ""
	}
	for _, svc := range doc.Services {
		img := strings.TrimSpace(svc.Image)
		if img == "" {
			continue
		}
		if i := strings.Index(img, "@"); i >= 0 {
			img = img[:i]
		}
		if i := strings.LastIndex(img, ":"); i >= 0 && i > strings.LastIndex(img, "/") {
			return img[i+1:]
		}
	}
	return ""
}
