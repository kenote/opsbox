package ftpx

import "testing"

func TestDecodeName(t *testing.T) {
	if got := decodeName("中文.txt"); got != "中文.txt" {
		t.Fatalf("utf8 passthrough: %q", got)
	}
	gbk := string([]byte{0xd6, 0xd0, 0xce, 0xc4, '.', 't', 'x', 't'}) // 中文.txt in GBK
	if got := decodeName(gbk); got != "中文.txt" {
		t.Fatalf("gbk decode: %q", got)
	}
}
