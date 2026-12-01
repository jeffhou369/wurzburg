package test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/jeffhou369/wurzburg/backend/internal/accounts"
	"github.com/jeffhou369/wurzburg/backend/internal/authsource"
	"github.com/jeffhou369/wurzburg/backend/internal/config"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/iprecords"
	"github.com/jeffhou369/wurzburg/backend/internal/server"
	"github.com/jeffhou369/wurzburg/backend/internal/testutil"
)

func TestIdentityRemediation(t *testing.T) {
	b := saStartDB(t)
	ctx := context.Background()
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	srv := server.New(&config.Config{AppEnv: "test", SecretKey: useSecret(t, "資料庫設定測試金鑰", hex.EncodeToString(key[:]))}, b.db, b.clk)
	fake := interfaces.NewFakeAuthSource()
	manager := authsource.NewDynamicManager(b.db, srv.Settings, srv.Audit)
	srv.Mount(accounts.NewHandler(b.db, b.clk, srv.Sessions, srv.Settings, srv.Audit, fake), iprecords.NewHandler(b.db, b.clk, srv.Settings, srv.Audit), manager)
	router := apiRouter(t, srv)
	request := func(method, path string, body any, uid int64, role string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, testutil.NewAuthRequest(method, path, body, uid, role, "identity-check"))
		return w
	}
	sub := b.seeder.SeedSubnet("10.88.0.0/24", "managed", nil)
	id := b.seeder.SeedIPRecord("10.88.0.9", "00:12:34:11:22:33", sub, nil)
	t.Run("同時登記僅提交一次", func(t *testing.T) {
		tx, err := b.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		var locked int64
		if err := tx.QueryRow(`SELECT id FROM ip_records WHERE id=? FOR UPDATE`, id).Scan(&locked); err != nil {
			t.Fatal(err)
		}
		done := make(chan *httptest.ResponseRecorder, 2)
		for _, uid := range []int64{b.chenID, b.wangID} {
			go func() {
				done <- request("POST", "/api/v1/ip-records/actions/register", map[string]any{"ip_record_ids": []int64{id}, "owner_mail": "contact@example.test"}, uid, "user")
			}()
		}
		saWaitLockWaits(t, b.rootDB, 2)
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		succeeded, skipped := 0, 0
		for range 2 {
			w := <-done
			var result struct {
				Success int `json:"succeeded_count"`
				Skip    int `json:"skipped_count"`
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
				t.Fatal(w.Body.String())
			}
			succeeded += result.Success
			skipped += result.Skip
		}
		var audits int
		if err := b.db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE action='registration.create' AND target_id='10.88.0.9'`).Scan(&audits); err != nil {
			t.Fatal(err)
		}
		if succeeded != 1 || skipped != 1 || audits != 1 {
			t.Fatalf("成功 %d、略過 %d、成功稽核 %d", succeeded, skipped, audits)
		}
	})
	t.Run("改派後重新檢查擁有者", func(t *testing.T) {
		id := b.seeder.SeedIPRecord("10.88.0.10", "00:12:34:11:22:34", sub, &testutil.IPRecordSeedOpts{Registration: "registered", OwnerUserID: &b.chenID})
		tx, err := b.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.Exec(`UPDATE ip_records SET owner_user_id=? WHERE id=?`, b.wangID, id); err != nil {
			t.Fatal(err)
		}
		done := make(chan *httptest.ResponseRecorder, 1)
		path := fmt.Sprintf("/api/v1/ip-records/%d", id)
		go func() {
			done <- request("PUT", path, map[string]any{"owner_mail": "oldowner@example.test"}, b.chenID, "user")
		}()
		saWaitLockWaits(t, b.rootDB, 1)
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if w := <-done; w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
		if w := request("PUT", path, map[string]any{}, b.chenID, "user"); w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
	})
	t.Run("兩位管理員同時停用仍保留一位", func(t *testing.T) {
		second := b.seeder.SeedAdmin("second-manager")
		tx, err := b.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.Exec(`UPDATE users SET enabled=enabled WHERE id IN (?,?)`, b.adminID, second); err != nil {
			t.Fatal(err)
		}
		done := make(chan int, 2)
		for _, id := range []int64{b.adminID, second} {
			go func() {
				done <- request("POST", fmt.Sprintf("/api/v1/admins/%d/toggle", id), map[string]bool{"enabled": false}, b.adminID, "admin").Code
			}()
		}
		saWaitLockWaits(t, b.rootDB, 2)
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		result := map[int]int{}
		for range 2 {
			result[<-done]++
		}
		if result[200] != 1 || result[409] != 1 {
			t.Fatalf("停用結果 %v", result)
		}
	})
	t.Run("同名帳號使用驗證回傳來源", func(t *testing.T) {
		if err := srv.Settings.Set(ctx, "active_auth_source", "ad"); err != nil {
			t.Fatal(err)
		}
		fake.Users["chen"] = "SimRadiusIdentity#43"
		fake.Info["chen"] = &interfaces.OrgUserInfo{Username: "chen", DisplayName: "同名組織帳號", AuthSource: "radius"}
		w := postJSON(router, "/api/v1/auth/login/org", map[string]string{"username": "chen", "password": "SimRadiusIdentity#43"})
		var result struct {
			User struct {
				ID     int64
				Source string `json:"auth_source"`
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.User.ID == b.chenID || result.User.Source != "radius" {
			t.Fatal(w.Code, w.Body.String())
		}
	})
	t.Run("設定寫入故障回滾及讀取故障拒絕驗證", func(t *testing.T) {
		if err := srv.Settings.Set(ctx, "active_auth_source", "ad"); err != nil {
			t.Fatal(err)
		}
		if _, err := b.db.Exec(`CREATE TRIGGER fail_radius_secret BEFORE INSERT ON settings FOR EACH ROW BEGIN IF NEW.setting_key='radius_secret' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='模擬設定儲存失敗'; END IF; END`); err != nil {
			t.Fatal(err)
		}
		w := request("PUT", "/api/v1/settings/auth-source", map[string]any{"active_source": "radius", "radius_host": "radius.test", "radius_secret": "SimRadiusSecret#43"}, b.adminID, "admin")
		source, err := srv.Settings.Get(ctx, "active_auth_source")
		if w.Code != 500 || err != nil || source != "ad" {
			t.Fatal("寫入失敗應保留原驗證設定", w.Code, source, err)
		}
		if _, err := b.db.Exec(`RENAME TABLE settings TO unavailable_settings`); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := b.db.Exec(`RENAME TABLE unavailable_settings TO settings`); err != nil {
				t.Error(err)
			}
		}()
		if _, err := manager.Authenticate(ctx, "chen", ""); !errors.Is(err, interfaces.ErrAuthUnavailable) {
			t.Fatal(err)
		}
	})
}
