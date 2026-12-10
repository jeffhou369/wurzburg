package test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/config"
	"github.com/jeffhou369/wurzburg/backend/internal/server"
	"github.com/jeffhou369/wurzburg/backend/internal/switches"
	"github.com/jeffhou369/wurzburg/backend/internal/testutil"
)

func verifySwitchSNMPProtocolContract(t *testing.T) {
	ctx := t.Context()
	db := startContractDB(t)
	clk := clock.NewTestClock(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	srv := server.New(&config.Config{
		Port:       8080,
		CampusName: "契約測試",
		AppEnv:     "test",
		SecretKey:  "0123456789abcdef0123456789abcdef",
	}, db, clk)
	srv.Mount(switches.NewHandler(db, clk, srv.Cipher, srv.Audit, nil))
	router := apiRouter(t, srv)
	const admin = "switch-contract-admin"
	adminID := testutil.NewSeeder(t, db, clk).SeedAdmin(admin)

	const collection = "/api/v1/switches"
	request := func(method, path string, body any, status int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, testutil.NewAuthRequest(method, path, body, adminID, "admin", admin))
		if rec.Code != status {
			t.Fatalf("%s %s：預期 %d，實際 %d：%s", method, path, status, rec.Code, rec.Body.String())
		}
		var data map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
			t.Fatalf("%s %s：解析回應失敗：%v", method, path, err)
		}
		return data
	}
	assertFields := func(data, want map[string]any) {
		t.Helper()
		for key, value := range want {
			if got := data[key]; got != value {
				t.Errorf("%s：預期 %v，實際 %v", key, value, got)
			}
		}
	}
	assertAbsent := func(data map[string]any, keys ...string) {
		t.Helper()
		for _, key := range keys {
			if _, ok := data[key]; ok {
				t.Errorf("回應不應包含 %s", key)
			}
		}
	}
	assertV2c := func(data map[string]any, wantWarning, wantCreds bool) {
		t.Helper()
		assertFields(data, map[string]any{"snmp_version": "v2c", "has_v3_warning": wantWarning, "has_v3_creds": wantCreds})
		assertAbsent(data, "v3_username", "v3_auth_protocol", "v3_priv_protocol")
	}

	created := request(http.MethodPost, collection, map[string]any{
		"name": "核心交換器", "mgmt_ip": "192.0.2.15", "platform": "ios-xe", "snmp_version": "v3",
		"v3_username": "poll-user", "v3_auth_protocol": "sha", "v3_priv_protocol": "aes",
		"v3_auth_pass": "SwitchContractAuth#42", "v3_priv_pass": "SwitchContractPriv#42",
		"snmp_port": 1161, "timeout_ms": 4400,
	}, http.StatusCreated)
	id, ok := created["id"].(float64)
	if !ok || id < 1 {
		t.Fatalf("建立回應未帶有效 ID：%v", created["id"])
	}
	item := fmt.Sprintf("%s/%d", collection, int64(id))
	initial := map[string]any{"v3_username": "poll-user", "v3_auth_protocol": "SHA", "v3_priv_protocol": "AES", "has_v3_creds": true, "has_v3_warning": true}
	assertFields(created, initial)

	stored := func(wantAuth, wantPriv string) [2]string {
		t.Helper()
		var authProtocol, privProtocol string
		var enc [2]string
		if err := db.QueryRowContext(ctx, `SELECT v3_auth_protocol, v3_priv_protocol, v3_auth_pass_encrypted, v3_priv_pass_encrypted FROM switches WHERE id=?`, int64(id)).Scan(&authProtocol, &privProtocol, &enc[0], &enc[1]); err != nil {
			t.Fatal(err)
		}
		if authProtocol != wantAuth || privProtocol != wantPriv {
			t.Errorf("資料庫協定：預期 %s/%s，實際 %s/%s", wantAuth, wantPriv, authProtocol, privProtocol)
		}
		return enc
	}
	secrets := stored("SHA", "AES")
	if secrets[0] == "" || secrets[1] == "" {
		t.Fatal("建立交換器後應儲存兩組加密憑證")
	}

	// 模擬舊版寫入的小寫資料；讀取正規化不應改寫資料庫。
	if _, err := db.ExecContext(ctx, `UPDATE switches SET v3_auth_protocol='sha', v3_priv_protocol='aes' WHERE id=?`, int64(id)); err != nil {
		t.Fatal(err)
	}
	assertFields(request(http.MethodGet, item, nil, http.StatusOK), initial)
	listed := request(http.MethodGet, collection, nil, http.StatusOK)
	items, ok := listed["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("交換器清單預期一筆，實際 %v", listed["items"])
	}
	if first, ok := items[0].(map[string]any); ok {
		assertFields(first, initial)
	} else {
		t.Fatal("交換器清單項目不是物件")
	}
	stored("sha", "aes")

	partial := request(http.MethodPut, item, map[string]any{
		"notes": "僅更新備註", "v3_auth_pass": "", "v3_priv_pass": "",
	}, http.StatusOK)
	assertFields(partial, initial)
	assertFields(partial, map[string]any{"notes": "僅更新備註", "snmp_port": float64(1161), "timeout_ms": float64(4400), "enabled": true})
	if stored("SHA", "AES") != secrets {
		t.Error("部分更新不應改寫留白的憑證")
	}

	alias := request(http.MethodPut, item, map[string]any{
		"v3_user": "legacy-user", "v3_auth_proto": "md5", "v3_priv_proto": "des",
	}, http.StatusOK)
	assertFields(alias, map[string]any{"v3_username": "legacy-user", "v3_auth_protocol": "MD5", "v3_priv_protocol": "DES"})
	canonical := request(http.MethodPut, item, map[string]any{
		"v3_username": "", "v3_user": "ignored-user",
		"v3_auth_protocol": "SHA256", "v3_auth_proto": "md5",
		"v3_priv_protocol": "AES128", "v3_priv_proto": "des",
	}, http.StatusOK)
	assertFields(canonical, map[string]any{"v3_auth_protocol": "SHA256", "v3_priv_protocol": "AES128"})
	if _, ok := canonical["v3_username"]; ok {
		t.Error("明確清空正式使用者名稱時，不應保留舊值或採用別名")
	}

	for field, value := range map[string]string{"v3_auth_protocol": "SHA512", "v3_priv_protocol": "AES256"} {
		invalid := request(http.MethodPost, collection, map[string]any{
			"name": "無效交換器", "mgmt_ip": "192.0.2.16", "platform": "nx-os", "snmp_version": "v3",
			"v3_username": "poll-user", field: value,
		}, http.StatusUnprocessableEntity)
		assertFields(invalid, map[string]any{"code": "validation_error"})
	}
	for _, body := range []map[string]any{
		{"v3_auth_protocol": "SHA512", "v3_auth_proto": "sha"},
		{"v3_auth_protocol": "SHA256", "v3_auth_proto": "sha512"},
		{"v3_priv_proto": "AES256"},
		{"v3_priv_protocol": "", "v3_priv_proto": "aes"},
		{"v3_priv_protocol": nil},
	} {
		invalid := request(http.MethodPut, item, body, http.StatusUnprocessableEntity)
		assertFields(invalid, map[string]any{"code": "validation_error"})
	}
	stored("SHA256", "AES128")

	v2c := request(http.MethodPost, collection, map[string]any{
		"name": "舊版交換器", "mgmt_ip": "192.0.2.16", "platform": "nx-os", "snmp_version": "v2c",
		"community": "SwitchContractCommunity#42",
	}, http.StatusCreated)
	assertV2c(v2c, true, false)
	v2cID, ok := v2c["id"].(float64)
	if !ok || v2cID < 1 || v2cID == id {
		t.Fatalf("新建 v2c 交換器未帶有效 ID：%v", v2c["id"])
	}
	vrfs, ok := v2c["vrf_configs"].([]any)
	if !ok || len(vrfs) != 1 {
		t.Fatalf("新建 v2c 交換器應只有一筆預設 VRF：%v", v2c["vrf_configs"])
	}
	defaultVRF, ok := vrfs[0].(map[string]any)
	if !ok || defaultVRF["is_default"] != true {
		t.Fatalf("新建 v2c 交換器未帶預設 VRF：%v", vrfs[0])
	}

	request(http.MethodPut, item, map[string]any{"v3_username": "poll-user"}, http.StatusOK)
	request(http.MethodPost, item+"/vrfs", map[string]any{
		"vrf_name": "CORP", "snmp_context": "CORP",
	}, http.StatusCreated)
	assertV2c(request(http.MethodPut, item, map[string]any{
		"snmp_version": "v2c", "snmp_community": "SwitchContractCommunity#43",
	}, http.StatusOK), false, true)
	assertV2c(request(http.MethodGet, item, nil, http.StatusOK), false, true)
	if stored("SHA256", "AES128") != secrets {
		t.Error("切換到 v2c 只應隱藏 v3 欄位，不應清除 v3 憑證")
	}
	restored := request(http.MethodPut, item, map[string]any{"snmp_version": "v3"}, http.StatusOK)
	assertFields(restored, map[string]any{"v3_username": "poll-user", "v3_auth_protocol": "SHA256", "v3_priv_protocol": "AES128", "has_v3_creds": true, "has_v3_warning": false})

	// 舊資料的未知驗證協定只應在讀取時省略，不影響其他欄位或交換器。
	if _, err := db.ExecContext(ctx, `UPDATE switches SET v3_auth_protocol='sha512' WHERE id=?`, int64(id)); err != nil {
		t.Fatal(err)
	}
	wantLegacy := map[string]any{
		"id": id, "name": "核心交換器", "mgmt_ip": "192.0.2.15", "snmp_version": "v3", "notes": "僅更新備註",
		"v3_username": "poll-user", "v3_priv_protocol": "AES128", "has_v3_creds": true, "has_v3_warning": false,
	}
	legacy := request(http.MethodGet, item, nil, http.StatusOK)
	assertFields(legacy, wantLegacy)
	assertAbsent(legacy, "v3_auth_protocol")
	listed = request(http.MethodGet, collection, nil, http.StatusOK)
	items, ok = listed["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("交換器清單應保留兩筆資料，實際 %v", listed["items"])
	}
	byID := make(map[float64]map[string]any, len(items))
	for _, entry := range items {
		data, ok := entry.(map[string]any)
		entryID, hasID := data["id"].(float64)
		if !ok || !hasID {
			t.Fatalf("交換器清單項目未帶有效 ID：%v", entry)
		}
		byID[entryID] = data
	}
	assertFields(byID[id], wantLegacy)
	assertAbsent(byID[id], "v3_auth_protocol")
	assertFields(byID[v2cID], map[string]any{"name": "舊版交換器", "mgmt_ip": "192.0.2.16"})
	assertV2c(byID[v2cID], true, false)
	if stored("sha512", "AES128") != secrets {
		t.Error("讀取舊資料不應改寫憑證")
	}

	wantLegacy["notes"] = "保留舊協定"
	partial = request(http.MethodPut, item, map[string]any{"notes": "保留舊協定"}, http.StatusOK)
	assertFields(partial, wantLegacy)
	assertAbsent(partial, "v3_auth_protocol")
	stored("sha512", "AES128")
	invalid := request(http.MethodPut, item, map[string]any{"v3_auth_proto": "sha512"}, http.StatusUnprocessableEntity)
	assertFields(invalid, map[string]any{"code": "validation_error"})
	stored("sha512", "AES128")

	// 分別修正兩個欄位；修正其中之一不應改寫另一個未知協定。
	if _, err := db.ExecContext(ctx, `UPDATE switches SET v3_priv_protocol='aes256' WHERE id=?`, int64(id)); err != nil {
		t.Fatal(err)
	}
	repaired := request(http.MethodPut, item, map[string]any{"v3_auth_protocol": "SHA256"}, http.StatusOK)
	assertFields(repaired, map[string]any{"v3_auth_protocol": "SHA256", "notes": "保留舊協定"})
	assertAbsent(repaired, "v3_priv_protocol")
	stored("SHA256", "aes256")
	repaired = request(http.MethodPut, item, map[string]any{"v3_priv_proto": "aes128"}, http.StatusOK)
	wantLegacy["v3_auth_protocol"] = "SHA256"
	assertFields(repaired, wantLegacy)
	if stored("SHA256", "AES128") != secrets {
		t.Error("修正協定不應改寫憑證")
	}
}
