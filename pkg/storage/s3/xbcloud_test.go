package s3

import "testing"

func TestXBCloudInventory(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef  "
	const first = h + "data.zst.00000000000000000000\n"
	const second = h + "data.zst.00000000000000000001\n"
	parts, err := inventory("shop/run.md5", []byte(second+first))
	if err != nil || len(parts) != 2 || parts[0].key != "shop/run/data.zst.00000000000000000000" {
		t.Fatal(parts, err)
	}
	for _, bad := range []string{"", second, first + first, h + "../outside.00000000000000000000", h + "data.invalid", "not a digest  file.00000000000000000000"} {
		if _, err := inventory("shop/run.md5", []byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
