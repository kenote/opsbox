package api

import (
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// composePort 从 compose 内容里推断应用端口：优先取服务的 target 端口。
func composePort(compose string) int {
	var doc struct {
		Services map[string]struct {
			Ports []any `yaml:"ports"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(compose), &doc); err != nil {
		return 0
	}
	for _, svc := range doc.Services {
		for _, p := range svc.Ports {
			switch v := p.(type) {
			case int:
				return v
			case string:
				parts := strings.Split(v, ":")
				last := strings.TrimSuffix(parts[len(parts)-1], "/tcp")
				last = strings.TrimSuffix(last, "/udp")
				if n, err := strconv.Atoi(last); err == nil && n > 0 && n < 65536 {
					return n
				}
			case map[string]any:
				if t, ok := v["target"].(int); ok && t > 0 {
					return t
				}
				if ts, ok := v["target"].(string); ok {
					if n, err := strconv.Atoi(ts); err == nil && n > 0 {
						return n
					}
				}
			}
		}
	}
	return 0
}
