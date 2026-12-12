package crypto

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestValidateProductionSecretKey(t *testing.T) {
	const (
		exampleKey      = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		invalidError    = "WURZBURG_SECRET_KEY 不可為空且至少需 32 位元組"
		exampleKeyError = "WURZBURG_SECRET_KEY 不可使用 README 的範例金鑰"
	)
	for _, tc := range []struct{ name, key, wantError string }{
		{"空值", "", invalidError},
		{"太短", strings.Repeat("x", 31), invalidError},
		{"全為空白", strings.Repeat(" \t\n　", 16), invalidError},
		{"README 範例", exampleKey, exampleKeyError},
		{"相同 AES 金鑰的大寫 Hex", strings.ToUpper(exampleKey), exampleKeyError},
		{"既有的純文字範例", exampleKey[:32], exampleKeyError},
		{"相同純文字金鑰的長原值", exampleKey[:32] + "非金鑰後綴", exampleKeyError},
		{"相同純文字金鑰的 Hex", hex.EncodeToString([]byte(exampleKey[:32])), exampleKeyError},
		{"合法 Hex", strings.Repeat("Ab", 32), ""},
		{"前置空白屬於合法金鑰", " " + exampleKey, ""},
		{"64 位元組非 Hex 沿用純文字格式", strings.Repeat("x", 64), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateProductionSecretKey(tc.key)
			if tc.wantError == "" {
				if err != nil {
					t.Fatal("應接受既有格式的合法金鑰")
				}
			} else if err == nil || err.Error() != tc.wantError {
				t.Error("應拒絕該金鑰且只回傳固定錯誤訊息")
			}
		})
	}
}

func TestProductionSecretKeyPreservesLegacyCipher(t *testing.T) {
	const plaintext = "合成的機敏資料"
	raw := " " + strings.Repeat("x", 31) + "舊版後綴"
	legacy, err := NewCipher(raw[:32])
	if err != nil {
		t.Fatal("無法建立既有加密處理器")
	}
	encrypted, err := legacy.Encrypt(plaintext)
	if err != nil {
		t.Fatal("無法加密合成資料")
	}
	if err := ValidateProductionSecretKey(raw); err != nil {
		t.Fatal("正式啟動應接受原本有效且不是範例的金鑰")
	}
	current, err := NewCipher(raw)
	if err != nil {
		t.Fatal("無法以既有原值建立加密處理器")
	}
	if got, err := current.Decrypt(encrypted); err != nil || got != plaintext {
		t.Error("既有原值必須能解開原本的密文")
	}
}
