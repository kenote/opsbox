![CI](https://github.com/kenote/opsbox/actions/workflows/ci.yml/badge.svg)
![Release](https://github.com/kenote/opsbox/actions/workflows/release.yml/badge.svg)

[English](README.md) | 简体中文

# OpsBox · 本地运维台

在本地跑的单用户运维工具：读取本机 SSH 私钥，连上 VPS 做基础环境部署、系统信息采集、应用一键安装、站点与文件管理。**程序跑在你自己的电脑，不部署到 VPS；被管服务器不需要装 agent。**

## 特性

| 模块 | 能力 |
| --- | --- |
| 主机 | SSH 与 FTP/FTPS 主机增删改查；密码或 SSH 私钥认证、主机密钥 TOFU 校验、连接测试；SSH 可走系统代理 / 环境变量 / SOCKS5 / HTTP 代理；FTP 主机有独立文件管理（浏览 / 上传 / 下载 / 重命名 / 删除） |
| 系统信息 | 一条 SSH 会话采集系统 / CPU / 内存 / 磁盘 / 网络 / Docker / Caddy / UFW / 时间与主机名，兼容精简系统 |
| 基础环境 | 一键在 Ubuntu/Debian 安装 Docker + Compose、Caddy、UFW、常用工具（unzip/zip/tar/rsync 等），幂等、实时日志 |
| 应用市场 | 内置 19 个应用包（Git、邮件、VPN、博客、网盘、图床等）；支持自定义包编辑 / 导入 / 导出 / 删除 |
| 部署 | 选主机、域名（可选，不填走 IP:端口）、端口、部署目录；渲染 compose、拉镜像、起容器、健康检查、初始化命令、可选 Caddy 站点 |
| 应用管理 | 通过 SSH 隧道打开应用、升级 / 回滚（保留 compose 快照）、版本历史、查看参数、重启、容器日志、清理部署记录；已部署应用配置可导出 / 导入备份与迁移 |
| 站点 | Caddy 站点增删改、静态站点上传 zip、IP:端口、目录浏览、访问白名单、CORS、访问日志、按 UFW 同步端口 |
| 文件 | 目录树、断点续传分片上传（大文件）、上传文件夹、新建 / 改名 / 移动 / 复制 / 删除、权限、打包下载、在线解压、软链接 |
| 容器 | 容器启停 / 重启 / 日志 / 删除、镜像拉取与清理、数据目录迁移、镜像源、卷与网络管理 |
| 磁盘 | 挂载、重新挂载、卸载、扩容（含 LVM 与滑块）、交换区管理 |
| 防火墙 | UFW 规则查看 / 允许 / 删除 / 批量删除、启用停用、重启、重载，SSH 端口保护 |
| 计划任务 | crontab 查看、添加、停用 / 启用、删除 |
| 备份 | 应用配置 / 站点 / 静态文件 / 可选数据卷打包备份，下载、上传恢复、删除 |
| 系统体检 | 磁盘 / inode / 负载 / 内存 / Docker / Caddy / NTP / 失败服务检查与一键修复 |
| 终端 | 浏览器内 xterm.js 交互式 SSH 终端（按主机），切页签 / 切主机保持会话，有独立的终端管理页 |

## 界面

| 主机 | 应用市场 |
| :---: | :---: |
| ![主机列表](docs/screenshots/hosts.png) | ![应用市场](docs/screenshots/apps.png) |
| **应用列表** | **部署向导** |
| ![应用列表](docs/screenshots/apps-list.png) | ![部署向导](docs/screenshots/deploy.png) |
| **应用详情** | **主机详情** |
| ![应用详情](docs/screenshots/app-detail.png) | ![主机详情](docs/screenshots/host-detail.png) |

## 快速开始

### 方式一：下载预编译包

从 [Releases](https://github.com/kenote/opsbox/releases/latest) 按平台下载：macOS / Linux 是 `opsbox_<版本>_<系统>_<架构>.tar.gz`，Windows 是 `opsbox_<版本>_windows_<架构>.zip`。

```bash
# macOS / Linux
tar -xzf opsbox_v0.10.3_darwin_arm64.tar.gz
./opsbox
```

```powershell
# Windows PowerShell
Expand-Archive opsbox_v0.10.3_windows_amd64.zip -DestinationPath .
.\opsbox.exe
```

macOS 未签名，首次打开若被拦截，执行一次 `xattr -d com.apple.quarantine ./opsbox`；Windows 若弹 SmartScreen，点「更多信息 → 仍要运行」。

如需校验下载完整性，对比同页的 `checksums.txt`。

### 方式二：Homebrew（macOS / Linux）

Tap 仓库是 [kenote/homebrew-opsbox](https://github.com/kenote/homebrew-opsbox)，每次发版后会自动更新：

```bash
brew tap kenote/opsbox
brew trust kenote/opsbox   # Homebrew 7+ 需要先信任第三方 tap
brew install opsbox        # 同时安装 opsbox 与 opsboxctl
opsbox
```

之后 `brew upgrade opsbox` 即可升级；formula 会按你的平台下载对应的预编译发行包。

### 方式三：从源码构建

需要 Go 1.23+（`go.mod` 里的最低版本）。Windows 用 `go build -o bin\opsbox.exe ./cmd\opsbox`，`make` 目标仅适用于 macOS/Linux。

```bash
git clone https://github.com/kenote/opsbox.git
cd opsbox
make build     # 产出 bin/opsbox 与 bin/opsboxctl
./bin/opsbox   # 默认监听 127.0.0.1 随机端口
```

终端会打印带 token 的地址，例如：

```
管理地址: http://127.0.0.1:49731/?token=xxxx
数据目录: /Users/you/.opsbox
```

浏览器打开即可。常用参数：

```bash
./bin/opsbox -addr 127.0.0.1:7788 -data ~/.opsbox -no-open
```

## 数据与安全

- 数据目录默认 `~/.opsbox`：`opsbox.db`（SQLite）、`secret.key`（AES-256-GCM 加密主机密码/参数）、`token`（访问令牌）、`packages/`（自定义应用包）。
- 只监听 `127.0.0.1`，启动时生成随机 token；可用 `settings` 页轮换令牌。
- 私钥只在原地读取（类型/位数/指纹/passphrase 标记），不复制、不上传。
- 主机首次连接记录 SSH 主机密钥指纹（TOFU），之后不匹配直接拒绝。
- 应用参数里的密钥类字段在本地加密保存。
- 安全模型与漏洞报告方式见 [SECURITY.zh-CN.md](SECURITY.zh-CN.md)。

## 内置应用包

应用包 = `manifest.yaml` + `compose.yaml.tmpl`，模板变量 `.Domain` / `.Port` / `.Host` / `.Image` / `.Container` / `{{ .P "key" }}`。

| 包 | 说明 |
| --- | --- |
| `gitea` | 轻量 Git 托管；填域名走 HTTPS，不填走 IP:端口 |
| `joplin` | 自托管 Joplin 同步服务（PostgreSQL）；在 Joplin 客户端里填它的地址 |
| `wireguard` | WireGuard + wg-easy Web 管理；无需域名，走 SSH 隧道打开 |
| `hermes-agent` | Nous Research Hermes Agent；默认接 DeepSeek，可改 OpenRouter |
| `shiqu` | 石渠个人云盘：api + downloader + PostgreSQL |
| `ftp` | 轻量 vsftpd，带 Web 用户管理列表 |
| `openbot` | Nightly Labs OpenBot AI Agent 服务端（Electron）；无 Web 界面，用 `docker exec -it opsbox-openbot openbot login` 登录 |
| `l2tp` | L2TP/IPsec VPN（hwdsl2）；需要 host 网络与内核模块，无需域名 |
| `bitwarden` | Vaultwarden（兼容 Bitwarden 的密码库）；单容器，需要域名才能走 HTTPS |
| `rustdesk` | RustDesk ID / 中继服务器（hbbs + hbbr），端口 21115-21119；无需域名 |
| `webtop` | LinuxServer Webtop（XFCE）浏览器桌面，走 HTTPS；镜像约 2 GB，建议 4 GB+ 内存 |
| `mail` | Mailu 邮件服务器（2.0.38）：SMTP/IMAP 收信、Roundcube 网页邮箱、管理后台；发信走你自己的 SMTP 中继（适用于 25 端口被封的 VPS）；复用 OpsBox 的 Caddy 证书 |
| `frps` | frp 服务端（snowdreamtech/frps）；frpc 用 bindPort 连接，仪表盘只监听 127.0.0.1（走 SSH 隧道或域名） |
| `frpc` | frp 客户端（snowdreamtech/frpc）；部署在内网主机上，把本机端口通过 frps 暴露出去 |
| `halo` | Halo 2 博客/CMS（Java）：后台在 `/console`，有主题和插件；默认内置 H2 数据库，可用 `db_type` 选 PostgreSQL 16 / MySQL 8 |
| `navidrome` | Navidrome 音乐流媒体服务（Subsonic/OpenSubsonic）；网页端 + 手机 App，音乐文件放在数据目录下 |
| `wordpress` | WordPress + MariaDB：经典博客/CMS，主题插件生态最大，首次访问进入安装向导 |
| `svn` | Subversion 服务（HTTP，Apache httpd + mod_dav_svn，80 端口映射到指定主机端口）：自动建 `repo`，Basic 认证；可在应用详情页管理仓库（新增/删除）和全局用户（增删改密码） |
| `lskypro` | Lsky Pro 图床（PHP + MySQL）：自动完成安装与管理员初始化；填域名走 HTTPS，不填走 IP:端口 |

## 目录结构

```
cmd/opsbox        服务入口
cmd/opsboxctl     命令行客户端
internal/api      HTTP 接口（主机/部署/站点/文件/容器/防火墙/备份/体检…）
internal/deploy   部署、基础环境、Caddy 接线
internal/packages 应用包解析与内置包
internal/sshx     SSH 连接、执行、系统信息采集
internal/store    SQLite 存储与加密
web               嵌入式前端（原生 JS，无构建步骤）
```

## 开发

```bash
make test      # go test ./...
make vet       # go vet ./...
make build     # 构建两个二进制
```

前端是 `web/app.js + styles.css + index.html`，通过 `go:embed` 打包，改完重新 `make build` 即可，没有 node 构建步骤。

## 常见问题

**为什么不做成 SaaS / 远程代理？** 私钥不出本机，服务器也不需要装 agent；程序崩了不影响业务。

**支持哪些服务器系统？** 基础环境目前只适配 Ubuntu / Debian（apt）；其他发行版需要手动装 Docker 与 Caddy，文件、容器、站点等 SSH 能力仍可用。

**数据存在哪？** 默认 `~/.opsbox`，备份目录里包含 SQLite、加密密钥和访问令牌；换机时复制整个目录即可。

**应用包从哪来？** 内置 19 个应用包（Gitea、Joplin、WireGuard、Hermes Agent、Shiqu、FTP、Halo、WordPress、Mailu、SVN、Lsky Pro 等），也可以自己写 `manifest.yaml` + `compose.yaml.tmpl` 后在应用市场导入 zip。

## 路线图

- 站点证书真机验证（需要真实域名）
- 多主机批量操作

## 贡献

欢迎 Issue 与 Pull Request，请先看 [CONTRIBUTING.zh-CN.md](CONTRIBUTING.zh-CN.md) 与[行为准则](CODE_OF_CONDUCT.zh-CN.md)。

## 许可证

[MIT](LICENSE)
