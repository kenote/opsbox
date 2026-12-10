package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const hostTable = `
CREATE TABLE IF NOT EXISTS host (
  id           TEXT PRIMARY KEY,
  alias        TEXT NOT NULL,
  ip           TEXT NOT NULL,
  port         INTEGER NOT NULL DEFAULT 22,
  protocol     TEXT NOT NULL DEFAULT 'ssh',
  username     TEXT NOT NULL,
  auth_type    TEXT NOT NULL DEFAULT 'key',
  key_id       TEXT NOT NULL DEFAULT '',
  password_enc BLOB,
  host_key_fp  TEXT NOT NULL DEFAULT '',
  status       TEXT NOT NULL DEFAULT 'unknown',
  last_seen_at INTEGER NOT NULL DEFAULT 0,
  os_json      TEXT NOT NULL DEFAULT '',
  region       TEXT NOT NULL DEFAULT '',
  country_code TEXT NOT NULL DEFAULT '',
  group_name   TEXT NOT NULL DEFAULT '',
  created_at   INTEGER NOT NULL,
  UNIQUE(ip, port)
);
`

const schema = hostTable + `

CREATE TABLE IF NOT EXISTS ssh_key (
  id              TEXT PRIMARY KEY,
  path            TEXT NOT NULL UNIQUE,
  name            TEXT NOT NULL,
  key_type        TEXT NOT NULL DEFAULT '',
  bits            INTEGER NOT NULL DEFAULT 0,
  fingerprint     TEXT NOT NULL DEFAULT '',
  has_passphrase  INTEGER NOT NULL DEFAULT 0,
  remark          TEXT NOT NULL DEFAULT '',
  group_name      TEXT NOT NULL DEFAULT '',
  missing         INTEGER NOT NULL DEFAULT 0,
  last_checked_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS operation_log (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  ts          INTEGER NOT NULL,
  action      TEXT NOT NULL,
  target_type TEXT NOT NULL DEFAULT '',
  target_id   TEXT NOT NULL DEFAULT '',
  detail      TEXT NOT NULL DEFAULT '',
  result      TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS setting (
  k TEXT PRIMARY KEY,
  v TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS host_metric (
  host_id   TEXT NOT NULL,
  ts        INTEGER NOT NULL,
  cpu_pct   REAL NOT NULL DEFAULT 0,
  mem_used  INTEGER NOT NULL DEFAULT 0,
  mem_total INTEGER NOT NULL DEFAULT 0,
  disk_json TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_metric ON host_metric(host_id, ts);

CREATE INDEX IF NOT EXISTS idx_log_ts ON operation_log(ts);

CREATE TABLE IF NOT EXISTS deployment (
  id         TEXT PRIMARY KEY,
  host_id    TEXT NOT NULL,
  pkg        TEXT NOT NULL,
  pkg_title  TEXT NOT NULL DEFAULT '',
  version    TEXT NOT NULL DEFAULT '',
  domain     TEXT NOT NULL DEFAULT '',
  port       INTEGER NOT NULL DEFAULT 0,
  dir        TEXT NOT NULL DEFAULT '',
  status     TEXT NOT NULL DEFAULT '',
  params_enc BLOB,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  last_error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_dep_host ON deployment(host_id);

CREATE TABLE IF NOT EXISTS deployment_version (
  id            TEXT PRIMARY KEY,
  deployment_id TEXT NOT NULL,
  image         TEXT NOT NULL DEFAULT '',
  version       TEXT NOT NULL DEFAULT '',
  compose       TEXT NOT NULL DEFAULT '',
  params_enc    BLOB,
  note          TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_depver_dep ON deployment_version(deployment_id);
`

// Store 是本地的 SQLite 存储。
type Store struct {
	db  *sql.DB
	key []byte // 主机密码的本地加密密钥，位于数据目录 secret.key（0600）
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// modernc 驱动写并发有限，单连接足够这个单用户工具。
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	// 兼容旧库：region 列是后加的。
	if _, err := db.Exec(`ALTER TABLE host ADD COLUMN region TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate region: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE host ADD COLUMN country_code TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate country_code: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE host ADD COLUMN protocol TEXT NOT NULL DEFAULT 'ssh'`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate protocol: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE host ADD COLUMN group_name TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate group_name: %w", err)
	}
	if err := ensureColumn(db, "deployment", "kind", "TEXT NOT NULL DEFAULT 'native'"); err != nil {
		return nil, err
	}
	if err := ensureColumn(db, "deployment", "meta", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return nil, err
	}
	if err := migrateHostUnique(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate host unique: %w", err)
	}
	key, err := loadOrCreateKey(filepath.Join(filepath.Dir(path), "secret.key"))
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化本地密钥: %w", err)
	}
	return &Store{db: db, key: key}, nil
}

// loadOrCreateKey 生成/读取本机 AES-256 密钥，用于加密主机密码。

// migrateHostUnique 把旧版 host 表的「ip 全局唯一」改成「(ip, port) 唯一」，
// 这样同一台机器的 SSH / FTP 可以各建一条记录。
// ensureColumn 在缺列时补列，用于轻量迁移。
func ensureColumn(db *sql.DB, table, column, decl string) error {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + decl)
	return err
}

func migrateHostUnique(db *sql.DB) error {
	var uv int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
		return err
	}
	var ddl string
	if err := db.QueryRow(`SELECT COALESCE(sql,'') FROM sqlite_master WHERE type='table' AND name='host'`).Scan(&ddl); err != nil {
		return err
	}
	if uv < 1 && !strings.Contains(ddl, "UNIQUE(ip, port)") {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		create := strings.Replace(hostTable, "CREATE TABLE IF NOT EXISTS host (", "CREATE TABLE host_new (", 1)
		if create == hostTable {
			tx.Rollback()
			return fmt.Errorf("无法构造新 host 表")
		}
		cols := "id, alias, ip, port, protocol, username, auth_type, key_id, password_enc, host_key_fp, status, last_seen_at, os_json, region, country_code, group_name, created_at"
		stmts := []string{
			`ALTER TABLE host RENAME TO host_old`,
			create,
			`INSERT INTO host_new (` + cols + `) SELECT ` + cols + ` FROM host_old`,
			`DROP TABLE host_old`,
			`ALTER TABLE host_new RENAME TO host`,
		}
		for _, q := range stmts {
			if _, err := tx.Exec(q); err != nil {
				tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	_, err := db.Exec(`PRAGMA user_version = 1`)
	return err
}

func loadOrCreateKey(p string) ([]byte, error) {
	if b, err := os.ReadFile(p); err == nil && len(b) == 32 {
		return b, nil
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

// Encrypt 用本地密钥加密敏感字段（AES-256-GCM，nonce 前置）。
func (s *Store) Encrypt(plain string) ([]byte, error) {
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(plain), nil), nil
}

// Decrypt 解密 Encrypt 的结果。
func (s *Store) Decrypt(enc []byte) (string, error) {
	if len(enc) == 0 {
		return "", errors.New("没有保存密码")
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(enc) < gcm.NonceSize() {
		return "", errors.New("密文损坏")
	}
	nonce, ct := enc[:gcm.NonceSize()], enc[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", errors.New("密码解密失败（可能是 secret.key 被替换）")
	}
	return string(plain), nil
}

func (s *Store) Close() error { return s.db.Close() }

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func now() int64 { return time.Now().Unix() }

// ---------- host ----------

type Host struct {
	ID          string `json:"id"`
	Alias       string `json:"alias"`
	IP          string `json:"ip"`
	Port        int    `json:"port"`
	Protocol    string `json:"protocol"`
	Username    string `json:"username"`
	AuthType    string `json:"authType"`
	KeyID       string `json:"keyId"`
	PasswordEnc []byte `json:"-"`
	HostKeyFP   string `json:"hostKeyFp,omitempty"`
	Status      string `json:"status"`
	LastSeenAt  int64  `json:"lastSeenAt"`
	OSJSON      string `json:"osJson,omitempty"`
	Region      string `json:"region,omitempty"`
	CountryCode string `json:"countryCode,omitempty"`
	Group       string `json:"group"`
	CreatedAt   int64  `json:"createdAt"`
}

func (s *Store) ListHosts(ctx context.Context) ([]Host, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, alias, ip, port, protocol, username, auth_type, key_id, password_enc, host_key_fp, status, last_seen_at, os_json, region, country_code, group_name, created_at FROM host ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Host
	for rows.Next() {
		var h Host
		if err := rows.Scan(&h.ID, &h.Alias, &h.IP, &h.Port, &h.Protocol, &h.Username, &h.AuthType, &h.KeyID, &h.PasswordEnc, &h.HostKeyFP, &h.Status, &h.LastSeenAt, &h.OSJSON, &h.Region, &h.CountryCode, &h.Group, &h.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) GetHost(ctx context.Context, id string) (*Host, error) {
	var h Host
	err := s.db.QueryRowContext(ctx, `SELECT id, alias, ip, port, protocol, username, auth_type, key_id, password_enc, host_key_fp, status, last_seen_at, os_json, region, country_code, group_name, created_at FROM host WHERE id = ?`, id).
		Scan(&h.ID, &h.Alias, &h.IP, &h.Port, &h.Protocol, &h.Username, &h.AuthType, &h.KeyID, &h.PasswordEnc, &h.HostKeyFP, &h.Status, &h.LastSeenAt, &h.OSJSON, &h.Region, &h.CountryCode, &h.Group, &h.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &h, err
}

func (s *Store) CreateHost(ctx context.Context, h *Host) error {
	h.ID = newID()
	h.CreatedAt = now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO host (id, alias, ip, port, protocol, username, auth_type, key_id, password_enc, region, country_code, group_name, created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		h.ID, h.Alias, h.IP, h.Port, h.Protocol, h.Username, h.AuthType, h.KeyID, h.PasswordEnc, h.Region, h.CountryCode, h.Group, h.CreatedAt)
	return err
}

func (s *Store) UpdateHostRegion(ctx context.Context, id, region, code string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE host SET region = ?, country_code = ? WHERE id = ?`, region, code, id)
	return err
}

func (s *Store) SaveHost(ctx context.Context, h *Host) error {
	_, err := s.db.ExecContext(ctx, `UPDATE host SET alias=?, ip=?, port=?, protocol=?, username=?, auth_type=?, key_id=?, password_enc=?, host_key_fp=?, status=?, last_seen_at=?, os_json=?, region=?, country_code=?, group_name=? WHERE id=?`,
		h.Alias, h.IP, h.Port, h.Protocol, h.Username, h.AuthType, h.KeyID, h.PasswordEnc, h.HostKeyFP, h.Status, h.LastSeenAt, h.OSJSON, h.Region, h.CountryCode, h.Group, h.ID)
	return err
}

func (s *Store) DeleteHost(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM host WHERE id = ?`, id); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM host_metric WHERE host_id = ?`, id)
	return err
}

// ---------- ssh key ----------

type SSHKey struct {
	ID            string `json:"id"`
	Path          string `json:"path"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	Bits          int    `json:"bits"`
	Fingerprint   string `json:"fingerprint"`
	HasPassphrase bool   `json:"hasPassphrase"`
	Remark        string `json:"remark"`
	Group         string `json:"group"`
	Missing       bool   `json:"missing"`
	LastCheckedAt int64  `json:"lastCheckedAt"`
}

func (s *Store) DeleteAllKeys(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM ssh_key`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) ListKeys(ctx context.Context) ([]SSHKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, path, name, key_type, bits, fingerprint, has_passphrase, remark, group_name, missing, last_checked_at FROM ssh_key ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SSHKey
	for rows.Next() {
		var k SSHKey
		if err := rows.Scan(&k.ID, &k.Path, &k.Name, &k.Type, &k.Bits, &k.Fingerprint, &k.HasPassphrase, &k.Remark, &k.Group, &k.Missing, &k.LastCheckedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) GetKey(ctx context.Context, id string) (*SSHKey, error) {
	var k SSHKey
	err := s.db.QueryRowContext(ctx, `SELECT id, path, name, key_type, bits, fingerprint, has_passphrase, remark, group_name, missing, last_checked_at FROM ssh_key WHERE id = ?`, id).
		Scan(&k.ID, &k.Path, &k.Name, &k.Type, &k.Bits, &k.Fingerprint, &k.HasPassphrase, &k.Remark, &k.Group, &k.Missing, &k.LastCheckedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &k, err
}

// UpsertKey 按路径合并扫描结果；已存在则更新元数据并清除 missing。
func (s *Store) UpsertKey(ctx context.Context, k *SSHKey) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ssh_key (id, path, name, key_type, bits, fingerprint, has_passphrase, missing, last_checked_at)
VALUES (?,?,?,?,?,?,?,0,?)
ON CONFLICT(path) DO UPDATE SET name=excluded.name, key_type=excluded.key_type, bits=excluded.bits,
  fingerprint=excluded.fingerprint, has_passphrase=excluded.has_passphrase, missing=0, last_checked_at=excluded.last_checked_at`,
		newID(), k.Path, k.Name, k.Type, k.Bits, k.Fingerprint, k.HasPassphrase, now())
	return err
}

// MarkMissing 把本次未扫描到的旧路径标记为缺失。
func (s *Store) MarkMissing(ctx context.Context, seen []string) error {
	rows, err := s.db.QueryContext(ctx, `SELECT path FROM ssh_key WHERE missing = 0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	seenSet := make(map[string]bool, len(seen))
	for _, p := range seen {
		seenSet[p] = true
	}
	var gone []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return err
		}
		if !seenSet[p] {
			gone = append(gone, p)
		}
	}
	for _, p := range gone {
		if _, err := s.db.ExecContext(ctx, `UPDATE ssh_key SET missing = 1 WHERE path = ?`, p); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Store) UpdateKeyMeta(ctx context.Context, id, remark, group string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE ssh_key SET remark = ?, group_name = ? WHERE id = ?`, remark, group, id)
	return err
}

// ---------- settings ----------

func (s *Store) GetSetting(ctx context.Context, k, def string) string {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT v FROM setting WHERE k = ?`, k).Scan(&v)
	if err != nil {
		return def
	}
	return v
}

func (s *Store) SetSetting(ctx context.Context, k, v string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO setting (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, k, v)
	return err
}

func (s *Store) AllSettings(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT k, v FROM setting`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// ---------- operation log ----------

type OpLog struct {
	ID         int64  `json:"id"`
	TS         int64  `json:"ts"`
	Action     string `json:"action"`
	TargetType string `json:"targetType"`
	TargetID   string `json:"targetId"`
	Detail     string `json:"detail"`
	Result     string `json:"result"`
	DurationMS int64  `json:"durationMs"`
}

func (s *Store) AddLog(ctx context.Context, l OpLog) {
	if l.TS == 0 {
		l.TS = now()
	}
	_, _ = s.db.ExecContext(ctx, `INSERT INTO operation_log (ts, action, target_type, target_id, detail, result, duration_ms) VALUES (?,?,?,?,?,?,?)`,
		l.TS, l.Action, l.TargetType, l.TargetID, l.Detail, l.Result, l.DurationMS)
}

func (s *Store) ListLogs(ctx context.Context, limit int) ([]OpLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, ts, action, target_type, target_id, detail, result, duration_ms FROM operation_log ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OpLog
	for rows.Next() {
		var l OpLog
		if err := rows.Scan(&l.ID, &l.TS, &l.Action, &l.TargetType, &l.TargetID, &l.Detail, &l.Result, &l.DurationMS); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ---------- deployment ----------

// Deployment 是一条应用部署记录。参数里可能含密钥，用本地密钥加密后存 params_enc。
type Deployment struct {
	ID        string `json:"id"`
	HostID    string `json:"hostId"`
	Pkg       string `json:"pkg"`
	PkgTitle  string `json:"pkgTitle"`
	Version   string `json:"version"`
	Domain    string `json:"domain"`
	Port      int    `json:"port"`
	Dir       string `json:"dir"`
	Status    string `json:"status"`
	ParamsEnc []byte `json:"-"`
	Kind      string `json:"kind"`
	Meta      string `json:"-"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
	LastError string `json:"lastError,omitempty"`
}

func (s *Store) CreateDeployment(ctx context.Context, d *Deployment) error {
	d.ID = newID()
	d.CreatedAt = now()
	d.UpdatedAt = d.CreatedAt
	if d.Kind == "" {
		d.Kind = "native"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO deployment (id, host_id, pkg, pkg_title, version, domain, port, dir, status, params_enc, kind, meta, created_at, updated_at, last_error)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		d.ID, d.HostID, d.Pkg, d.PkgTitle, d.Version, d.Domain, d.Port, d.Dir, d.Status, d.ParamsEnc, d.Kind, d.Meta, d.CreatedAt, d.UpdatedAt, d.LastError)
	return err
}

func (s *Store) GetDeployment(ctx context.Context, id string) (*Deployment, error) {
	var d Deployment
	err := s.db.QueryRowContext(ctx, `SELECT id, host_id, pkg, pkg_title, version, domain, port, dir, status, params_enc, kind, meta, created_at, updated_at, last_error FROM deployment WHERE id = ?`, id).
		Scan(&d.ID, &d.HostID, &d.Pkg, &d.PkgTitle, &d.Version, &d.Domain, &d.Port, &d.Dir, &d.Status, &d.ParamsEnc, &d.Kind, &d.Meta, &d.CreatedAt, &d.UpdatedAt, &d.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &d, err
}

func (s *Store) ListDeployments(ctx context.Context, hostID string) ([]Deployment, error) {
	q := `SELECT id, host_id, pkg, pkg_title, version, domain, port, dir, status, params_enc, kind, meta, created_at, updated_at, last_error FROM deployment`
	args := []any{}
	if hostID != "" {
		q += ` WHERE host_id = ?`
		args = append(args, hostID)
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Deployment
	for rows.Next() {
		var d Deployment
		if err := rows.Scan(&d.ID, &d.HostID, &d.Pkg, &d.PkgTitle, &d.Version, &d.Domain, &d.Port, &d.Dir, &d.Status, &d.ParamsEnc, &d.Kind, &d.Meta, &d.CreatedAt, &d.UpdatedAt, &d.LastError); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) UpdateDeploymentPort(ctx context.Context, id string, port int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE deployment SET port = ?, updated_at = ? WHERE id = ?`, port, now(), id)
	return err
}

func (s *Store) UpdateDeploymentDomain(ctx context.Context, id, domain string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE deployment SET domain = ?, updated_at = ? WHERE id = ?`, domain, now(), id)
	return err
}

func (s *Store) UpdateDeployment(ctx context.Context, d *Deployment) error {
	d.UpdatedAt = now()
	_, err := s.db.ExecContext(ctx, `UPDATE deployment SET pkg_title=?, version=?, status=?, domain=?, port=?, dir=?, last_error=?, params_enc=?, updated_at=? WHERE id=?`,
		d.PkgTitle, d.Version, d.Status, d.Domain, d.Port, d.Dir, d.LastError, d.ParamsEnc, d.UpdatedAt, d.ID)
	return err
}

// DeleteDeployment 删除本地部署记录，不影响远端容器与数据。
func (s *Store) DeleteDeployment(ctx context.Context, id string) error {
	_, _ = s.db.ExecContext(ctx, `DELETE FROM deployment_version WHERE deployment_id=?`, id)
	res, err := s.db.ExecContext(ctx, `DELETE FROM deployment WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) SetDeploymentStatus(ctx context.Context, id, status, lastErr string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE deployment SET status=?, last_error=?, updated_at=? WHERE id=?`, status, lastErr, now(), id)
	return err
}

func (s *Store) SetDeploymentVersion(ctx context.Context, id, version string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE deployment SET version=?, updated_at=? WHERE id=?`, version, now(), id)
	return err
}

// DeploymentVersion 是一次升级前的快照：compose 内容 + 镜像 + 版本号，用于回滚。
type DeploymentVersion struct {
	ID           string `json:"id"`
	DeploymentID string `json:"deploymentId"`
	Image        string `json:"image"`
	Version      string `json:"version"`
	Compose      string `json:"-"`
	ParamsEnc    []byte `json:"-"`
	Note         string `json:"note"`
	CreatedAt    int64  `json:"createdAt"`
}

func (s *Store) AddDeploymentVersion(ctx context.Context, v *DeploymentVersion) error {
	v.ID = newID()
	v.CreatedAt = now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO deployment_version (id, deployment_id, image, version, compose, params_enc, note, created_at)
VALUES (?,?,?,?,?,?,?,?)`, v.ID, v.DeploymentID, v.Image, v.Version, v.Compose, v.ParamsEnc, v.Note, v.CreatedAt)
	return err
}

func (s *Store) ListDeploymentVersions(ctx context.Context, depID string, limit int) ([]DeploymentVersion, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, deployment_id, image, version, note, created_at FROM deployment_version WHERE deployment_id=? ORDER BY created_at DESC LIMIT ?`, depID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeploymentVersion
	for rows.Next() {
		var v DeploymentVersion
		if err := rows.Scan(&v.ID, &v.DeploymentID, &v.Image, &v.Version, &v.Note, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) GetDeploymentVersion(ctx context.Context, id string) (*DeploymentVersion, error) {
	var v DeploymentVersion
	err := s.db.QueryRowContext(ctx, `SELECT id, deployment_id, image, version, compose, params_enc, note, created_at FROM deployment_version WHERE id=?`, id).
		Scan(&v.ID, &v.DeploymentID, &v.Image, &v.Version, &v.Compose, &v.ParamsEnc, &v.Note, &v.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &v, err
}

// PruneDeploymentVersions 只保留最近 keep 条快照。
func (s *Store) PruneDeploymentVersions(ctx context.Context, depID string, keep int) error {
	if keep < 1 {
		keep = 10
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM deployment_version WHERE deployment_id=? AND id NOT IN (
SELECT id FROM deployment_version WHERE deployment_id=? ORDER BY created_at DESC LIMIT ?)`, depID, depID, keep)
	return err
}

func (s *Store) DeleteDeploymentVersions(ctx context.Context, depID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM deployment_version WHERE deployment_id=?`, depID)
	return err
}

var ErrNotFound = errors.New("not found")
