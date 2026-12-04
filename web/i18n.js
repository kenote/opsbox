// 极简前端 i18n：zh -> en 字典 + textNode / 属性精确匹配替换。
// 未命中回退中文；语言存 localStorage.opsbox.lang，也可用 ?lang=en 临时切换。
(function () {
  // 脚本解析时立刻记住 ?lang=，避免 app.js 清掉 query 后丢失语言选择。
  try {
    const _u = new URLSearchParams(location.search).get('lang');
    if (_u === 'en' || _u === 'zh') localStorage.setItem('opsbox.lang', _u);
  } catch (e) {}
  const EN = {
    'OpsBox · 运维管理台': 'OpsBox · Ops Console',
    '资源': 'Resources',
    '主机': 'Hosts',
    '应用市场': 'Marketplace',
    '任务记录': 'Tasks',
    '终端': 'Terminal',
    '凭据与配置': 'Credentials & Config',
    'SSH 私钥': 'SSH Keys',
    '设置': 'Settings',
    '台主机 ·': 'hosts ·',
    '个应用': 'apps',
    '仅监听 127.0.0.1': 'Listening on 127.0.0.1 only',
    '文件管理': 'Files',
    '测试连接': 'Test',
    '编辑': 'Edit',
    '重启': 'Reboot',
    '部署基础环境': 'Bootstrap',
    '删除': 'Delete',
    '概览': 'Overview',
    '磁盘管理': 'Disks',
    '容器管理': 'Containers',
    '站点管理': 'Sites',
    '防火墙': 'Firewall',
    '命令行': 'Terminal',
    '计划任务': 'Cron',
    '备份与恢复': 'Backup & Restore',
    '系统体检': 'Health Check',
    '主目录': 'Home',
    '根目录 /': 'Root /',
    '加载中…': 'Loading…',
    '上传': 'Upload',
    '新建': 'New',
    '刷新': 'Refresh',
    '默认路径': 'Default path',
    '名称': 'Name',
    '大小': 'Size',
    '权限': 'Permissions',
    '修改时间': 'Modified',
    '更多 ▾': 'More ▾',
    '需要访问令牌': 'Access token required',
    '从启动 OpsBox 的终端日志里复制带 token 的地址。': 'Copy the tokenized URL from the terminal where OpsBox started.',
    '进入': 'Enter',
    '重新体检': 'Re-check',
    '检查磁盘 / inode、负载、内存、Docker、Caddy、时间同步与启动失败的服务。可自动修复的项目会显示修复按钮，修复动作只做重启与清理，不删除数据。':
      'Checks disk/inode, load, memory, Docker, Caddy, time sync and failed services. Fixable items show a repair button; repairs only restart or clean up and never delete data.',
    '全部修复': 'Fix all',
    '服务启动失败': 'Service failed',
    '警告': 'Warning',
    '修复': 'Fix',
    '修复方式：重启该服务': 'Fix: restart the service',
    'Caddy 网关：': 'Caddy gateway:',
    '未安装': 'Not installed',
    '按 UFW 同步端口': 'Sync ports with UFW',
    '域名': 'Domain',
    '类型': 'Type',
    '目标': 'Target',
    '操作': 'Actions',
    '还没有站点。可以反代已有服务，或添加静态站点并上传 zip。': 'No sites yet. Reverse-proxy an existing service, or add a static site and upload a zip.',
    '域名 / IP:端口': 'Domain / IP:port',
    '反向代理': 'Reverse proxy',
    '静态站点': 'Static site',
    '上游': 'Upstream',
    '内容目录': 'Content directory',
    '上传 zip（可选）': 'Upload zip (optional)',
    '允许浏览目录（没有 index.html 时显示文件列表）': 'Allow directory listing (show files when there is no index.html)',
    '来源 IP / CIDR（可选，仅对带端口的地址生效）': 'Source IP / CIDR (optional, only for addresses with a port)',
    '高级选项：压缩 / SSE / 请求体上限 / 附加指令': 'Advanced: compression / SSE / body limit / extra directives',
    '压缩（zstd + gzip）': 'Compression (zstd + gzip)',
    '流式转发（SSE：关闭缓冲、超时 1h）': 'Streaming (SSE: no buffering, 1h timeout)',
    '请求体上限 max_size（可选，如 100GB）': 'Request body limit max_size (optional, e.g. 100GB)',
    '附加指令（追加到站点块内，每行一条）': 'Extra directives (appended inside the site block, one per line)',
    '取消编辑': 'Cancel edit',
    '添加 / 更新站点': 'Add / update site',
    '当前没有打开的终端': 'No open terminals',
    '进入主机 → 命令行即可打开一个 SSH 终端；切换主机后会话会保持在这里。': 'Open a terminal from Hosts → Terminal; sessions keep running when you switch hosts.',
    '去主机列表': 'Go to hosts',
    '部署、采集、安装的输出都在这里，保留最近 50 条': 'Outputs from deploys, collection and installs; the latest 50 are kept.',
    '还没有任务': 'No tasks yet',
    '＋ 添加任务': '+ Add task',
    '还没有计划任务，点右上角「＋ 添加任务」创建。': 'No cron jobs yet. Click “+ Add task” in the top right.',
    '维护当前登录用户（root 即系统级）的 crontab；停用的任务以': 'Manages the crontab of the current user (root = system-wide); disabled jobs are prefixed with',
    '＋ 添加主机': '+ Add host',
    '管理 VPS 的连接信息，采集系统信息，部署基础环境': 'Manage VPS connection details, collect system information, bootstrap the base environment',
    '主机总数': 'Total hosts',
    '连接正常': 'Online',
    '连接失败': 'Failed',
    '已部署应用': 'Deployed apps',
    '服务器': 'Servers',
    '配置': 'Specs',
    '系统': 'System',
    '地区': 'Region',
    '状态': 'Status',
    '最近在线': 'Last seen',
    '正常': 'Online',
    '测试': 'Test',
    '数据目录': 'Data directory',
    '下载镜像': 'Pull image',
    '迁移数据目录': 'Migrate data directory',
    '设置镜像源': 'Registry mirrors',
    '重启 Docker': 'Restart Docker',
    '清理悬空镜像': 'Prune images',
    '容器': 'Containers',
    '镜像': 'Images',
    '端口': 'Ports',
    '停止': 'Stop',
    '创建': 'Create',
    '卷': 'Volumes',
    '新建卷': 'New volume',
    '没有卷': 'No volumes',
    '网络': 'Networks',
    '新建网络': 'New network',
    '驱动': 'Driver',
    '范围': 'Scope',
    '内置': 'Built-in',
    '选一个应用包，一键装到任意 VPS：自动建目录、起容器、绑域名、签 HTTPS 证书': 'Pick a package and install it on any VPS in one click: directory, containers, domain and HTTPS certificate.',
    '导入应用包': 'Import package',
    'Git 服务': 'Git service',
    '轻量 Git 托管，含 Web 界面、Issues 与 Actions；数据存本机 SQLite，可挂到任意 VPS。': 'Lightweight Git hosting with web UI, issues and Actions; data lives in local SQLite on any VPS.',
    '纯后端': 'Backend only',
    '约 1024 MB 内存': '~1024 MB RAM',
    '端口 3000': 'Port 3000',
    '部署到 VPS': 'Deploy to VPS',
    '导出': 'Export',
    'NousResearch 的通用 AI Agent，内置 Web Dashboard 与网关，支持工具调用、技能、记忆与多平台接入；数据持久化在独立数据卷。':
      'NousResearch general-purpose AI agent with web dashboard and gateway, tool calls, skills, memory and multi-platform access; data persists in a dedicated volume.',
    '约 2048 MB 内存': '~2048 MB RAM',
    '端口 9119': 'Port 9119',
    'AI 助手': 'AI assistant',
    '开源自托管的 AI 助手与多 Bot 聊天工作台；自带配对登录，可接入 Claude Code、Codex 等 agent 引擎。':
      'Open-source, self-hosted AI assistant and multi-bot workspace with paired login and support for Claude Code, Codex and other agent engines.',
    '约 4096 MB 内存': '~4096 MB RAM',
    '端口 8080': 'Port 8080',
    'Shiqu 石渠': 'Shiqu',
    '文件与网盘': 'Files & cloud drive',
    '自托管个人云盘：内容寻址去重、WebDAV、离线下载、分享、多用户与私密文件夹；数据存 Postgres。':
      'Self-hosted personal cloud drive: content-addressed dedupe, WebDAV, offline downloads, sharing, multi-user and private folders; data in Postgres.',
    '网络 / VPN': 'Network / VPN',
    '基于 wg-easy 的 WireGuard 服务端，带 Web 管理界面，一键生成客户端配置与二维码；UDP 端口直连，Web 走域名 HTTPS。':
      'WireGuard server based on wg-easy with a web UI, one-click client configs and QR codes; UDP direct, web UI over HTTPS.',
    '约 128 MB 内存': '~128 MB RAM',
    '端口 51821': 'Port 51821',
    '已部署': 'Deployed',
    '清除全部记录': 'Clear all records',
    '应用': 'App',
    '部署时间': 'Deployed at',
    '无域名': 'No domain',
    '完成': 'Done',
    '清除': 'Clear',
    '已挂载': 'Mounted',
    '挂载点': 'Mount point',
    '设备': 'Device',
    '总大小': 'Total',
    '已用': 'Used',
    '可用': 'Available',
    '使用率': 'Usage',
    '扩容': 'Expand',
    '交换区': 'Swap',
    '添加交换区': 'Add swap',
    '未启用交换区（没有 swap 分区或 swap 文件）': 'Swap is not enabled (no swap partition or file)',
    '可挂载设备': 'Mountable devices',
    '没有可挂载的空闲设备': 'No free devices to mount',
    '创建备份': 'Create backup',
    '上传备份': 'Upload backup',
    '备份内容：应用 compose 与参数、站点文件、Caddy 配置、crontab / UFW / 容器清单，可选数据卷。文件保存在服务器':
      'Backs up app compose files and parameters, site files, Caddy config, crontab / UFW / container lists, and optionally data volumes. Files are stored on the server',
    '，可下载到本地。': ' and can be downloaded locally.',
    '备份文件': 'Backup file',
    '时间': 'Time',
    '还没有备份。点击右上角「创建备份」生成第一份。': 'No backups yet. Click “Create backup” in the top right to make the first one.',
    '未安装 UFW': 'UFW not installed',
    '在「部署基础环境」里勾选 UFW 防火墙可安装。': 'Install it by checking UFW in “Bootstrap”.',
    '全局参数，存本地 SQLite': 'Global settings stored in local SQLite',
    'Caddy 证书邮箱': 'Caddy certificate email',
    '申请 Let\'s Encrypt 证书时使用，需为可用邮箱。': 'Used for Let\'s Encrypt; must be a reachable address.',
    '默认私钥扫描目录': 'Default key scan directory',
    'SSH 连接代理': 'SSH proxy',
    '作用于所有 SSH 连接（测试、采集、部署、文件、隧道等）。无 scheme 时按 socks5 处理。':
      'Applies to all SSH connections (test, info, deploy, files, tunnels…). URLs without a scheme are treated as socks5.',
    '保存': 'Save',
    '访问令牌': 'Access token',
    '持有该令牌即可访问本机面板。轮换后旧链接与旧令牌立即失效。': 'Anyone with this token can access the local panel. Rotating it invalidates old links and tokens immediately.',
    '轮换': 'Rotate',
    '复制': 'Copy',
    '命令行快捷命令': 'Terminal quick commands',
    '显示在主机内页「命令行」的常用命令区，点击即可填入命令框。': 'Shown in the quick-command area of the host Terminal tab; click to send.',
    '＋ 添加': '+ Add',
    '分组': 'Group',
    '命令': 'Command',
    '版本': 'Version',
    '负载': 'Load',
    '内存': 'Memory',
    '磁盘': 'Disks',
    '块设备': 'Block devices',
    '日志': 'Logs',
    '服务': 'Services',
    '提交前请确认：目标机器已放行 SSH 端口；部署需要 root 或免密 sudo；80/443 未被其他反向代理占用。':
      'Before you start: the target SSH port must be open; deployment needs root or passwordless sudo; ports 80/443 must be free.',
    '清除记录': 'Clear records',
    '扫描私钥': 'Scan keys',
    '只读引用本地目录里的私钥文件，不复制、不上传、明文不入库': 'Read-only references to local key files; never copied, uploaded, or stored in plaintext.',
    '扫描目录': 'Scan directory',
    '开始扫描': 'Scan',
    '权限过宽的私钥只会提示，不会自动改权限。': 'Over-permissive keys are only flagged, never chmodded automatically.',
    '私钥': 'Private key',
    '指纹': 'Fingerprint',
    '备注': 'Note',
    '采集系统信息': 'Collect info',
    '网络与运行时': 'Network & runtime',
    '无 IPv4': 'No IPv4',
    '防火墙（UFW）': 'Firewall (UFW)',
    '未检测到 UFW': 'UFW not detected',
    '主机名': 'Hostname',
    '运行时长': 'Uptime',
    '时间与主机名': 'Time & hostname',
    '服务器时间': 'Server time',
    '与本机': 'vs local',
    '时区': 'Timezone',
    '修改': 'Edit',
    '时间同步（NTP）': 'NTP sync',
    '已同步': 'Synced',
    '基础工具': 'Basic tools',
    '安装缺失工具': 'Install missing tools',
    '已安装': 'Installed',
    '缺失': 'Missing',
    '去应用市场': 'Go to marketplace',
    '去应用市场 →': 'Go to marketplace →',
    '美国': 'United States', '新加坡': 'Singapore', '香港': 'Hong Kong', '日本': 'Japan', '韩国': 'South Korea',
    '德国': 'Germany', '英国': 'United Kingdom', '法国': 'France', '加拿大': 'Canada', '澳大利亚': 'Australia',
    '印度': 'India', '荷兰': 'Netherlands', '俄罗斯': 'Russia', '巴西': 'Brazil', '内网': 'Private network',
    '还没有部署应用': 'No deployed apps yet',
    '连接信息': 'Connection',
    '主机密钥': 'Host key',
    '添加主机': 'Add host',
    '编辑主机': 'Edit host',
    '主机名称': 'Alias',
    'IP 地址': 'IP address',
    '用户名': 'Username',
    '认证方式': 'Authentication',
    '密码': 'Password',
    '选择私钥': 'Select key',
    '取消': 'Cancel',
    '确认': 'Confirm',
    '关闭': 'Close',
    '应用参数': 'App parameters',
    '密钥类参数会加密保存': 'Secret parameters are encrypted',
    '目标 VPS': 'Target VPS',
    '域名（可选，不填则走 IP:端口）': 'Domain (optional; IP:port when empty)',
    '容器端口': 'Container port',
    '部署目录（可选）': 'Deploy directory (optional)',
    '跳过 Caddy（自己已有反向代理）': 'Skip Caddy (already behind a reverse proxy)',
    '编辑应用包': 'Edit package',
    '开始安装': 'Start install',
    '安装': 'Install',
    '扫描': 'Scan',
    '导入': 'Import',
    '重载': 'Reload',
    '启用': 'Enable',
    '停用': 'Disable',
    '批量删除': 'Delete selected',
    '新建文件': 'New file',
    '新建文件夹': 'New folder',
    '上传文件': 'Upload file',
    '上传文件夹': 'Upload folder',
    '下载': 'Download',
    '改名': 'Rename',
    '移动': 'Move',
    '解压': 'Extract',
    '打包下载': 'Download tar',
    '编辑权限': 'Edit permissions',
    '打开': 'Open',
    '断开': 'Disconnect',
    '断开全部': 'Disconnect all',
    '重新连接': 'Reconnect',
    '终端已断开': 'Terminal disconnected',
    '该主机的 SSH 会话已关闭': 'The SSH session for this host has been closed.',
    '最大化': 'Maximize',
    '还原': 'Restore',
    '清屏': 'Clear',
    '复制选中': 'Copy selection',
    '语言 / Language': 'Language / 语言',
    '切换后页面会重新加载。': 'The page will reload after switching.',
    "添加": "Add",
    "重启主机": "Reboot host",
    "确认重启": "Confirm reboot",
    "主机会在约 2 秒后重启，SSH 连接中断，通常 30–60 秒恢复；正在运行的应用会短暂不可用。": "The host reboots in about 2 seconds, the SSH connection drops, and it usually comes back in 30–60 seconds; running apps will be briefly unavailable.",
    "香港-01": "Hong Kong-01",
    "别名": "Alias",
    "IP / 域名": "IP / domain",
    "SSH 端口": "SSH port",
    "地区（可选）": "Region (optional)",
    "国家代码": "Country code",
    "留空自动解析，如 香港": "Leave empty to auto-detect, e.g. Hong Kong",
    "HK（国旗用，可留空）": "HK (for flag, optional)",
    "密钥认证": "Key auth",
    "密码认证": "Password auth",
    "（尚未扫描到私钥）": "(no scanned keys yet)",
    "没有合适的私钥？去「SSH 私钥」页扫描目录。": "No suitable key? Scan a directory on the SSH Keys page.",
    "登录密码": "Login password",
    "留空表示不修改": "Leave blank to keep unchanged",
    "SSH 登录密码": "SSH password",
    "密码落库前用本机 secret.key 做 AES-GCM 加密。": "The password is AES-GCM encrypted with the local secret.key before it is stored.",
    "密码会用本机 secret.key 加密后存 SQLite。": "The password is encrypted with the local secret.key and stored in SQLite.",
    "需要私钥密码": "Key passphrase required",
    "请输入私钥密码": "Enter the key passphrase",
    "私钥密码（用于本次连接）": "Key passphrase (this connection only)",
    "安装 Docker 与 Compose 插件": "Install Docker and the Compose plugin",
    "安装 Caddy 网关（自动 HTTPS）": "Install the Caddy gateway (auto HTTPS)",
    "安装 UFW 防火墙（放行 SSH 端口）": "Install UFW (allow the SSH port)",
    "安装基础工具（unzip、git 等）": "Install basic tools (unzip, git, …)",
    "正在安装…": "Installing…",
    "主机未安装容器引擎，请先「部署基础环境」": "Docker is not installed on this host; run “Bootstrap” first.",
    "主机未安装 Caddy，请先「部署基础环境」": "Caddy is not installed on this host; run “Bootstrap” first.",
    "主机未安装 UFW，请先「部署基础环境」并勾选防火墙": "UFW is not installed on this host; run “Bootstrap” and check the firewall option.",
    "全部已安装": "All installed",
    "重命名": "Rename",
    "新名称": "New name",
    "名称不能包含 /": "Name cannot contain /",
    "例如 web-sg-01": "e.g. web-sg-01",
    "请选择时区": "Select a timezone",
    "例如 0 3 * * * 或 @reboot": "e.g. 0 3 * * * or @reboot",
    "时间表达式": "Schedule",
    "每小时整点": "Hourly",
    "每 10 分钟": "Every 10 minutes",
    "每周一 03:00": "Mondays 03:00",
    "开机启动": "On boot",
    "每天 00:00": "Daily 00:00",
    "自定义": "Custom",
    "添加任务": "Add task",
    "没有采集到网卡信息": "No NIC information collected",
    "暂无工具信息": "No tool information",
    "重新采集系统信息后显示": "Shown after collecting system information",
    "读取失败": "Read failed",
    "采集失败": "Collection failed",
    "新窗口打开 ↗": "Open in new tab ↗",
    "还没有站点": "No sites yet",
    "站点": "Site",
    "上传中…": "Uploading…",
    "上传失败：": "Upload failed: ",
    "恢复失败：": "Restore failed: ",
    "删除备份": "Delete backup",
    "文件名需符合 opsbox-backup-YYYYMMDD-HHMMSS.tar": "Filename must match opsbox-backup-YYYYMMDD-HHMMSS.tar",
    "全选（SSH 规则除外）": "Select all (except SSH rules)",
    "端口 / 服务（支持范围）": "Port / service (ranges supported)",
    "例如 8080/tcp、6000:6007/tcp、443、OpenSSH": "e.g. 8080/tcp, 6000:6007/tcp, 443, OpenSSH",
    "来源（可选）": "Source (optional)",
    "留空为任意来源，或 1.2.3.4": "Leave empty for any source, or 1.2.3.4",
    "已选": "Selected",
    "清空选择": "Clear selection",
    "未安装容器引擎": "Docker not installed",
    "镜像名": "Image name",
    "开始拉取": "Pull",
    "镜像名不能为空": "Image name is required",
    "迁移容器数据目录": "Migrate Docker data directory",
    "目标目录（建议在数据盘上）": "Target directory (ideally on a data disk)",
    "下一步": "Next",
    "迁移期间会停止 Docker；完成后自动启动原运行中的容器，旧数据保留。": "Docker stops during migration; running containers restart afterwards and old data is kept.",
    "目标目录必须是绝对路径": "Target directory must be an absolute path",
    "开始迁移": "Start migration",
    "读取中…": "Loading…",
    "挂载点必须是绝对路径": "Mount point must be an absolute path",
    "设备不存在，请刷新": "Device not found; refresh",
    "设备未格式化，请勾选格式化": "Device is not formatted; check “format”",
    "格式化并挂载": "Format and mount",
    "清空": "Clear",
    "留空=公网可访问；多个用逗号分隔，如 1.2.3.4,10.0.0.0/8": "Empty = public; separate multiple with commas, e.g. 1.2.3.4,10.0.0.0/8",
    "留空表示不限制": "Empty means no limit",
    "必装": "Required",
    "Caddy 网关": "Caddy gateway",
    "UFW 防火墙": "UFW firewall",
    "主机不存在，请刷新后重试": "Host not found; refresh and retry",
    "先在终端里选中文本再复制": "Select text in the terminal first",
    "已复制选中内容": "Selection copied",
    "复制失败": "Copy failed",
    "正在刷新…": "Refreshing…",
    "删除主机": "Delete host",
    "仅删除本地记录，不会动 VPS 上的任何东西。": "Only removes the local record; nothing on the VPS is touched.",
    "请输入 token": "Enter token",
    "创建中…": "Creating…",
    "开始部署": "Deploy",
    "如 git.example.com": "e.g. git.example.com",
    "请填写": "Please fill in",
    "先选择主机": "Select a host first",
    "请填写域名，或勾选跳过 Caddy": "Enter a domain, or check “skip Caddy”",
    "关闭该主机的 SSH 会话": "Close this host’s SSH session",
    "缩小字号": "Smaller font",
    "放大字号": "Larger font",
    "运行中": "Running",
    "已停止": "Stopped",
    "未同步": "Not synced",
    "全部": "All",
    "小时": "h",
    "天": "d",
    "分钟": "min",
    "秒": "s",
    "当前": "Current",
    "保持中": "Active",
    "已断开": "Disconnected",
    "有密码": "Encrypted",
    "文件缺失": "File missing",
    "连接成功": "Connected",
    "正在连接…": "Connecting…"
  };

  const COUNTRY = {
    '美国': 'United States', '新加坡': 'Singapore', '香港': 'Hong Kong', '日本': 'Japan', '韩国': 'South Korea',
    '德国': 'Germany', '英国': 'United Kingdom', '法国': 'France', '加拿大': 'Canada', '澳大利亚': 'Australia',
    '印度': 'India', '荷兰': 'Netherlands', '俄罗斯': 'Russia', '巴西': 'Brazil', '内网': 'Private network'
  };
  function trCountry(s) {
    for (const k in COUNTRY) if (s.indexOf(k) >= 0) return s.replace(k, COUNTRY[k]);
    return s;
  }

  // 带变量的动态文案：正则匹配后整句替换（$1 保留原值）。
  const PATTERNS = [
    [/^版本 (\S+) · 数据目录与密钥文件在本机，所有操作走 SSH 直连，VPS 不安装任何 agent。$/,
      'Version $1 · data directory and keys stay on this machine; every operation goes over SSH, and no agent runs on the VPS.'],
    [/^检查于 (.+)$/, 'Checked at $1'],
    [/^(\d+) 台主机 ·$/, '$1 hosts ·'],
    [/^(\d+) 个应用$/, '$1 apps'],
    [/^(\d+) 台$/, '$1'],
    [/^(\d+) 个$/, '$1'],
    [/^采集时刻 (.+)$/, 'Collected at $1'],
    [/^认证 (密码|密钥) · (.+)$/, (all, a, b) => `Auth ${a === '密码' ? 'password' : 'key'} · ${b}`],
    [/^(· )(.*?) · 认证 (密码|密钥) ·$/, (all, pre, region, kind) => `${pre}${trCountry(region)} · Auth ${kind === '密码' ? 'password' : 'key'} ·`],
    [/^(.*?)(美国|新加坡|香港|日本|韩国|德国|英国|法国|加拿大|澳大利亚|印度|荷兰|俄罗斯|巴西|内网)$/, (all, pre, name) => pre + trCountry(name)],
    [/^确定重启$/, 'Reboot'],
    [/^（(.+)）？$/, '($1)?'],
    [/^刚刚$/, 'just now'],
    [/^(\d+) 秒前$/, '$1s ago'],
    [/^(\d+) 分钟前$/, '$1m ago'],
    [/^(\d+) 小时前$/, '$1h ago'],
    [/^(\d+) 天前$/, '$1d ago'],
    [/^(\d+) 容器 \/ (\d+) 镜像$/, '$1 containers / $2 images'],
    [/^约 (\d+) MB 内存$/, '~$1 MB RAM'],
    [/^(\d+) 个挂载点$/, '$1 mount points'],
    [/^(\d+) 个缺失$/, '$1 missing'],
    [/^(\d+) 核 \/ (.+)$/, '$1 vCPU / $2'],
    [/^端口 (\d+)$/, 'Port $1'],
    [/^版本 (.+)$/, 'Version $1'],
    [/^当前主机：(.+)$/, 'Current host: $1'],
    [/^来自 (\d+) 台主机的 Caddy 站点，共 (\d+) 个$/, 'Caddy sites from $1 hosts, $2 total']
  ];
  const KEY = 'opsbox.lang';
  function lang() {
    try {
      const u = new URLSearchParams(location.search).get('lang');
      if (u === 'en' || u === 'zh') { localStorage.setItem(KEY, u); return u; }
    } catch (e) {}
    return localStorage.getItem(KEY) || 'zh';
  }
  window.opsboxLang = lang;
  window.opsboxT = function (s) { return lang() === 'en' ? (EN[s] || s) : s; };

  const SKIP_TAGS = { SCRIPT: 1, STYLE: 1, PRE: 1, CODE: 1, TEXTAREA: 1 };
  function skip(el) {
    if (!el) return true;
    if (SKIP_TAGS[el.tagName]) return true;
    if (el.classList && (el.classList.contains('xterm') || el.classList.contains('term') || el.classList.contains('no-i18n'))) return true;
    return false;
  }
  function trText(node) {
    const raw = node.nodeValue;
    if (!raw) return;
    const m = raw.match(/^(\s*)([\s\S]*?)(\s*)$/);
    if (!m) return;
    let out = EN[m[2]];
    if (!out) {
      for (const [re, to] of PATTERNS) {
        if (re.test(m[2])) {
          out = typeof to === 'function' ? m[2].replace(re, to) : m[2].replace(re, to);
          break;
        }
      }
    }
    if (out && out !== m[2]) node.nodeValue = m[1] + out + m[3];
  }
  function walk(root) {
    if (!root) return;
    if (root.nodeType === 3) {
      if (!skip(root.parentElement)) trText(root);
      return;
    }
    if (root.nodeType !== 1 || skip(root)) return;
    for (let n = root.firstChild; n; n = n.nextSibling) walk(n);
  }
  function attrs(root) {
    if (!root || root.nodeType !== 1 || skip(root)) return;
    const nodes = root.querySelectorAll ? root.querySelectorAll('[placeholder],[title],[aria-label]') : [];
    nodes.forEach(el => {
      if (skip(el)) return;
      ['placeholder', 'title', 'aria-label'].forEach(a => {
        const v = el.getAttribute(a);
        if (v && EN[v] && EN[v] !== v) el.setAttribute(a, EN[v]);
      });
    });
  }
  function translate(root) {
    if (lang() !== 'en') return;
    walk(root || document.body);
    attrs(root || document.body);
    if (EN[document.title]) document.title = EN[document.title];
  }
  window.applyI18n = translate;

  let timer = null;
  function schedule() {
    clearTimeout(timer);
    timer = setTimeout(() => translate(document.body), 40);
  }
  function boot() {
    translate(document.body);
    new MutationObserver(schedule).observe(document.body, { childList: true, subtree: true, characterData: true });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot);
  else boot();
})();
