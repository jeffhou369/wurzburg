package config

import (
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jeffhou369/wurzburg/backend/internal/tlsutil"
)

func TestConfigDSNWithSpecialCharacters(t *testing.T) {
	for _, tc := range []struct {
		name, password string
	}{
		{"多種特殊字元", "p@ss/w0rd?foo#bar&baz=1:2%3!"},
		{"一般密碼", "simple_pass"},
		{"斜線與符號", "with/slash/and@at"},
		{"問號與井字號", "only?query#hash"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{
				DBUser:     "wurzburg",
				DBPassword: tc.password,
				DBHost:     "db.campus.local",
				DBPort:     3306,
				DBName:     "wurzburg",
			}
			parsed, err := mysql.ParseDSN(cfg.DSN())
			if err != nil {
				t.Fatal("驅動程式無法解析產生的 DSN")
			}
			if parsed.Passwd != tc.password {
				t.Error("解析後的密碼與原值不符")
			}
			if parsed.User != cfg.DBUser || parsed.Net != "tcp" || parsed.Addr != "db.campus.local:3306" || parsed.DBName != cfg.DBName {
				t.Error("解析後的帳號、傳輸方式、位址或資料庫名稱與設定不符")
			}
			if !parsed.ParseTime || parsed.Loc != time.UTC || parsed.Collation != "utf8mb4_unicode_ci" {
				t.Error("DSN 應保留時間解析、UTC 與資料庫定序設定")
			}
		})
	}
}

func TestLoadFromEnvExtraCAFile(t *testing.T) {
	t.Setenv("WURZBURG_TRUSTED_PROXIES", "")
	t.Run("移除路徑前後空白", func(t *testing.T) {
		t.Setenv(tlsutil.EnvExtraCAFile, "  /etc/wurzburg/campus-ca.pem  ")
		cfg, err := LoadFromEnv()
		if err != nil || cfg.ExtraCAFile != "/etc/wurzburg/campus-ca.pem" {
			t.Fatal("應保留園區額外 CA 檔案路徑並移除前後空白")
		}
	})
	t.Run("全空白視為未設定", func(t *testing.T) {
		t.Setenv(tlsutil.EnvExtraCAFile, " \t ")
		cfg, err := LoadFromEnv()
		if err != nil || cfg.ExtraCAFile != "" {
			t.Fatal("園區額外 CA 檔案設定全為空白時應視為未設定")
		}
	})
}
