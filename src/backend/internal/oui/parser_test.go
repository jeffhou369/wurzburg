package oui

import (
	"slices"
	"strings"
	"testing"
)

const testIEEEHeader = "Registry,Assignment,Organization Name,Organization Address\r\n"

func TestParseIEEEMAL(t *testing.T) {
	rows := []string{
		"MA-L,fedcba,Zeta,Address only\r\n",
		"MA-L,FEDCBA,\"Alpha, \"\"Labs\"\"\",\"88 Test Rd, Suite 2\r\n# 這一行也是地址\r\nTaipei\"\r\n",
		"MA-L,123456,獨立廠商,\r\n",
		"MA-L,FEDCBA, Zeta ,Other address\r\n",
	}
	want := []Entry{
		{Prefix: "123456", PrefixLength: 24, VendorName: "獨立廠商"},
		{Prefix: "FEDCBA", PrefixLength: 24, VendorName: `Alpha, "Labs" / Zeta`},
	}
	for range 2 {
		got, err := ParseOUI(strings.NewReader("\uFEFF" + testIEEEHeader + strings.Join(rows, "")))
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("解析 IEEE 資料得到 %+v、%v；預期 %+v", got, err, want)
		}
		slices.Reverse(rows)
	}
}

func TestCustomOUIFormatsAndLongestPrefix(t *testing.T) {
	input := "\uFEFF  # 說明\n\npreFIX,bitlen,vendor\n" +
		"aa-bb-cc,24,First, Inc.\nAABBCC,24,Last, Inc.\n" +
		"AABBCC1,28,\"Medium, Ltd.\"\nAABBCC123,\"Longest \"\"Lab\"\"\""
	entries, err := ParseOUI(strings.NewReader(input))
	if err != nil || len(entries) != 4 || entries[0].VendorName != "First, Inc." {
		t.Fatalf("解析自訂資料得到 %+v、%v", entries, err)
	}
	s := NewService(nil, nil, nil)
	s.replaceCache(entries)
	for mac, want := range map[string]string{
		"aa:bb:cc:12:30:00": `Longest "Lab"`,
		"aabb.cc1f.0000":    "Medium, Ltd.",
		"AA-BB-CC-20-00-00": "Last, Inc.",
		"AA-BB-CD-20-00-00": "未知",
	} {
		if got := s.Lookup(mac); got != want {
			t.Errorf("查詢 %s 得到 %q；預期 %q", mac, got, want)
		}
	}
	got, err := ParseOUI(strings.NewReader("prefix,vendor\n00000E,另一廠商"))
	if err != nil || !slices.Equal(got, []Entry{{Prefix: "00000E", PrefixLength: 24, VendorName: "另一廠商"}}) {
		t.Fatalf("解析雙欄標題得到 %+v、%v", got, err)
	}
}

func TestParseOUIRejectsInvalidFileWithoutEcho(t *testing.T) {
	const marker = "uploaded-private-value"
	for _, tc := range []struct{ name, input string }{
		{"有錯的自訂前綴", "AABBCC,Good\n" + marker + "AABBCC,Wrong"},
		{"前綴長度不符", "AABBCC,28," + marker},
		{"自訂名稱過長", "AABBCC," + marker + strings.Repeat("名", 150)},
		{"自訂名稱含無效位元組", "AABBCC," + marker + "\xff"},
		{"無效 IEEE 標頭", "Registry,Assignment,Organization Address,Organization Name\nMA-L,AABBCC," + marker + ",Name"},
		{"非 MA-L", testIEEEHeader + "MA-M,123456,Name," + marker},
		{"IEEE 前綴含分隔符", testIEEEHeader + "MA-L,12:34:56,Name," + marker},
		{"IEEE 多餘欄位", testIEEEHeader + "MA-L,123456,Name," + marker + ",Extra"},
		{"IEEE 名稱為空", testIEEEHeader + "MA-L,123456,  ," + marker},
		{"IEEE 引號未閉合", testIEEEHeader + "MA-L,123456,Name,\"" + marker},
		{"IEEE 名稱跨行", testIEEEHeader + "MA-L,123456,\"Name\nOther\"," + marker},
		{"IEEE 合併名稱過長", testIEEEHeader + "MA-L,123456," + strings.Repeat("名", 146) + "," + marker + "\nMA-L,123456,Other,X"},
		{"無資料", testIEEEHeader},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries, err := ParseOUI(strings.NewReader(tc.input))
			if err == nil || entries != nil {
				t.Fatalf("預期整份檔案被拒絕，實際筆數 %d、錯誤 %v", len(entries), err)
			}
			if strings.Contains(err.Error(), marker) {
				t.Fatal("解析錯誤不應回顯上傳欄位內容")
			}
		})
	}
}
