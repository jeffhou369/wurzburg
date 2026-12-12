package oui

import (
	"compress/gzip"
	"os"
	"testing"
)

func TestSnapshotVendorNames(t *testing.T) {
	file, err := os.Open("oui-snapshot.csv.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()

	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()

	entries, err := ParseOUI(reader)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(entries), 40677; got != want {
		t.Errorf("快照預期含 %d 筆資料，實際有 %d 筆", want, got)
	}

	vendors := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.PrefixLength == 24 {
			vendors[entry.Prefix] = entry.VendorName
		}
	}
	for prefix, want := range map[string]string{
		"00000C": "Cisco Systems, Inc",
		"001B21": "Intel Corporate",
		"F0EE7A": "Apple, Inc.",
		"005056": "VMware, Inc.",
		"D0431E": "Dell Inc.",
	} {
		if got := vendors[prefix]; got != want {
			t.Errorf("前綴 %s 的廠商名稱預期為 %q，實際為 %q", prefix, want, got)
		}
	}
}
