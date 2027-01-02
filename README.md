![CI](https://github.com/kenote/opsbox/actions/workflows/ci.yml/badge.svg)
![Release](https://github.com/kenote/opsbox/actions/workflows/release.yml/badge.svg)

# OpsBox · Local Ops Console

English | [简体中文](README.zh-CN.md)

A single-user ops tool that runs on your own machine: it reads SSH keys that already exist on your laptop, connects to your VPS to bootstrap the base environment, collect system information, install apps with one click, and manage sites, files, containers and firewalls.

**OpsBox runs locally — it is never deployed to the VPS, and managed servers need no agent.**

## Features

| Module | Capabilities |
| --- | --- |
| Hosts | CRUD for SSH and FTP/FTPS hosts; password or SSH-key auth, host-key TOFU verification, connection test; SSH through system proxy / env vars / SOCKS5 / HTTP proxy. FTP hosts get a dedicated file manager (browse / upload / download / rename / delete) |
| System info | One SSH session collects OS / CPU / memory / disks / network / Docker / Caddy / UFW / time and hostname; tolerant of minimal systems |
| Base environment | One-click install of Docker + Compose, Caddy, UFW and common tools (unzip/zip/tar/rsync) on Ubuntu/Debian; idempotent with live logs |
| App marketplace | 20 built-in packages (Git, mail, VPN, proxy, blog, cloud, image hosting and more); custom packages can be edited / imported / exported / deleted |
| Deploy | Pick a host, optional domain (IP:port when empty), port and deploy directory; renders compose, pulls the image, starts containers, runs health checks and init commands, optionally creates a Caddy site |
| App management | Open apps over SSH tunnels, upgrade / rollback with compose snapshots, version history, view parameters, restart, container logs, clean up deployment records; export / import deployed app configs for backup or migration |
| Sites | Manage Caddy sites, upload static-site zips, IP:port sites, directory browsing, IP allow-lists, access logs, UFW port sync |
| Files | Directory tree, resumable chunked uploads for large files, folder upload, create/rename/move/copy/delete, permissions, tar download, online extraction, system-directory protection |
| Containers | Start/stop/restart/logs/remove containers, pull and prune images, migrate the data directory, registry mirrors, volumes and networks |
| Disks | Mount, expand (including LVM and a size slider), swap management |
| Firewall | View/allow/delete/batch-delete UFW rules, enable/disable, restart, reload, SSH-port protection |
| Cron | View, add, disable/enable and delete crontab entries |
| Backup | Package app configs, sites, static files and optional data volumes; download, upload-and-restore, delete |
| Health check | Disk/inode/load/memory/Docker/Caddy/NTP/failed-service checks with one-click fixes |
| Terminal | Interactive xterm.js SSH terminal per host, persistent sessions across page switches, with a session manager |

## Screenshots

| Hosts | App marketplace |
| :---: | :---: |
| ![Host list](docs/screenshots/hosts.png) | ![App marketplace](docs/screenshots/apps.png) |
| **App list** | **Deploy wizard** |
| ![App list](docs/screenshots/apps-list.png) | ![Deploy wizard](docs/screenshots/deploy.png) |
| **App detail** | **Host detail** |
| ![App detail](docs/screenshots/app-detail.png) | ![Host detail](docs/screenshots/host-detail.png) |

## Quick start

### Option 1: download a release

Grab the archive for your platform from [Releases](https://github.com/kenote/opsbox/releases/latest): macOS / Linux use `opsbox_<version>_<os>_<arch>.tar.gz`, Windows uses `opsbox_<version>_windows_<arch>.zip`.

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

The macOS build is unsigned; if Gatekeeper blocks it, run `xattr -d com.apple.quarantine ./opsbox` once. On Windows, choose “More info → Run anyway” if SmartScreen appears.

To verify a download, compare it against the `checksums.txt` on the same release page.

### Option 2: Homebrew (macOS / Linux)

The tap is [kenote/homebrew-opsbox](https://github.com/kenote/homebrew-opsbox) and is refreshed automatically on every release:

```bash
brew tap kenote/opsbox
brew trust kenote/opsbox   # Homebrew 7+ requires trusting third-party taps
brew install opsbox        # installs both opsbox and opsboxctl
opsbox
```

`brew upgrade opsbox` picks up new releases. The formula downloads the prebuilt release archive for your platform.

### Option 3: build from source

Requires Go 1.23+ (minimum in `go.mod`). On Windows use `go build -o bin\opsbox.exe ./cmd\opsbox`; the `make` targets are macOS/Linux only.

```bash
git clone https://github.com/kenote/opsbox.git
cd opsbox
make build     # produces bin/opsbox and bin/opsboxctl
./bin/opsbox   # listens on a random 127.0.0.1 port
```

The terminal prints an address with a token, for example:

```
Management URL: http://127.0.0.1:49731/?token=xxxx
Data directory: /Users/you/.opsbox
```

Open it in a browser. Common flags:

```bash
./bin/opsbox -addr 127.0.0.1:7788 -data ~/.opsbox -no-open
```

## Data & security

- Data directory defaults to `~/.opsbox`: `opsbox.db` (SQLite), `secret.key` (AES-256-GCM key for host passwords and app parameters), `token` (access token) and `packages/` (custom app packages).
- Only listens on `127.0.0.1` with a random token generated at startup; rotate it on the Settings page.
- Private keys are referenced in place (type, bits, fingerprint, passphrase flag) and never copied or uploaded.
- The SSH host key fingerprint is recorded on first connect (TOFU); later mismatches are rejected.
- Secret fields in app parameters are encrypted at rest.
- See [SECURITY.md](SECURITY.md) for the security model and vulnerability reporting.

## Built-in app packages

A package is `manifest.yaml` + `compose.yaml.tmpl`; template variables include `.Domain` / `.Port` / `.Host` / `.Image` / `.Container` / `{{ .P "key" }}`.

| Package | Description |
| --- | --- |
| `gitea` | Lightweight Git hosting; uses HTTPS with a domain, IP:port otherwise |
| `joplin` | Self-hosted Joplin sync server (PostgreSQL); point the Joplin apps at its URL |
| `wireguard` | WireGuard + wg-easy web UI; no domain needed, open it over an SSH tunnel |
| `hermes-agent` | Nous Research Hermes Agent; host network, Dashboard on 127.0.0.1:9119 and gateway/client API on 127.0.0.1:9120; defaults to DeepSeek, can be switched to OpenRouter |
| `shiqu` | Shiqu personal cloud drive: api + downloader + PostgreSQL |
| `ftp` | Lightweight vsftpd with a web-managed user list |
| `openbot` | Nightly Labs OpenBot AI agent server (Electron); no web UI — log in with `docker exec -it opsbox-openbot openbot login` |
| `l2tp` | L2TP/IPsec VPN (hwdsl2); host network + kernel modules required, no domain |
| `bitwarden` | Vaultwarden (Bitwarden-compatible vault); single container, needs a domain for HTTPS |
| `rustdesk` | RustDesk ID/relay server (hbbs + hbbr), ports 21115-21119; no domain needed |
| `webtop` | LinuxServer Webtop (XFCE) browser desktop over HTTPS; ~2 GB image, recommended 4 GB+ RAM |
| `mail` | Mailu mail server (2.0.38): inbound SMTP/IMAP, Roundcube webmail, admin UI; outbound via your SMTP relay (for VPS with port 25 blocked); reuses the OpsBox Caddy certificate |
| `frps` | frp reverse proxy server (snowdreamtech/frps 0.72.0); frpc connects on bindPort, dashboard is bound to 127.0.0.1 (SSH tunnel or domain) |
| `frpc` | frp client (snowdreamtech/frpc 0.72.0, host network); deploy on an internal host to expose local TCP/UDP ports through frps |
| `halo` | Halo 2 blog/CMS (Java): admin console at `/console`, themes and plugins; built-in H2 by default, optional PostgreSQL 16 / MySQL 8 containers via the `db_type` option |
| `navidrome` | Navidrome music streaming server (Subsonic/OpenSubsonic); web UI plus phone apps, music files under the data dir |
| `wordpress` | WordPress with MariaDB: the classic blog/CMS with the largest theme and plugin ecosystem, first visit runs the install wizard |
| `lskypro` | Lsky Pro image hosting (PHP + MySQL): auto-installs and creates the admin; HTTPS with a domain, IP:port otherwise |
| `svn` | Subversion server over HTTP (Apache httpd + mod_dav_svn, port 80 exposed on a chosen host port): auto-creates `repo`, Basic auth; repositories and global users can be managed from the app detail page (add/delete repos, add/remove users, change passwords) |
| `3x-ui` | 3x-ui (Xray multi-protocol panel: VLESS/VMess/Trojan/Shadowsocks/Reality): host network; with a domain Caddy reverse-proxies it over HTTPS (panel on 127.0.0.1), without a domain the panel is served directly at plain `http://IP:port` (no SSL tunnel); import/export subscription; open inbound proxy ports yourself |

## Repository layout

```
cmd/opsbox        server entrypoint
cmd/opsboxctl     CLI client
internal/api      HTTP API (hosts/deploy/sites/files/containers/firewall/backup/health…)
internal/deploy   deployment, base environment, Caddy wiring
internal/packages package parsing and built-in packages
internal/sshx     SSH connections, exec and system-info collection
internal/store    SQLite storage and encryption
web               embedded frontend (vanilla JS, no build step)
```

## Development

```bash
make test      # go test ./...
make vet       # go vet ./...
make build     # build both binaries
```

The frontend is `web/app.js + styles.css + index.html`, embedded with `go:embed`. Change it, run `make build` again — there is no node build step.

## FAQ

**Why not SaaS / a remote agent?** Private keys never leave your machine and servers need no agent; if OpsBox crashes, your services are unaffected.

**Which server OSes are supported?** The base environment currently targets Ubuntu / Debian (apt). Other distributions can still use SSH-based features like files, containers and sites if Docker and Caddy are installed manually.

**Where is data stored?** `~/.opsbox` by default; the directory holds SQLite, the encryption key and the access token. Copy the whole directory to move to another machine.

**Where do app packages come from?** Built-in packages plus your own `manifest.yaml` + `compose.yaml.tmpl`, imported as a zip from the marketplace.

## Roadmap

- Real-domain verification of site certificates
- Multi-host batch operations

## Contributing

Issues and pull requests are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md) and the [Code of Conduct](CODE_OF_CONDUCT.md).

## License

[MIT](LICENSE)
