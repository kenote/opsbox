package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/store"
)

// 地区解析：ipwho.is 免费接口（无需 key）为主，ip-api.com 兜底。
// 只在本地做展示用，失败不影响任何功能。
var geoClient = &http.Client{Timeout: 6 * time.Second}

// zhCountry 把国家/地区代码翻成中文名；未收录时回退英文名。
var zhCountry = map[string]string{
	"HK": "香港", "SG": "新加坡", "JP": "日本", "KR": "韩国", "TW": "台湾",
	"US": "美国", "CA": "加拿大", "GB": "英国", "DE": "德国", "FR": "法国",
	"NL": "荷兰", "RU": "俄罗斯", "IN": "印度", "AU": "澳大利亚", "NZ": "新西兰",
	"MY": "马来西亚", "TH": "泰国", "VN": "越南", "ID": "印度尼西亚", "PH": "菲律宾",
	"TR": "土耳其", "AE": "阿联酋", "SA": "沙特阿拉伯", "IL": "以色列", "BR": "巴西",
	"AR": "阿根廷", "CL": "智利", "MX": "墨西哥", "ZA": "南非", "EG": "埃及",
	"CH": "瑞士", "SE": "瑞典", "NO": "挪威", "DK": "丹麦", "FI": "芬兰",
	"PL": "波兰", "ES": "西班牙", "IT": "意大利", "UA": "乌克兰", "KH": "柬埔寨",
	"MO": "澳门", "MN": "蒙古", "PK": "巴基斯坦", "BD": "孟加拉国", "LK": "斯里兰卡",
	"NP": "尼泊尔", "KZ": "哈萨克斯坦", "IR": "伊朗", "IQ": "伊拉克", "QA": "卡塔尔",
	"CY": "塞浦路斯", "GR": "希腊", "PT": "葡萄牙", "IE": "爱尔兰", "BE": "比利时",
	"AT": "奥地利", "CZ": "捷克", "RO": "罗马尼亚", "HU": "匈牙利", "BG": "保加利亚",
}

func countryName(code, fallback string) string {
	if n, ok := zhCountry[strings.ToUpper(code)]; ok {
		return n
	}
	return fallback
}

func privateIP(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false // 域名交给接口去解析
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
}

type ipwhoResp struct {
	Success     bool   `json:"success"`
	Message     string `json:"message"`
	Country     string `json:"country"`
	CountryCode string `json:"country_code"`
	City        string `json:"city"`
	Region      string `json:"region"`
}

func lookupIPWho(ctx context.Context, ipStr string) (string, string, error) {
	u := "https://ipwho.is/" + url.PathEscape(ipStr) + "?fields=success,message,country,country_code,city,region"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "OpsBox/1.0")
	res, err := geoClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	var g ipwhoResp
	if err := json.NewDecoder(res.Body).Decode(&g); err != nil {
		return "", "", err
	}
	if !g.Success && g.CountryCode == "" {
		msg := strings.ToLower(g.Message)
		if strings.Contains(msg, "reserved") || strings.Contains(msg, "private") || strings.Contains(msg, "invalid") {
			return "内网", "", nil
		}
		if g.Message == "" {
			g.Message = "未查询到地区"
		}
		return "", "", errors.New(g.Message)
	}
	if g.CountryCode == "" && g.Country == "" {
		return "", "", errors.New("未返回地区信息")
	}
	name := g.Country
	if n, ok := zhCountry[strings.ToUpper(g.CountryCode)]; ok {
		name = n
	} else if name == "" {
		name = g.Region
	}
	if name == "" {
		name = g.City
	}
	return name, strings.ToUpper(g.CountryCode), nil
}

type ipapiResp struct {
	Status      string `json:"status"`
	Message     string `json:"message"`
	Country     string `json:"country"`
	CountryCode string `json:"countryCode"`
	RegionName  string `json:"regionName"`
	City        string `json:"city"`
}

func lookupIPAPI(ctx context.Context, ipStr string) (string, string, error) {
	u := "http://ip-api.com/json/" + url.PathEscape(ipStr) + "?lang=zh-CN&fields=status,message,country,countryCode,regionName,city"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", "", err
	}
	res, err := geoClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	var g ipapiResp
	if err := json.NewDecoder(res.Body).Decode(&g); err != nil {
		return "", "", err
	}
	if g.Status != "success" {
		msg := strings.ToLower(g.Message)
		if strings.Contains(msg, "reserved") || strings.Contains(msg, "private") || strings.Contains(msg, "invalid") {
			return "内网", "", nil
		}
		if g.Message == "" {
			g.Message = "查询失败"
		}
		return "", "", errors.New(g.Message)
	}
	parts := []string{g.Country}
	if g.City != "" && g.City != g.Country {
		parts = append(parts, g.City)
	}
	if g.Country == "" && g.RegionName != "" {
		parts = []string{g.RegionName, g.City}
	}
	out := strings.TrimSpace(strings.Join(parts, " · "))
	if out == "" || out == " · " {
		return "", "", errors.New("未返回地区信息")
	}
	return out, g.CountryCode, nil
}

// lookupRegion 返回中文地区名与国家代码；内网地址返回「内网」。
func lookupRegion(ctx context.Context, ipStr string) (string, string, error) {
	if privateIP(ipStr) {
		return "内网", "", nil
	}
	if region, code, err := lookupIPWho(ctx, ipStr); err == nil && region != "" {
		return region, code, nil
	}
	return lookupIPAPI(ctx, ipStr)
}

// resolveRegionAsync 后台补地区，失败静默（列表会显示 —）。
func (s *Server) resolveRegionAsync(h *store.Host) {
	if h == nil || h.Region != "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		region, code, err := lookupRegion(ctx, h.IP)
		if err != nil || region == "" {
			return
		}
		_ = s.Store.UpdateHostRegion(ctx, h.ID, region, code)
	}()
}

// resolveHostRegion 手动触发地区解析并保存。
func (s *Server) resolveHostRegion(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	region, code, err := lookupRegion(r.Context(), h.IP)
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("地区解析失败：%v", err))
		return
	}
	if err := s.Store.UpdateHostRegion(r.Context(), h.ID, region, code); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.Region = region
	h.CountryCode = code
	writeJSON(w, http.StatusOK, h)
}
