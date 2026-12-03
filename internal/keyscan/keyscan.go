// Package keyscan 扫描本地目录中的 SSH 私钥，只读取元数据（类型、位数、指纹），
// 不复制、不上传私钥内容。
package keyscan

import (
	"bytes"
	"crypto/dsa"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

const maxKeySize = 100 * 1024

// Found 是扫描到的一把私钥。
type Found struct {
	Path          string
	Name          string
	Type          string
	Bits          int
	Fingerprint   string
	HasPassphrase bool
}

// Scan 遍历目录，返回所有能识别的私钥文件。无法读取的文件跳过并汇总错误。
func Scan(dirs []string) ([]Found, []error) {
	var found []Found
	var errs []error
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				errs = append(errs, err)
				return nil
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "node_modules", ".cache":
					return filepath.SkipDir
				}
				return nil
			}
			fi, err := d.Info()
			if err != nil || fi.Size() > maxKeySize {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil || !bytes.HasPrefix(bytes.TrimSpace(b), []byte("-----BEGIN ")) {
				return nil
			}
			k, err := parseKey(path)
			if err != nil {
				return nil // 不是可识别的私钥，忽略
			}
			found = append(found, *k)
			return nil
		})
		if err != nil {
			errs = append(errs, err)
		}
	}
	return found, errs
}

func parseKey(path string) (*Found, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var pub ssh.PublicKey
	hasPass := false
	signer, err := ssh.ParsePrivateKey(b)
	if err != nil {
		var pm *ssh.PassphraseMissingError
		if !errors.As(err, &pm) || pm.PublicKey == nil {
			return nil, err
		}
		pub = pm.PublicKey
		hasPass = true
	} else {
		pub = signer.PublicKey()
	}
	if pub == nil {
		return nil, errors.New("no public key")
	}
	return &Found{
		Path:          path,
		Name:          filepath.Base(path),
		Type:          pub.Type(),
		Bits:          keyBits(pub),
		Fingerprint:   ssh.FingerprintSHA256(pub),
		HasPassphrase: hasPass,
	}, nil
}

func keyBits(pub ssh.PublicKey) int {
	// ssh.PublicKey 的具体实现是内部类型，位数要从 crypto 公钥上取。
	if ck, ok := pub.(ssh.CryptoPublicKey); ok {
		switch k := ck.CryptoPublicKey().(type) {
		case *rsa.PublicKey:
			return k.N.BitLen()
		case *ecdsa.PublicKey:
			return k.Curve.Params().BitSize
		case ed25519.PublicKey:
			return 256
		case *dsa.PublicKey:
			return 1024
		}
	}
	if pub.Type() == ssh.KeyAlgoED25519 {
		return 256
	}
	return 0
}
