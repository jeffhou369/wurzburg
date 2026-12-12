package test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/config"
	"github.com/jeffhou369/wurzburg/backend/internal/database"
	"github.com/jeffhou369/wurzburg/backend/internal/iprecords"
	"github.com/jeffhou369/wurzburg/backend/internal/server"
	"github.com/jeffhou369/wurzburg/backend/internal/testutil"
	"github.com/jeffhou369/wurzburg/backend/migrations"
	"github.com/testcontainers/testcontainers-go"
	mariadbmod "github.com/testcontainers/testcontainers-go/modules/mariadb"
)

func verifyIPRecordsTargetAuthSource(t *testing.T) {
	ctx := context.Background()
	container, err := mariadbmod.Run(ctx, "mariadb:11.4", mariadbmod.WithDatabase("wurzburg"), mariadbmod.WithUsername("wurzburg"), mariadbmod.WithPassword("wurzburg_test_pw"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(container) })
	dsn, err := container.ConnectionString(ctx, "parseTime=true&loc=UTC")
	if err != nil {
		t.Fatal(err)
	}
	db, err := connectTestDB(t, ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := database.RunMigrations(db, migrations.FS, "."); err != nil {
		t.Fatal(err)
	}

	clk := clock.NewTestClock(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC))
	srv := server.New(&config.Config{AppEnv: "test"}, db, clk)
	srv.Mount(iprecords.NewHandler(db, clk, srv.Settings, srv.Audit))
	router := apiRouter(t, srv)

	seed := testutil.NewSeeder(t, db, clk)
	admin := seed.SeedAdmin("target-test-admin")
	owner := seed.SeedUser("original-owner", "user", "ad", "", "原擁有者")
	subnet := seed.SeedSubnet("10.49.0.0/24", "managed", nil)
	seed.SeedUser("shared", "user", "local", "", "本機帳號")
	ad := seed.SeedUser("shared", "user", "ad", "", "AD 帳號")
	radius := seed.SeedUser("shared", "user", "radius", "", "RADIUS 帳號")
	fallback := seed.SeedUser("fallback", "user", "local", "", "唯一啟用帳號")
	disabled := seed.SeedUser("fallback", "user", "radius", "", "已停用帳號")
	if _, err := db.ExecContext(ctx, `UPDATE users SET enabled = FALSE WHERE id = ?`, disabled); err != nil {
		t.Fatal(err)
	}
	seed.SeedUser("ambiguous", "user", "local", "", "本機帳號")
	seed.SeedUser("ambiguous", "user", "ad", "", "AD 帳號")

	cases := []struct {
		name         string
		activeSource string
		username     string
		wantOwner    int64
	}{
		{"優先選 AD", "ad", "shared", ad},
		{"優先選 RADIUS", "radius", "shared", radius},
		{"目前來源帳號停用時選唯一啟用帳號", "radius", "fallback", fallback},
		{"目前來源無同名帳號且有多筆候選", "radius", "ambiguous", 0},
		{"沒有啟用來源且有多筆候選", "none", "shared", 0},
	}
	actions := []struct {
		name        string
		usernameKey string
		seedOpts    *testutil.IPRecordSeedOpts
	}{
		{"register", "owner_username", nil},
		{"reassign", "target_username", &testutil.IPRecordSeedOpts{Registration: "registered", OwnerUserID: &owner}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := srv.Settings.Set(ctx, "active_auth_source", tc.activeSource); err != nil {
				t.Fatal(err)
			}
			for j, action := range actions {
				t.Run(action.name, func(t *testing.T) {
					n := 10 + i*len(actions) + j
					id := seed.SeedIPRecord(fmt.Sprintf("10.49.0.%d", n), fmt.Sprintf("02:00:00:00:00:%02x", n), subnet, action.seedOpts)
					body := map[string]any{"ip_record_ids": []int64{id}, action.usernameKey: tc.username}
					if action.name == "register" {
						body["owner_mail"] = "registration@example.test"
					}
					w := httptest.NewRecorder()
					router.ServeHTTP(w, testutil.NewAuthRequest(http.MethodPost, "/api/v1/ip-records/actions/"+action.name, body, admin, "admin", "target-test-admin"))

					var response struct {
						Code      string `json:"code"`
						Succeeded int    `json:"succeeded_count"`
					}
					if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
						t.Fatalf("無法解析回應：%v，內容：%s", err, w.Body.String())
					}
					want := sql.NullInt64{Int64: tc.wantOwner, Valid: tc.wantOwner != 0}
					if !want.Valid {
						if w.Code != http.StatusUnprocessableEntity || response.Code != "target_user_not_found" {
							t.Fatalf("預期回覆目標不存在，實際為 %d：%s", w.Code, w.Body.String())
						}
						if action.seedOpts != nil {
							want = sql.NullInt64{Int64: owner, Valid: true}
						}
					} else if w.Code != http.StatusOK || response.Succeeded != 1 {
						t.Fatalf("預期成功更新一筆紀錄，實際為 %d：%s", w.Code, w.Body.String())
					}
					var got sql.NullInt64
					if err := db.QueryRowContext(ctx, `SELECT owner_user_id FROM ip_records WHERE id = ?`, id).Scan(&got); err != nil {
						t.Fatal(err)
					}
					if got != want {
						t.Fatalf("擁有者 ID 為 %+v，預期 %+v", got, want)
					}
				})
			}
		})
	}
}
