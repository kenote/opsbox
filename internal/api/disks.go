package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

type diskDev struct {
	Name       string  `json:"name"`
	Path       string  `json:"path"`
	Type       string  `json:"type"`
	Size       int64   `json:"size"`
	FSType     string  `json:"fstype"`
	MountPoint string  `json:"mountpoint"`
	Label      string  `json:"label"`
	Model      string  `json:"model"`
	Parent     string  `json:"parent"`
	DiskSize   int64   `json:"diskSize"`
	CanExpand  bool    `json:"canExpand"`
	ExpandMax  int64   `json:"expandMax"`
	Children   int     `json:"children"`
	Used       int64   `json:"used"`
	Avail      int64   `json:"avail"`
	UsedPct    float64 `json:"usedPct"`
	HasUsage   bool    `json:"hasUsage"`
}

type lsblkNode struct {
	Name       string      `json:"name"`
	Path       string      `json:"path"`
	Type       string      `json:"type"`
	Size       int64       `json:"size"`
	FSType     string      `json:"fstype"`
	MountPoint string      `json:"mountpoint"`
	Label      string      `json:"label"`
	Model      string      `json:"model"`
	PKName     string      `json:"pkname"`
	Children   []lsblkNode `json:"children"`
}

var (
	diskDevRe   = regexp.MustCompile(`^/dev/[A-Za-z0-9][A-Za-z0-9/_+-]{0,120}$`)
	diskMntRe   = regexp.MustCompile(`^/[A-Za-z0-9][A-Za-z0-9/_.-]{0,120}$`)
	diskProtect = map[string]bool{"/": true, "/boot": true, "/boot/efi": true, "/usr": true, "/var": true, "/etc": true, "/opt/opsbox": true, "/tmp": true, "/root": true, "/home": true}
)

const lsblkCmd = "lsblk -J -b -o NAME,PATH,TYPE,SIZE,FSTYPE,MOUNTPOINT,LABEL,MODEL,PKNAME 2>/dev/null"

func flattenDisks(nodes []lsblkNode, parent string, parentSize int64, out *[]diskDev) {
	for _, n := range nodes {
		d := diskDev{
			Name: n.Name, Path: n.Path, Type: n.Type, Size: n.Size,
			FSType: n.FSType, MountPoint: n.MountPoint, Label: n.Label,
			Model: n.Model, Parent: n.PKName, DiskSize: parentSize, Children: len(n.Children),
		}
		if d.Parent == "" {
			d.Parent = parent
		}
		if d.Type == "part" && parentSize > 0 && n.Size < parentSize {
			d.CanExpand = true
		}
		if d.Type == "lvm" {
			d.CanExpand = true
		}
		*out = append(*out, d)
		if len(n.Children) > 0 {
			flattenDisks(n.Children, n.Name, n.Size, out)
		}
	}
}

func parseDisks(out string) []diskDev {
	var root struct {
		BlockDevices []lsblkNode `json:"blockdevices"`
	}
	if err := json.Unmarshal([]byte(out), &root); err != nil {
		return []diskDev{}
	}
	devs := []diskDev{}
	flattenDisks(root.BlockDevices, "", 0, &devs)
	return devs
}

func runRemote(cl *ssh.Client, cmd string) (string, error) {
	out, err := sshx.Run(cl, cmd)
	return strings.TrimSpace(out), err
}

func (s *Server) diskDial(w http.ResponseWriter, r *http.Request, h *store.Host, passphrase string) (*ssh.Client, bool) {
	target, err := s.target(r.Context(), h, passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	cl, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, friendlySSHErr(err))
		return nil, false
	}
	return cl, true
}

type swapDev struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
	Used int64  `json:"used"`
	Prio int    `json:"prio"`
}

func parseSwap(out string) []swapDev {
	swaps := []swapDev{}
	for _, ln := range strings.Split(out, "\n") {
		f := strings.Fields(ln)
		if len(f) < 5 {
			continue
		}
		var sd swapDev
		sd.Name, sd.Type = f[0], f[1]
		fmt.Sscan(f[2], &sd.Size)
		fmt.Sscan(f[3], &sd.Used)
		fmt.Sscan(f[4], &sd.Prio)
		swaps = append(swaps, sd)
	}
	return swaps
}

func (s *Server) diskList(cl *ssh.Client) []diskDev {
	devs := parseDisks(sshx.RunSoft(cl, lsblkCmd))
	fillDiskUsage(cl, devs)
	refineLVMExpand(cl, devs)
	return devs
}

// refineLVMExpand 判断 LVM 逻辑卷是否还有可扩空间：卷组有空闲 extent，
// 或 PV 所在的底层分区已大于 PV（云盘扩容后 pvresize 可释放空间）。
func refineLVMExpand(cl *ssh.Client, devs []diskDev) {
	hasLVM := false
	for i := range devs {
		if devs[i].Type == "lvm" {
			hasLVM = true
			break
		}
	}
	if !hasLVM {
		return
	}
	out := sshx.RunSoft(cl, "pvs --units b --noheadings -o pv_name,pv_size,pv_free 2>/dev/null")
	if strings.TrimSpace(out) == "" {
		return // 无法判断时保留 parseDisks 的默认值
	}
	byPath := map[string]*diskDev{}
	for i := range devs {
		byPath[devs[i].Path] = &devs[i]
	}
	var maxFree int64
	for _, ln := range strings.Split(out, "\n") {
		f := strings.Fields(ln)
		if len(f) < 3 {
			continue
		}
		var size, free int64
		fmt.Sscan(strings.TrimSuffix(f[1], "B"), &size)
		fmt.Sscan(strings.TrimSuffix(f[2], "B"), &free)
		total := free
		if d, ok := byPath[f[0]]; ok {
			// 云盘已扩大但分区/ PV 尚未跟上：分区小于其父磁盘，或 PV 小于分区。
			if d.DiskSize > d.Size {
				total += d.DiskSize - d.Size
			}
			if d.Size > size {
				total += d.Size - size
			}
		}
		if total > maxFree {
			maxFree = total
		}
	}
	for i := range devs {
		if devs[i].Type == "lvm" {
			devs[i].ExpandMax = maxFree
			devs[i].CanExpand = maxFree > 64*1024*1024
		}
	}
}

// fillDiskUsage 用 df 补充已挂载设备的已用/可用空间。
func fillDiskUsage(cl *ssh.Client, devs []diskDev) {
	df := sshx.RunSoft(cl, "df -B1 -P 2>/dev/null")
	if df == "" {
		return
	}
	type usage struct {
		used, avail int64
		pct         float64
	}
	byMnt := map[string]usage{}
	for _, ln := range strings.Split(df, "\n")[1:] {
		f := strings.Fields(ln)
		if len(f) < 6 {
			continue
		}
		var u usage
		fmt.Sscan(f[2], &u.used)
		fmt.Sscan(f[3], &u.avail)
		fmt.Sscan(strings.TrimSuffix(f[4], "%"), &u.pct)
		byMnt[strings.Join(f[5:], " ")] = u
	}
	for i := range devs {
		u, ok := byMnt[devs[i].MountPoint]
		if !ok {
			continue
		}
		devs[i].Used = u.used
		devs[i].Avail = u.avail
		devs[i].UsedPct = u.pct
		devs[i].Size = u.used + u.avail
		devs[i].HasUsage = true
	}
}

// hostDisks 返回块设备列表与可扩容状态。
func (s *Server) hostDisks(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	cl, ok := s.diskDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	writeJSON(w, http.StatusOK, map[string]any{
		"devices": s.diskList(cl),
		"swap":    parseSwap(sshx.RunSoft(cl, "swapon --show --bytes --noheadings --raw 2>/dev/null")),
	})
}

// mountDisk 把未挂载的设备挂到指定目录，可选格式化与写入 fstab。
func (s *Server) mountDisk(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Device     string `json:"device"`
		MountPoint string `json:"mountpoint"`
		FSType     string `json:"fstype"`
		Format     bool   `json:"format"`
		AddFstab   bool   `json:"addFstab"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !diskDevRe.MatchString(req.Device) {
		writeErr(w, http.StatusBadRequest, "设备路径不合法")
		return
	}
	if !diskMntRe.MatchString(req.MountPoint) || diskProtect[req.MountPoint] {
		writeErr(w, http.StatusBadRequest, "挂载点不合法或属于系统保留目录")
		return
	}
	fs := strings.TrimSpace(req.FSType)
	if fs == "" {
		fs = "ext4"
	}
	if fs != "ext4" && fs != "xfs" {
		writeErr(w, http.StatusBadRequest, "文件系统仅支持 ext4 或 xfs")
		return
	}
	cl, ok := s.diskDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()

	var dev *diskDev
	for _, d := range s.diskList(cl) {
		if d.Path == req.Device {
			dd := d
			dev = &dd
			break
		}
	}
	if dev == nil {
		writeErr(w, http.StatusBadRequest, "设备不存在")
		return
	}
	if dev.MountPoint != "" && dev.MountPoint != "[SWAP]" {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("设备已挂载在 %s，不能重复挂载", dev.MountPoint))
		return
	}
	if dev.FSType == "swap" {
		writeErr(w, http.StatusBadRequest, "swap 设备不支持挂载")
		return
	}
	if dev.Type == "rom" || dev.FSType == "LVM2_member" || dev.FSType == "iso9660" {
		writeErr(w, http.StatusBadRequest, "该设备不支持挂载（LVM 物理卷或只读介质）")
		return
	}
	if dev.FSType != "" && req.Format {
		writeErr(w, http.StatusBadRequest, "设备已有文件系统，格式化会丢失数据，已拒绝")
		return
	}
	if dev.FSType == "" && !req.Format {
		writeErr(w, http.StatusBadRequest, "设备没有文件系统，请先勾选格式化")
		return
	}

	var sb strings.Builder
	logf := func(format string, args ...any) { sb.WriteString(fmt.Sprintf(format, args...) + "\n") }
	if _, err := runRemote(cl, "mkdir -p "+req.MountPoint); err != nil {
		writeErr(w, http.StatusBadGateway, "创建挂载点失败："+err.Error())
		return
	}
	if req.Format {
		logf("格式化 %s 为 %s…", req.Device, fs)
		cmd := "mkfs.ext4 -F " + req.Device
		if fs == "xfs" {
			cmd = "mkfs.xfs -f " + req.Device
		}
		out, err := runRemote(cl, cmd+" 2>&1")
		sb.WriteString(out + "\n")
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "格式化失败", "output": strings.TrimSpace(sb.String())})
			return
		}
	}
	logf("挂载 %s 到 %s…", req.Device, req.MountPoint)
	out, err := runRemote(cl, "mount "+req.Device+" "+req.MountPoint+" 2>&1")
	sb.WriteString(out + "\n")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "挂载失败", "output": strings.TrimSpace(sb.String())})
		return
	}
	if req.AddFstab {
		uuid := strings.TrimSpace(sshx.RunSoft(cl, "blkid -s UUID -o value "+req.Device+" 2>/dev/null"))
		if uuid == "" {
			logf("未取到 UUID，跳过写入 /etc/fstab")
		} else {
			line := fmt.Sprintf("UUID=%s %s %s defaults,nofail 0 2", uuid, req.MountPoint, fs)
			if _, err := runRemote(cl, "grep -qF 'UUID="+uuid+"' /etc/fstab || echo '"+line+"' >> /etc/fstab"); err != nil {
				logf("写入 /etc/fstab 失败")
			} else {
				logf("已写入 /etc/fstab：%s", line)
			}
		}
	}
	s.log(r.Context(), "host.disk.mount", "host", h.ID, req.Device+" → "+req.MountPoint, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(sb.String())})
}

// expandDisk 对分区执行 growpart + 文件系统扩容。
func (s *Server) expandDisk(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Device     string `json:"device"`
		AmountMB   int64  `json:"amountMb"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !diskDevRe.MatchString(req.Device) {
		writeErr(w, http.StatusBadRequest, "设备路径不合法")
		return
	}
	cl, ok := s.diskDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()

	var dev *diskDev
	for _, d := range s.diskList(cl) {
		if d.Path == req.Device {
			dd := d
			dev = &dd
			break
		}
	}
	if dev == nil {
		writeErr(w, http.StatusBadRequest, "设备不存在")
		return
	}
	if dev.FSType == "swap" {
		writeErr(w, http.StatusBadRequest, "swap 设备不支持在线扩容")
		return
	}

	var sb strings.Builder
	logf := func(format string, args ...any) { sb.WriteString(fmt.Sprintf(format, args...) + "\n") }

	// LVM 物理卷：先扩大分区，再 pvresize，最后提示对逻辑卷继续扩容
	if dev.FSType == "LVM2_member" {
		if dev.Type == "part" {
			partNum := strings.TrimLeft(strings.TrimPrefix(dev.Name, dev.Parent), "p")
			if partNum == "" {
				writeErr(w, http.StatusBadRequest, "无法识别分区编号")
				return
			}
			out, err := runRemote(cl, "growpart /dev/"+dev.Parent+" "+partNum+" 2>&1")
			if err != nil && !strings.Contains(out, "NOCHANGE") {
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": "growpart 失败（确认云盘已在控制台扩容）", "output": out})
				return
			}
			out2, err := runRemote(cl, "pvresize "+dev.Path+" 2>&1")
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": "pvresize 失败", "output": out + "\n" + out2})
				return
			}
			s.log(r.Context(), "host.disk.expand", "host", h.ID, req.Device, "ok", 0)
			writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(out + "\n" + out2 + "\n已扩大 LVM 物理卷，请对逻辑卷执行扩容以扩展文件系统")})
			return
		}
		writeErr(w, http.StatusBadRequest, "请对 LVM 逻辑卷（type=lvm）执行扩容")
		return
	}

	// LVM 逻辑卷：lvextend 吃满 VG 空闲空间，再扩文件系统
	if dev.Type == "lvm" {
		if dev.Parent != "" {
			out, err := runRemote(cl, "pvresize /dev/"+dev.Parent+" 2>&1")
			sb.WriteString(out + "\n")
			if err != nil {
				logf("pvresize 失败（继续尝试 lvextend）：%v", err)
			}
		}
		sizeArg := "-l +100%FREE"
		if req.AmountMB > 0 {
			if req.AmountMB*1024*1024 > dev.ExpandMax+64*1024*1024 {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("扩容大小超过可用空间（最多 %s）", humanBytes(dev.ExpandMax)))
				return
			}
			sizeArg = fmt.Sprintf("-L +%dM", req.AmountMB)
		}
		out, err := runRemote(cl, "lvextend "+sizeArg+" "+dev.Path+" 2>&1")
		sb.WriteString(out + "\n")
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "lvextend 失败（VG 无空闲空间或云盘未扩容）", "output": strings.TrimSpace(sb.String())})
			return
		}
	}

	if dev.Type == "part" {
		partNum := strings.TrimPrefix(dev.Name, dev.Parent)
		partNum = strings.TrimLeft(partNum, "p")
		if partNum == "" {
			writeErr(w, http.StatusBadRequest, "无法识别分区编号")
			return
		}
		if strings.TrimSpace(sshx.RunSoft(cl, "command -v growpart 2>/dev/null")) == "" {
			logf("安装 cloud-guest-utils…")
			out, err := runRemote(cl, "apt-get install -y cloud-guest-utils 2>&1")
			sb.WriteString(out + "\n")
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": "安装 growpart 失败（仅支持 apt 系统）", "output": strings.TrimSpace(sb.String())})
				return
			}
		}
		logf("扩容分区 /dev/%s 编号 %s…", dev.Parent, partNum)
		out, err := runRemote(cl, "growpart /dev/"+dev.Parent+" "+partNum+" 2>&1")
		sb.WriteString(out + "\n")
		if err != nil && !strings.Contains(out, "NOCHANGE") {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "growpart 失败（确认云盘已在控制台扩容）", "output": strings.TrimSpace(sb.String())})
			return
		}
	}
	switch dev.FSType {
	case "ext2", "ext3", "ext4":
		logf("resize2fs %s…", req.Device)
		out, err := runRemote(cl, "resize2fs "+req.Device+" 2>&1")
		sb.WriteString(out + "\n")
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "resize2fs 失败", "output": strings.TrimSpace(sb.String())})
			return
		}
	case "xfs":
		if dev.MountPoint == "" {
			writeErr(w, http.StatusBadRequest, "xfs 扩容需要先挂载文件系统")
			return
		}
		logf("xfs_growfs %s…", dev.MountPoint)
		out, err := runRemote(cl, "xfs_growfs "+dev.MountPoint+" 2>&1")
		sb.WriteString(out + "\n")
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "xfs_growfs 失败", "output": strings.TrimSpace(sb.String())})
			return
		}
	case "btrfs":
		if dev.MountPoint == "" {
			writeErr(w, http.StatusBadRequest, "btrfs 扩容需要先挂载文件系统")
			return
		}
		out, err := runRemote(cl, "btrfs filesystem resize max "+dev.MountPoint+" 2>&1")
		sb.WriteString(out + "\n")
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "btrfs 扩容失败", "output": strings.TrimSpace(sb.String())})
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, "不支持的文件系统："+dev.FSType)
		return
	}
	s.log(r.Context(), "host.disk.expand", "host", h.ID, req.Device, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(sb.String())})
}

// remountDisk 把已挂载的设备卸载后重新挂载到新位置（可换挂载点），并同步 /etc/fstab。
func (s *Server) remountDisk(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Device     string `json:"device"`
		MountPoint string `json:"mountpoint"`
		AddFstab   bool   `json:"addFstab"`
		Force      bool   `json:"force"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !diskDevRe.MatchString(req.Device) {
		writeErr(w, http.StatusBadRequest, "设备路径不合法")
		return
	}
	if !diskMntRe.MatchString(req.MountPoint) || diskProtect[req.MountPoint] {
		writeErr(w, http.StatusBadRequest, "挂载点不合法或属于系统保留目录")
		return
	}
	cl, ok := s.diskDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()

	var dev *diskDev
	for _, d := range s.diskList(cl) {
		if d.Path == req.Device {
			dd := d
			dev = &dd
			break
		}
	}
	if dev == nil {
		writeErr(w, http.StatusBadRequest, "设备不存在")
		return
	}
	cur := strings.TrimSpace(dev.MountPoint)
	if cur == "" || cur == "[SWAP]" {
		writeErr(w, http.StatusBadRequest, "设备当前未挂载，请使用「挂载」功能")
		return
	}

	if strings.HasPrefix(req.MountPoint, strings.TrimSuffix(cur, "/")+"/") {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("新挂载点不能位于当前挂载目录 %s 内：卸载后该目录会消失，挂载必然失败，请换到挂载目录之外的路径", cur))
		return
	}

	var sb strings.Builder
	logf := func(format string, args ...any) { sb.WriteString(fmt.Sprintf(format, args...) + "\n") }

	if cur == req.MountPoint {
		out, err := runRemote(cl, "mount -o remount "+req.Device+" "+req.MountPoint+" 2>&1")
		sb.WriteString(out + "\n")
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "重新挂载失败", "output": strings.TrimSpace(sb.String())})
			return
		}
		logf("已在原挂载点 %s 重新挂载", req.MountPoint)
		s.log(r.Context(), "host.disk.remount", "host", h.ID, req.Device+" → "+req.MountPoint, "ok", 0)
		writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(sb.String())})
		return
	}

	pids := strings.TrimSpace(sshx.RunSoft(cl, "fuser -m "+cur+" 2>/dev/null"))
	if pids != "" && !req.Force {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error":  fmt.Sprintf("%s 仍被进程占用（PID：%s），请先停止相关服务；确认风险后可勾选强制卸载", cur, strings.Join(strings.Fields(pids), " ")),
			"output": sb.String(),
		})
		return
	}
	if _, err := runRemote(cl, "mkdir -p "+req.MountPoint); err != nil {
		writeErr(w, http.StatusBadGateway, "创建挂载点失败："+err.Error())
		return
	}
	logf("卸载 %s…", cur)
	out, err := runRemote(cl, "umount "+cur+" 2>&1")
	sb.WriteString(out + "\n")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "卸载失败：" + err.Error(), "output": strings.TrimSpace(sb.String())})
		return
	}
	logf("挂载 %s 到 %s…", req.Device, req.MountPoint)
	out, err = runRemote(cl, "mount "+req.Device+" "+req.MountPoint+" 2>&1")
	sb.WriteString(out + "\n")
	if err != nil {
		// 失败时尽量恢复到原挂载点，避免设备处于未挂载状态。
		if _, rerr := runRemote(cl, "mount "+req.Device+" "+cur+" 2>&1"); rerr == nil {
			logf("新挂载点挂载失败，已恢复到原挂载点 %s", cur)
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "挂载到新位置失败：" + err.Error(), "output": strings.TrimSpace(sb.String())})
		return
	}
	if req.AddFstab {
		uuid := strings.TrimSpace(sshx.RunSoft(cl, "blkid -s UUID -o value "+req.Device+" 2>/dev/null"))
		if uuid == "" {
			logf("未取到 UUID，跳过写入 /etc/fstab")
		} else {
			line := fmt.Sprintf("UUID=%s %s %s defaults,nofail 0 2", uuid, req.MountPoint, strings.TrimSpace(dev.FSType))
			cmd := "sed -i.bak \"/UUID=" + uuid + "[[:space:]]/d\" /etc/fstab; " +
				"grep -qF '" + line + "' /etc/fstab || echo '" + line + "' >> /etc/fstab"
			if _, err := runRemote(cl, cmd); err != nil {
				logf("更新 /etc/fstab 失败")
			} else {
				logf("已更新 /etc/fstab：%s", line)
			}
		}
	}
	logf("完成：%s 现在挂载在 %s", req.Device, req.MountPoint)
	s.log(r.Context(), "host.disk.remount", "host", h.ID, req.Device+" "+cur+" → "+req.MountPoint, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(sb.String())})
}

// unmountDisk 卸载已挂载的设备，可选强制（lazy）卸载与移除 /etc/fstab 自动挂载项。
func (s *Server) unmountDisk(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Device      string `json:"device"`
		Passphrase  string `json:"passphrase"`
		Force       bool   `json:"force"`
		RemoveFstab bool   `json:"removeFstab"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !diskDevRe.MatchString(req.Device) {
		writeErr(w, http.StatusBadRequest, "设备路径不合法")
		return
	}
	cl, ok := s.diskDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()

	var dev *diskDev
	for _, d := range s.diskList(cl) {
		if d.Path == req.Device {
			dd := d
			dev = &dd
			break
		}
	}
	if dev == nil {
		writeErr(w, http.StatusBadRequest, "设备不存在")
		return
	}
	cur := strings.TrimSpace(dev.MountPoint)
	if cur == "" || cur == "[SWAP]" {
		writeErr(w, http.StatusBadRequest, "设备当前没有挂载")
		return
	}
	if diskProtect[cur] {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s 属于系统目录，禁止卸载", cur))
		return
	}
	pids := strings.TrimSpace(sshx.RunSoft(cl, "fuser -m "+cur+" 2>/dev/null"))
	if pids != "" && !req.Force {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": fmt.Sprintf("%s 仍被进程占用（PID：%s），请先停止相关服务，或勾选强制卸载", cur, strings.Join(strings.Fields(pids), " ")),
		})
		return
	}
	var sb strings.Builder
	logf := func(format string, args ...any) { sb.WriteString(fmt.Sprintf(format, args...) + "\n") }
	umountCmd := "umount " + cur + " 2>&1"
	if req.Force {
		umountCmd = "umount -l " + cur + " 2>&1"
		logf("强制（lazy）卸载 %s…", cur)
	} else {
		logf("卸载 %s…", cur)
	}
	out, err := runRemote(cl, umountCmd)
	sb.WriteString(out + "\n")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "卸载失败：" + err.Error(), "output": strings.TrimSpace(sb.String())})
		return
	}
	if req.RemoveFstab {
		uuid := strings.TrimSpace(sshx.RunSoft(cl, "blkid -s UUID -o value "+req.Device+" 2>/dev/null"))
		if uuid == "" {
			logf("未取到 UUID，跳过 /etc/fstab 清理")
		} else {
			cmd := "sed -i.bak \"/UUID=" + uuid + "[[:space:]]/d\" /etc/fstab"
			if _, err := runRemote(cl, cmd); err != nil {
				logf("清理 /etc/fstab 失败")
			} else {
				logf("已从 /etc/fstab 移除 UUID=%s 的挂载项", uuid)
			}
		}
	}
	logf("完成：%s 已卸载（数据仍保留在磁盘上）", req.Device)
	s.log(r.Context(), "host.disk.unmount", "host", h.ID, req.Device+" ← "+cur, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(sb.String())})
}
