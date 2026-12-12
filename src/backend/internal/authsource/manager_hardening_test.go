package authsource

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeffhou369/wurzburg/backend/internal/crypto"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/settings"
)

func TestAuthSourceUpdateRejectsInvalidSettings(t *testing.T) {
	manager := NewDynamicManager(nil, settings.NewStore(nil, nil, nil), nil)
	for _, tc := range []struct {
		name string
		body string
		code string
	}{
		{"AD 屬性名稱", `{"active_source":"ad","ad_url":"ldaps://ad.campus.test","ad_base_dn":"dc=campus,dc=test","ad_user_attr":"uid*"}`, "invalid_ad_user_attr"},
		{"AD 搜尋基底缺少欄位", `{"active_source":"ad","ad_url":"ldaps://ad.campus.test","ad_base_dn":"dc=campus,dc"}`, "invalid_ad_base_dn"},
		{"AD 搜尋基底不完整", `{"active_source":"ad","ad_url":"ldaps://ad.campus.test","ad_base_dn":"dc=campus,"}`, "invalid_ad_base_dn"},
		{"AD 搜尋基底空白", `{"active_source":"ad","ad_url":"ldaps://ad.campus.test","ad_base_dn":""}`, "invalid_ad_base_dn"},
		{"RADIUS 主機含埠", `{"active_source":"radius","radius_host":"radius.campus.test:1812"}`, "invalid_radius_host"},
		{"RADIUS 主機含網址協定", `{"active_source":"radius","radius_host":"https://radius.campus.test"}`, "invalid_radius_host"},
		{"RADIUS 埠號為零", `{"active_source":"radius","radius_host":"radius.campus.test","radius_port":0}`, "invalid_radius_port"},
		{"RADIUS 埠號為負", `{"active_source":"radius","radius_host":"radius.campus.test","radius_port":-1}`, "invalid_radius_port"},
		{"RADIUS 埠號超出範圍", `{"active_source":"radius","radius_host":"radius.campus.test","radius_port":65536}`, "invalid_radius_port"},
		{"RADIUS 埠號為 null", `{"active_source":"radius","radius_host":"radius.campus.test","radius_port":null}`, "invalid_radius_port"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/settings/auth-source", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			manager.handleUpdateConfig(rec, req)
			if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), tc.code) {
				t.Fatalf("預期 422 %s，實際 %d %s", tc.code, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestAuthSourceAcceptsValidSettingSyntax(t *testing.T) {
	for _, attr := range []string{"sAMAccountName", "site-userID", "1.2.840.113556.1.4.221"} {
		if !ldapAttributeType.MatchString(attr) {
			t.Errorf("應接受 LDAP 屬性名稱 %q", attr)
		}
	}
	for _, dn := range []string{hardeningTestBaseDN, `ou=研究\,開發,dc=campus,dc=test`, `cn=Campus+ou=Users,dc=campus,dc=test`} {
		if !validLDAPDN(dn) {
			t.Errorf("應接受 DN %q", dn)
		}
	}
	for _, host := range []string{"radius.campus.test.", "radius-1", "192.0.2.53", "2001:db8::53"} {
		if !validRADIUSHost(host) {
			t.Errorf("應接受 RADIUS 主機 %q", host)
		}
	}
	for _, host := range []string{"", "-radius.test", "radius..test", "radius.test ", "999.0.0.1", "radius.test/path"} {
		if validRADIUSHost(host) {
			t.Errorf("應拒絕 RADIUS 主機 %q", host)
		}
	}
}

func TestAuthSourceAuthenticationRejectsInvalidStoredSettings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
		key    string
		value  string
		want   string
	}{
		{"AD 帳號屬性", "ad", "ad_user_attr", "uid*", "帳號屬性"},
		{"AD 搜尋基底", "ad", "ad_base_dn", "not-a-dn", "搜尋基底"},
		{"RADIUS 主機", "radius", "radius_host", "radius.test:1812", "連線設定無效"},
		{"RADIUS 埠號", "radius", "radius_port", "NaN", "埠號"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := hardeningTestSourceSettings(tc.source)
			values[tc.key] = hardeningSetting{value: tc.value}
			manager := newHardeningTestManager(t, values)
			_, err := manager.Authenticate(context.Background(), "tester", "synthetic-user-password")
			if !errors.Is(err, interfaces.ErrAuthUnavailable) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("預期設定無效，實際 %v", err)
			}
		})
	}
}

func TestAuthSourceSecretFailuresStopAuthentication(t *testing.T) {
	for _, tc := range []struct {
		source string
		key    string
		want   string
	}{
		{"ad", "ad_bind_password", "服務帳號繫結密碼"},
		{"radius", "radius_secret", "共享密鑰"},
	} {
		for _, corrupt := range []bool{false, true} {
			name := tc.source + "/未設定"
			if corrupt {
				name = tc.source + "/無法解密"
			}
			t.Run(name, func(t *testing.T) {
				const fakeCiphertext = "synthetic-corrupt-ciphertext"
				values := hardeningTestSourceSettings(tc.source)
				if corrupt {
					values[tc.key] = hardeningSetting{value: fakeCiphertext, secret: true}
				}
				manager := newHardeningTestManager(t, values)
				_, err := manager.Authenticate(context.Background(), "tester", "synthetic-user-password")
				if !errors.Is(err, interfaces.ErrAuthUnavailable) || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("預期機敏設定故障，實際 %v", err)
				}
				if corrupt && (!strings.Contains(err.Error(), "解密") || strings.Contains(err.Error(), fakeCiphertext)) {
					t.Fatalf("應指出無法解密，且不得公開密文：%v", err)
				}
			})
		}
	}
}

func hardeningTestSourceSettings(source string) hardeningSettingsDB {
	return hardeningSettingsDB{
		"active_auth_source": {value: source},
		"ad_url":             {value: "ldaps://127.0.0.1:1"},
		"ad_base_dn":         {value: hardeningTestBaseDN},
		"ad_bind_dn":         {value: "cn=service," + hardeningTestBaseDN},
		"radius_host":        {value: "127.0.0.1"},
		"radius_port":        {value: "1"},
	}
}

func newHardeningTestManager(t *testing.T, values hardeningSettingsDB) *DynamicManager {
	t.Helper()
	db := sql.OpenDB(values)
	t.Cleanup(func() { _ = db.Close() })
	cipher, err := crypto.NewCipher(strings.Repeat("s", 32))
	if err != nil {
		t.Fatal(err)
	}
	return NewDynamicManager(db, settings.NewStore(db, cipher, nil), nil)
}

type hardeningSetting struct {
	value  string
	secret bool
}

// 資料庫替身只回傳合成設定，讓測試實際經過 settings.Store 的解密路徑。
type hardeningSettingsDB map[string]hardeningSetting

func (d hardeningSettingsDB) Connect(context.Context) (driver.Conn, error) {
	return d, nil
}

func (d hardeningSettingsDB) Driver() driver.Driver {
	return d
}

func (d hardeningSettingsDB) Open(string) (driver.Conn, error) {
	return d, nil
}

func (d hardeningSettingsDB) Close() error {
	return nil
}

func (d hardeningSettingsDB) Prepare(string) (driver.Stmt, error) {
	return nil, errors.ErrUnsupported
}

func (d hardeningSettingsDB) Begin() (driver.Tx, error) {
	return nil, errors.ErrUnsupported
}

func (d hardeningSettingsDB) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows := &hardeningSettingsRows{columns: []string{"setting_value", "is_secret"}}
	batch := strings.Contains(query, "setting_key IN")
	if batch {
		rows.columns = append([]string{"setting_key"}, rows.columns...)
	}
	for _, arg := range args {
		key, ok := arg.Value.(string)
		if !ok {
			return nil, errors.ErrUnsupported
		}
		if setting, exists := d[key]; exists {
			row := []driver.Value{setting.value, setting.secret}
			if batch {
				row = append([]driver.Value{key}, row...)
			}
			rows.values = append(rows.values, row)
		}
	}
	return rows, nil
}

type hardeningSettingsRows struct {
	columns []string
	values  [][]driver.Value
}

func (r *hardeningSettingsRows) Columns() []string { return r.columns }
func (r *hardeningSettingsRows) Close() error      { return nil }
func (r *hardeningSettingsRows) Next(dest []driver.Value) error {
	if len(r.values) == 0 {
		return io.EOF
	}
	copy(dest, r.values[0])
	r.values = r.values[1:]
	return nil
}
