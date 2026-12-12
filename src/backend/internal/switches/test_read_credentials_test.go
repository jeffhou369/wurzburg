package switches

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jeffhou369/wurzburg/backend/internal/crypto"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
)

func TestReadCredentials(t *testing.T) {
	const (
		plain   = "synthetic-snmp-pass"
		corrupt = "synthetic-invalid-ciphertext"
	)
	key := strings.Repeat("q", 32)
	c, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatal("無法建立測試用加密處理器")
	}
	wrong, err := crypto.NewCipher(strings.Repeat("z", 32))
	if err != nil {
		t.Fatal("無法建立錯誤金鑰的加密處理器")
	}
	enc, err := c.Encrypt(plain)
	if err != nil {
		t.Fatal("無法加密測試值")
	}

	for _, tc := range []struct {
		name, version         string
		cipher                *crypto.Cipher
		community, auth, priv string
		wantSuccess           bool
		wantPlain             [3]string
	}{
		{name: "v2c Community 密文損壞", version: "v2c", cipher: c, community: corrupt},
		{name: "v2c 金鑰不符", version: "v2c", cipher: wrong, community: enc},
		{name: "v2c 無加密處理器", version: "v2c", community: enc},
		{name: "v3 驗證密文損壞", version: "v3", cipher: c, auth: corrupt},
		{name: "v3 加密密文損壞", version: "v3", cipher: c, auth: enc, priv: corrupt},
		{name: "v3 無加密處理器", version: "v3", auth: enc},
		{name: "v2c 忽略舊 v3 密文", version: "v2c", cipher: c, community: enc, auth: corrupt, priv: corrupt, wantSuccess: true, wantPlain: [3]string{plain, "", ""}},
		{name: "v3 無密碼不需要加密處理器", version: "v3", community: corrupt, wantSuccess: true},
		{name: "v3 僅驗證並忽略舊 Community", version: "v3", cipher: c, community: corrupt, auth: enc, wantSuccess: true, wantPlain: [3]string{"", plain, ""}},
		{name: "v3 同時使用驗證與加密", version: "v3", cipher: c, community: corrupt, auth: enc, priv: enc, wantSuccess: true, wantPlain: [3]string{"", plain, plain}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sql.OpenDB(testReadCredentialConnector{values: []driver.Value{
				int64(1), int64(10), "192.0.2.1", "ios-xe", tc.version, int64(161), int64(3000),
				"default", "", tc.community, "synthetic-user", "SHA256", tc.auth, "AES", tc.priv,
			}})
			defer func() { _ = db.Close() }()
			calls := 0
			col := testReadCollector(func(_ context.Context, in interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
				calls++
				if got := [3]string{in.SNMPCommunity, in.V3AuthPass, in.V3PrivPass}; got != tc.wantPlain {
					t.Error("採集替身只應收到這次使用的已解密欄位")
				}
				return &interfaces.PollOutput{ARPObservations: []interfaces.ARPObservation{{}}}, nil
			})
			h := NewHandler(db, nil, tc.cipher, nil, col)
			r := chi.NewRouter()
			r.Post("/switches/{id}/vrfs/{vrfId}/test-read", h.handleTestRead)
			res := httptest.NewRecorder()
			r.ServeHTTP(res, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/switches/1/vrfs/10/test-read", nil))

			var result struct {
				Success      bool   `json:"success"`
				ARPCount     int    `json:"arp_count"`
				SubnetCount  int    `json:"subnet_count"`
				ErrorClass   string `json:"error_class"`
				ErrorSummary string `json:"error_summary"`
			}
			if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &result) != nil {
				t.Fatalf("應回傳既有的測試讀取結果格式，HTTP %d", res.Code)
			}
			if result.Success != tc.wantSuccess {
				t.Fatal("測試讀取的成功狀態不符")
			}
			if tc.wantSuccess {
				if calls != 1 || result.ARPCount != 1 || result.ErrorClass != "" {
					t.Error("應透過採集替身取得正常結果")
				}
			} else if calls != 0 || result.ARPCount != 0 || result.SubnetCount != 0 || result.ErrorClass != string(interfaces.ErrClassAuthFailed) || !strings.Contains(result.ErrorSummary, "無法解密") {
				t.Error("解密故障應回傳 auth_failed 且不呼叫採集器")
			}
			for _, value := range []string{plain, enc, corrupt, key} {
				if strings.Contains(res.Body.String(), value) {
					t.Error("測試讀取結果不得回顯機敏值")
				}
			}
		})
	}
}

type testReadCollector func(context.Context, interfaces.VRFReadInput) (*interfaces.PollOutput, error)

func (f testReadCollector) Collect(ctx context.Context, in interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
	return f(ctx, in)
}

type testReadCredentialConnector struct{ values []driver.Value }

func (c testReadCredentialConnector) Connect(context.Context) (driver.Conn, error) {
	return testReadCredentialConn{values: c.values}, nil
}

func (testReadCredentialConnector) Driver() driver.Driver { return nil }

type testReadCredentialConn struct {
	driver.Conn
	values []driver.Value
}

func (testReadCredentialConn) Close() error { return nil }

func (c testReadCredentialConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &testReadCredentialRows{values: c.values}, nil
}

type testReadCredentialRows struct {
	values []driver.Value
	read   bool
}

func (r *testReadCredentialRows) Columns() []string { return make([]string, len(r.values)) }
func (*testReadCredentialRows) Close() error        { return nil }

func (r *testReadCredentialRows) Next(dest []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read = true
	copy(dest, r.values)
	return nil
}
