package config

import (
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jeffhou369/wurzburg/backend/internal/tlsutil"
)

func TestParseTrustedProxies(t *testing.T) {
	got, err := ParseTrustedProxies(" 172.20.0.0/16 , 10.0.0.5 ,,")
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{netip.MustParsePrefix("172.20.0.0/16"), netip.MustParsePrefix("10.0.0.5/32")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("得到 %v，預期 %v", got, want)
	}
	if got, err := ParseTrustedProxies(""); err != nil || got != nil {
		t.Errorf("空白設定應為不信任任何代理，得到 %v, %v", got, err)
	}
	for _, bad := range []string{"not-an-ip", "172.20.0.0/40", "2001:db8::/32"} {
		if _, err := ParseTrustedProxies(bad); err == nil {
			t.Errorf("%q 應回報設定錯誤", bad)
		}
	}
}

func TestConfigDSNWithSpecialCharacters(t *testing.T) {
	passwords := []string{
		"p@ss/w0rd?foo#bar&baz=1:2%3!",
		"simple_pass",
		"with/slash/and@at",
		"only?query#hash",
	}

	for _, pw := range passwords {
		cfg := &Config{
			DBUser:     "wurzburg",
			DBPassword: pw,
			DBHost:     "db.campus.local",
			DBPort:     3306,
			DBName:     "wurzburg",
		}
		dsn := cfg.DSN()
		parsed, err := mysql.ParseDSN(dsn)
		if err != nil {
			t.Fatalf("密碼 %q 產出的 DSN 無法解析 (%q): %v", pw, dsn, err)
		}
		if parsed.User != "wurzburg" || parsed.Passwd != pw || parsed.Addr != "db.campus.local:3306" || parsed.DBName != "wurzburg" {
			t.Errorf("解析結果不符: got user=%q passwd=%q addr=%q db=%q", parsed.User, parsed.Passwd, parsed.Addr, parsed.DBName)
		}
		if !parsed.ParseTime || parsed.Loc != time.UTC || parsed.Collation != "utf8mb4_unicode_ci" {
			t.Errorf("DSN 參數不符: parseTime=%v loc=%v collation=%q", parsed.ParseTime, parsed.Loc, parsed.Collation)
		}
	}
}

func TestLoadFromEnvExtraCAFile(t *testing.T) {
	t.Setenv(tlsutil.EnvExtraCAFile, "  /etc/wurzburg/campus-ca.pem  ")
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv 失敗: %v", err)
	}
	if cfg.ExtraCAFile != "/etc/wurzburg/campus-ca.pem" {
		t.Errorf("ExtraCAFile = %q，預期 /etc/wurzburg/campus-ca.pem", cfg.ExtraCAFile)
	}
}
