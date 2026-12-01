package mailer

import (
	"strings"
	"testing"
)

// wideNotificationData 使用文件示範位址，避免預覽混入真實網路或收件人資料。
func wideNotificationData() EmailTemplateData {
	return EmailTemplateData{
		CampusName: "測試園區",
		Subject:    "[測試園區] 未登記總表（合成資料，2 筆）",
		Greeting:   "系統管理員您好：",
		Intro:      "以下為版面預覽用的合成資料，不代表實際網路狀態。",
		Timezone:   "Asia/Taipei",
		SummaryItems: []SummaryKV{
			{Label: "仍未登記", Value: "2 筆", Tone: "warning"},
			{Label: "涉及網段數", Value: "1 個"},
			{Label: "涉及交換器數", Value: "1 台"},
			{Label: "最早通知紀錄", Value: "2026-11-14"},
		},
		Columns: []string{"狀態", "IP 位址", "MAC 位址", "廠商", "網段", "交換器", "介面", "首次見到", "首次通知時間"},
		Rows: [][]EmailCell{
			{
				{Text: "[在線 · 未登記]", BadgeTone: "warning"},
				{Text: "192.0.2.10", Monospace: true},
				{Text: "02:00:00:00:00:10", Monospace: true},
				{Text: "範例設備商"},
				{Text: "192.0.2.0/24", Monospace: true},
				{Text: "demo-core-01"},
				{Text: "Vlan100"},
				{Text: "2026-11-13 16:35"},
				{Text: "2026-11-14 01:00"},
			},
			{
				{Text: "[在線 · 未登記]", BadgeTone: "warning"},
				{Text: "192.0.2.20", Monospace: true},
				{Text: "02:00:00:00:00:20", Monospace: true},
				{Text: "未知"},
				{Text: "192.0.2.0/24", Monospace: true},
				{Text: "demo-core-01"},
				{Text: "Vlan100"},
				{Text: "2026-11-13 17:10"},
				{Text: "2026-11-14 01:00"},
			},
		},
		PrimaryCTA: &CTAButton{Label: "登入後檢視", URL: "https://ip.example.com/"},
	}
}

func TestRenderEmailWideLayout(t *testing.T) {
	htmlBody, textBody, err := RenderEmail(wideNotificationData())
	if err != nil {
		t.Fatal(err)
	}
	// 同時指定 HTML 寬度屬性與 inline CSS，保留不同郵件用戶端可讀取的尺寸。
	for _, want := range []string{`width="900"`, `width:100%;max-width:900px;`} {
		if !strings.Contains(htmlBody, want) {
			t.Errorf("通知郵件應加寬為 900px，缺少 %s", want)
		}
	}
	if strings.Contains(htmlBody, `width="600"`) || strings.Contains(htmlBody, "max-width:600px") {
		t.Error("郵件仍殘留舊的 600px 外框限制")
	}
	for _, want := range []string{"[在線 · 未登記]", "192.0.2.10", "02:00:00:00:00:10", "首次通知時間", "2026-11-14 01:00"} {
		if !strings.Contains(htmlBody, want) || !strings.Contains(textBody, want) {
			t.Errorf("HTML 與純文字應保留相同資料：%s", want)
		}
	}
}
