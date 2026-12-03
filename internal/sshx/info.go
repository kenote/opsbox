package sshx

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Info 是 VPS 系统信息快照，字段与精简方案 4.3 节一致。
type Info struct {
	CollectedAt int64         `json:"collectedAt"`
	OS          OSInfo        `json:"os"`
	Kernel      string        `json:"kernel"`
	Arch        string        `json:"arch"`
	Hostname    string        `json:"hostname"`
	Virt        string        `json:"virt,omitempty"`
	UptimeSec   float64       `json:"uptimeSec"`
	CPU         CPUInfo       `json:"cpu"`
	Memory      MemInfo       `json:"memory"`
	Disks       []Disk        `json:"disks"`
	Network     []NetIface    `json:"network"`
	Docker      *DockerInfo   `json:"docker,omitempty"`
	Caddy       *CaddyInfo    `json:"caddy,omitempty"`
	Firewall    *FirewallInfo `json:"firewall,omitempty"`
	Time        Clock         `json:"time"`
	Tools       []Tool        `json:"tools,omitempty"`
}

// Tool 是基础命令行工具的安装状态与版本。
type Tool struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
}

type OSInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Ver    string `json:"version"`
	Pretty string `json:"pretty"`
}

type CPUInfo struct {
	Model    string  `json:"model"`
	Logical  int     `json:"logical"`
	Physical int     `json:"physical"`
	Load1    float64 `json:"load1"`
	Load5    float64 `json:"load5"`
	Load15   float64 `json:"load15"`
	UsagePct float64 `json:"usagePct"`
}

type MemInfo struct {
	Total     int64 `json:"total"`
	Used      int64 `json:"used"`
	Free      int64 `json:"free"`
	Available int64 `json:"available"`
	SwapTotal int64 `json:"swapTotal"`
	SwapUsed  int64 `json:"swapUsed"`
}

type Disk struct {
	Device  string  `json:"device"`
	Mount   string  `json:"mount"`
	Fstype  string  `json:"fstype"`
	Total   int64   `json:"total"`
	Used    int64   `json:"used"`
	UsedPct float64 `json:"usedPct"`
}

type NetIface struct {
	Name  string   `json:"name"`
	State string   `json:"state"`
	IPv4  []string `json:"ipv4"`
	IPv6  []string `json:"ipv6"`
}

type DockerInfo struct {
	Version    string `json:"version"`
	Containers int    `json:"containers"`
	Images     int    `json:"images"`
}

// Collect 在一个 SSH 连接上顺序执行只读命令并组装快照。
func Collect(c *ssh.Client) (*Info, error) {
	info := &Info{CollectedAt: time.Now().Unix()}

	info.OS = parseOSRelease(RunSoft(c, "cat /etc/os-release 2>/dev/null"))
	info.Kernel = RunSoft(c, "uname -r")
	info.Arch = RunSoft(c, "uname -m")
	info.Hostname = RunSoft(c, "hostname")
	info.Virt = RunSoft(c, "systemd-detect-virt 2>/dev/null")
	if info.Virt == "none" {
		info.Virt = ""
	}
	if up := strings.Fields(RunSoft(c, "cat /proc/uptime")); len(up) > 0 {
		info.UptimeSec, _ = strconv.ParseFloat(up[0], 64)
	}

	info.CPU = parseCPU(RunSoft(c, "lscpu 2>/dev/null"))
	// 精简镜像（如 Alpine 容器）没有 lscpu，退回 /proc/cpuinfo。
	if info.CPU.Model == "" || info.CPU.Logical == 0 {
		model, logical := parseCPUInfo(RunSoft(c, "cat /proc/cpuinfo 2>/dev/null"))
		if info.CPU.Model == "" {
			info.CPU.Model = model
		}
		if info.CPU.Logical == 0 {
			info.CPU.Logical = logical
		}
	}
	if load := strings.Fields(RunSoft(c, "cat /proc/loadavg")); len(load) >= 3 {
		info.CPU.Load1, _ = strconv.ParseFloat(load[0], 64)
		info.CPU.Load5, _ = strconv.ParseFloat(load[1], 64)
		info.CPU.Load15, _ = strconv.ParseFloat(load[2], 64)
	}
	if pct, ok := cpuUsagePct(c); ok {
		info.CPU.UsagePct = pct
	}

	info.Memory = parseFree(RunSoft(c, "free -b 2>/dev/null"))
	info.Disks = parseDisks(c)
	info.Network = parseIPAddr(RunSoft(c, "ip -j addr show 2>/dev/null"))
	if len(info.Network) == 0 {
		info.Network = parseIPAddrText(RunSoft(c, "ip -o addr show 2>/dev/null"))
	}
	info.Docker = parseDocker(c)
	info.Caddy = parseCaddy(c)
	info.Firewall = parseFirewall(c)
	info.Time = ReadClock(c)
	info.Tools = parseTools(RunSoft(c, `for b in git unzip zip curl wget rsync jq tar gzip xz bzip2 7z; do
  if ! command -v "$b" >/dev/null 2>&1; then echo "$b|0|"; continue; fi
  case "$b" in
    unzip) v=$(unzip -v 2>&1 | head -n1) ;;
    zip) v=$(zip -v 2>&1 | sed -n '2p') ;;
    7z) v=$(7z 2>&1 | grep -m1 -i '7-Zip') ;;
    *) v=$("$b" --version 2>&1 | head -n1) ;;
  esac
  echo "$b|1|$v"
done`))
	return info, nil
}

// Clock 是服务器时钟与时间同步状态。
type Clock struct {
	Local    string `json:"local"`
	Epoch    int64  `json:"epoch"`
	ZoneAbbr string `json:"zoneAbbr"`
	TimeZone string `json:"timezone"`
	NTP      string `json:"ntp"`
}

// ReadClock 读取 date、timedatectl 的时钟信息，尽量兼容无 systemd 的系统。
func ReadClock(c *ssh.Client) Clock {
	var cl Clock
	if f := strings.Split(strings.TrimSpace(RunSoft(c, "date '+%Y-%m-%d %H:%M:%S|%s|%Z' 2>/dev/null")), "|"); len(f) == 3 {
		cl.Local = strings.TrimSpace(f[0])
		cl.Epoch, _ = strconv.ParseInt(strings.TrimSpace(f[1]), 10, 64)
		cl.ZoneAbbr = strings.TrimSpace(f[2])
	}
	cl.TimeZone = strings.TrimSpace(RunSoft(c, "timedatectl show --property=Timezone --value 2>/dev/null"))
	if cl.TimeZone == "" {
		if tz := strings.TrimSpace(RunSoft(c, "cat /etc/timezone 2>/dev/null")); tz != "" {
			cl.TimeZone = tz
		} else if l := strings.TrimSpace(RunSoft(c, "readlink /etc/localtime 2>/dev/null")); strings.Contains(l, "zoneinfo/") {
			cl.TimeZone = l[strings.Index(l, "zoneinfo/")+len("zoneinfo/"):]
		}
	}
	cl.NTP = strings.TrimSpace(RunSoft(c, "timedatectl show --property=NTPSynchronized --value 2>/dev/null"))
	return cl
}

func parseOSRelease(out string) OSInfo {
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		m[k] = strings.Trim(v, `"`)
	}
	return OSInfo{ID: m["ID"], Name: m["NAME"], Ver: m["VERSION_ID"], Pretty: m["PRETTY_NAME"]}
}

func parseCPU(out string) CPUInfo {
	var cpu CPUInfo
	cores, sockets := 0, 1
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "Model name":
			cpu.Model = strings.Split(v, " @")[0]
		case "CPU(s)":
			cpu.Logical, _ = strconv.Atoi(v)
		case "Core(s) per socket":
			cores, _ = strconv.Atoi(v)
		case "Socket(s)":
			sockets, _ = strconv.Atoi(v)
		}
	}
	if cores > 0 && sockets > 0 {
		cpu.Physical = cores * sockets
	}
	return cpu
}

// cpuUsagePct 通过两次 /proc/stat 采样计算总体使用率。
func cpuUsagePct(c *ssh.Client) (float64, bool) {
	read := func() (idle, total float64, ok bool) {
		out := RunSoft(c, "head -1 /proc/stat")
		f := strings.Fields(out)
		if len(f) < 9 || f[0] != "cpu" {
			return 0, 0, false
		}
		for _, s := range f[1:9] {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return 0, 0, false
			}
			total += v
		}
		idle = mustFloat(f[4]) + mustFloat(f[5]) // idle + iowait
		return idle, total, true
	}
	idle1, total1, ok1 := read()
	if !ok1 {
		return 0, false
	}
	time.Sleep(300 * time.Millisecond)
	idle2, total2, ok2 := read()
	if !ok2 || total2 <= total1 {
		return 0, false
	}
	busy := (total2 - total1) - (idle2 - idle1)
	return busy / (total2 - total1) * 100, true
}

func mustFloat(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func parseFree(out string) MemInfo {
	var m MemInfo
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		switch strings.TrimSuffix(f[0], ":") {
		case "Mem":
			m.Total = atoi64(f[1])
			m.Used = atoi64(f[2])
			m.Free = atoi64(f[3])
			if len(f) > 6 {
				m.Available = atoi64(f[6])
			}
		case "Swap":
			m.SwapTotal = atoi64(f[1])
			m.SwapUsed = atoi64(f[2])
		}
	}
	return m
}

func atoi64(s string) int64 {
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}

type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*f = flexInt64(v)
	return nil
}

type lsblkDev struct {
	Name       string     `json:"name"`
	Type       string     `json:"type"`
	Size       flexInt64  `json:"size"`
	Mountpoint *string    `json:"mountpoint"`
	Fstype     *string    `json:"fstype"`
	Children   []lsblkDev `json:"children"`
}

type lsblkOut struct {
	Blockdevices []lsblkDev `json:"blockdevices"`
}

func parseDisks(c *ssh.Client) []Disk {
	// df 给出文件系统使用量，lsblk 补充文件系统类型。
	df := RunSoft(c, "df -B1 -P 2>/dev/null")
	fstypes := map[string]string{}
	devices := map[string]string{}
	if raw := RunSoft(c, "lsblk -J -b -o NAME,TYPE,SIZE,MOUNTPOINT,FSTYPE 2>/dev/null"); raw != "" {
		var out lsblkOut
		if json.Unmarshal([]byte(raw), &out) == nil {
			var walk func(ds []lsblkDev)
			walk = func(ds []lsblkDev) {
				for _, d := range ds {
					if d.Mountpoint != nil && *d.Mountpoint != "" {
						if d.Fstype != nil {
							fstypes[*d.Mountpoint] = *d.Fstype
						}
						devices[*d.Mountpoint] = "/dev/" + d.Name
					}
					walk(d.Children)
				}
			}
			walk(out.Blockdevices)
		}
	}

	if len(fstypes) == 0 {
		fstypes = parseMounts(RunSoft(c, "cat /proc/mounts 2>/dev/null"))
	}

	var disks []Disk
	for i, line := range strings.Split(df, "\n") {
		if i == 0 {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		fs, mount := f[0], f[len(f)-1]
		fstype := fstypes[mount]
		if fstype == "tmpfs" || fstype == "devtmpfs" || fstype == "squashfs" {
			continue
		}
		if mount == "/dev/shm" || total0(f[1]) == 0 {
			continue
		}
		total := atoi64(f[1])
		used := atoi64(f[2])
		pct := 0.0
		if total > 0 {
			pct = float64(used) / float64(total) * 100
		}
		disks = append(disks, Disk{Device: fs, Mount: mount, Fstype: fstype, Total: total, Used: used, UsedPct: pct})
	}
	return disks
}

type ipAddrInfo struct {
	Family    string `json:"family"`
	Local     string `json:"local"`
	PrefixLen int    `json:"prefixlen"`
}

type ipIface struct {
	IfName    string       `json:"ifname"`
	OperState string       `json:"operstate"`
	AddrInfo  []ipAddrInfo `json:"addr_info"`
}

func parseIPAddr(raw string) []NetIface {
	if raw == "" {
		return nil
	}
	var ifaces []ipIface
	if json.Unmarshal([]byte(raw), &ifaces) != nil {
		return nil
	}
	out := make([]NetIface, 0, len(ifaces))
	for _, it := range ifaces {
		n := NetIface{Name: it.IfName, State: it.OperState}
		for _, a := range it.AddrInfo {
			if a.Family == "inet" {
				n.IPv4 = append(n.IPv4, a.Local)
			} else if a.Family == "inet6" {
				n.IPv6 = append(n.IPv6, a.Local)
			}
		}
		out = append(out, n)
	}
	return out
}

type CaddyInfo struct {
	Version string `json:"version"`
	Running bool   `json:"running"`
}

type FirewallInfo struct {
	Kind   string `json:"kind"`   // ufw
	Status string `json:"status"` // active / inactive / absent
}

func parseCaddy(c *ssh.Client) *CaddyInfo {
	out := strings.TrimSpace(RunSoft(c, "docker exec opsbox-caddy caddy version 2>/dev/null || true"))
	running := out != ""
	if out == "" {
		out = strings.TrimSpace(RunSoft(c, "caddy version 2>/dev/null || true"))
	}
	if out == "" {
		return nil
	}
	ver := strings.TrimPrefix(strings.Fields(out)[0], "v")
	return &CaddyInfo{Version: ver, Running: running}
}

func parseFirewall(c *ssh.Client) *FirewallInfo {
	out := RunSoft(c, "command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | head -2 || true")
	if strings.TrimSpace(out) == "" {
		return &FirewallInfo{Kind: "none", Status: "absent"}
	}
	status := "inactive"
	if strings.Contains(out, "Status: active") {
		status = "active"
	}
	return &FirewallInfo{Kind: "ufw", Status: status}
}

func parseDocker(c *ssh.Client) *DockerInfo {
	ver := RunSoft(c, "docker version --format '{{.Server.Version}}' 2>/dev/null")
	if ver == "" {
		return nil
	}
	d := &DockerInfo{Version: ver}
	if f := strings.Fields(RunSoft(c, "docker info --format '{{.Containers}} {{.Images}}' 2>/dev/null")); len(f) >= 2 {
		d.Containers, _ = strconv.Atoi(f[0])
		d.Images, _ = strconv.Atoi(f[1])
	}
	return d
}

// parseCPUInfo 从 /proc/cpuinfo 提取型号与逻辑核数，用于没有 lscpu 的系统。
func parseCPUInfo(out string) (string, int) {
	model, logical := "", 0
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "model name", "Model", "cpu model", "Hardware":
			if model == "" && v != "" {
				model = v
			}
		case "processor":
			logical++
		}
	}
	return model, logical
}

// parseMounts 解析 /proc/mounts，补 lsblk 缺失时的文件系统类型。
func parseMounts(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		m[f[1]] = f[2]
	}
	return m
}

// total0 判断 df 的字节数字段是否为 0（避免把空挂载点算进磁盘列表）。
func total0(s string) int64 { return atoi64(s) }

// parseIPAddrText 解析 `ip -o addr show` 的文本输出（无 iproute2 -j 能力的系统）。
func parseIPAddrText(out string) []NetIface {
	if strings.TrimSpace(out) == "" {
		return nil
	}
	order := []string{}
	m := map[string]*NetIface{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || !strings.HasSuffix(f[0], ":") {
			continue
		}
		name := f[1]
		it, ok := m[name]
		if !ok {
			it = &NetIface{Name: name, State: "up"}
			m[name] = it
			order = append(order, name)
		}
		for i := 2; i+1 < len(f); i++ {
			switch f[i] {
			case "inet":
				it.IPv4 = append(it.IPv4, strings.Split(f[i+1], "/")[0])
			case "inet6":
				it.IPv6 = append(it.IPv6, strings.Split(f[i+1], "/")[0])
			}
		}
	}
	out2 := make([]NetIface, 0, len(order))
	for _, n := range order {
		out2 = append(out2, *m[n])
	}
	return out2
}

// parseTools 解析 "命令|是否安装|版本" 行。
func parseTools(out string) []Tool {
	var tools []Tool
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		parts := strings.SplitN(ln, "|", 3)
		if len(parts) != 3 || parts[0] == "" {
			continue
		}
		ver := strings.TrimSpace(parts[2])
		if len([]rune(ver)) > 90 {
			ver = string([]rune(ver)[:90]) + "…"
		}
		tools = append(tools, Tool{Name: parts[0], Installed: parts[1] == "1", Version: ver})
	}
	return tools
}
