package oui

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const syntheticIEEEHeader = "\"Registry\",Assignment,Organization Name,Organization Address\r\n"

func TestParseIEEEMixedRegistries(t *testing.T) {
	input := "\uFEFF" + syntheticIEEEHeader +
		"MA-S,\"02a0b0c12\",\"Zeta, \"\"Lab\"\"\",\"合成地址一\r\n# 合成地址二\"\r\n" +
		"MA-M,02A0B0C,中前綴廠商,\r\n" +
		"MA-S,02A0B0C12,Alpha,合成地址三\r\n" +
		"MA-L,02A0B0,短前綴廠商,\r\n" +
		"MA-S,02A0B0C12, Alpha ,"
	want := []Entry{
		{Prefix: "02A0B0", PrefixLength: 24, VendorName: "短前綴廠商"},
		{Prefix: "02A0B0C", PrefixLength: 28, VendorName: "中前綴廠商"},
		{Prefix: "02A0B0C12", PrefixLength: 36, VendorName: `Alpha / Zeta, "Lab"`},
	}
	entries, err := ParseOUI(strings.NewReader(input))
	if err != nil || !slices.Equal(entries, want) {
		t.Fatalf("解析三種 IEEE 登錄類別得到 %+v、%v；預期 %+v", entries, err, want)
	}

	s := NewService(nil, nil, nil)
	s.replaceCache(entries)
	for mac, want := range map[string]string{
		"02:a0:b0:c1:20:00": `Alpha / Zeta, "Lab"`,
		"02:a0:b0:cf:20:00": "中前綴廠商",
		"02:a0:b0:d1:20:00": "短前綴廠商",
		"02:a0:b1:c1:20:00": "未知",
	} {
		if got := s.Lookup(mac); got != want {
			t.Errorf("查詢 %s 得到 %q；預期 %q", mac, got, want)
		}
	}
}

func TestUploadRejectsInvalidIEEERegistryRows(t *testing.T) {
	const unknownRegistry = "SYNTHETIC-REGISTRY"
	for _, tc := range []struct{ name, registry, prefix, reason string }{
		{"MA-L 過長", "MA-L", "02A0B0C", "6 位 ASCII 十六進位數字"},
		{"MA-M 過短", "MA-M", "02A0B0", "7 位 ASCII 十六進位數字"},
		{"MA-S 過短", "MA-S", "02A0B0C1", "9 位 ASCII 十六進位數字"},
		{"未知登錄類別", unknownRegistry, "02A0B0", "登錄類別無效"},
		{"非 ASCII 指派前綴", "MA-L", "02A0é", "6 位 ASCII 十六進位數字"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const vendor, address = "synthetic-vendor", "synthetic-address"
			input := syntheticIEEEHeader + "MA-L,02A0B0,合成廠商,\r\n" +
				tc.registry + "," + tc.prefix + "," + vendor + "," + address + "\r\n"
			entries, err := ParseOUI(strings.NewReader(input))
			if err == nil || entries != nil {
				t.Fatalf("預期拒絕整份檔案，實際筆數 %d、錯誤 %v", len(entries), err)
			}

			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			file, err := form.CreateFormFile("file", "synthetic.csv")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(file, input); err != nil {
				t.Fatal(err)
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/settings/oui", &body)
			req.Header.Set("Content-Type", form.FormDataContentType())
			res := httptest.NewRecorder()
			s := NewService(nil, nil, nil)
			s.handleUpload(res, req)

			var reply struct{ Code, Message string }
			if err := json.Unmarshal(res.Body.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			if res.Code != http.StatusUnprocessableEntity || reply.Code != "invalid_oui_format" ||
				!strings.Contains(reply.Message, "第 3 行") || !strings.Contains(reply.Message, tc.reason) {
				t.Errorf("預期 422 與具體格式錯誤，得到 %d、%+v", res.Code, reply)
			}
			for _, value := range []string{unknownRegistry, tc.prefix, vendor, address} {
				if strings.Contains(res.Body.String(), value) {
					t.Error("錯誤回應不應回顯上傳資料列")
				}
			}
		})
	}
}

func TestParseCustomOUIHeaderAfterDataWithinFirstFivePhysicalLines(t *testing.T) {
	const beforeHeader = "\uFEFF# 說明\n\n02-a0.b0,短前綴廠商\n# 說明\n"
	const headerAndRows = "preFIX,bitlen,vendor\n" +
		"02:a0:b0:c,28,原中前綴廠商\n02A0B0C,28,新中前綴廠商, 分部\n" +
		"02 A0 B0 C1 2,\"長前綴, 廠商\""
	want := []Entry{
		{Prefix: "02A0B0", PrefixLength: 24, VendorName: "短前綴廠商"},
		{Prefix: "02A0B0C", PrefixLength: 28, VendorName: "原中前綴廠商"},
		{Prefix: "02A0B0C", PrefixLength: 28, VendorName: "新中前綴廠商, 分部"},
		{Prefix: "02A0B0C12", PrefixLength: 36, VendorName: "長前綴, 廠商"},
	}
	entries, err := ParseOUI(strings.NewReader(beforeHeader + headerAndRows))
	if err != nil || !slices.Equal(entries, want) {
		t.Fatalf("略過第 5 個實體行的標題後得到 %+v、%v；預期 %+v", entries, err, want)
	}

	s := NewService(nil, nil, nil)
	s.replaceCache(entries)
	if got := s.Lookup("02:a0:b0:cf:20:00"); got != "新中前綴廠商, 分部" {
		t.Errorf("同一自訂鍵應以最後一筆為準，實際得到 %q", got)
	}

	entries, err = ParseOUI(strings.NewReader(beforeHeader + "\n" + headerAndRows))
	if err == nil || entries != nil || !strings.Contains(err.Error(), "第 6 行") {
		t.Fatalf("資料後第 6 個實體行的標題不應略過，實際筆數 %d、錯誤 %v", len(entries), err)
	}
}
