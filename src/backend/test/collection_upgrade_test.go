package test

import (
	"context"
	"testing"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/database"
	"github.com/jeffhou369/wurzburg/backend/internal/testutil"
	"github.com/jeffhou369/wurzburg/backend/migrations"
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	mariadbmod "github.com/testcontainers/testcontainers-go/modules/mariadb"
)

func TestCollectionUpgradeKeepsKnownOfflineDate(t *testing.T) {
	if testing.Short() {
		t.Skip("需隔離 MariaDB")
	}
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
	goose.SetBaseFS(migrations.FS)
	defer goose.SetBaseFS(nil)
	if err = goose.SetDialect("mysql"); err != nil {
		t.Fatal(err)
	}
	if err = goose.UpTo(db, ".", 20261112000005); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewTestClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	seed := testutil.NewSeeder(t, db, clk)
	sw, vrf := seed.SeedSwitch("舊來源", "192.0.2.1", "ios-xe", "v3")
	sub := seed.SeedSubnet("192.0.2.0/24", "managed", nil)
	if _, err = db.Exec(`INSERT INTO subnet_gateways(subnet_id,ip_address,switch_id) VALUES (?,'192.0.2.1',?)`, sub, sw); err != nil {
		t.Fatal(err)
	}
	eventDate := clk.Now()
	lastSeen := eventDate.AddDate(0, 0, -100)
	res, err := db.Exec(`INSERT INTO ip_records(subnet_id,ip_address,presence,last_seen_at) VALUES (?,'192.0.2.2','offline',?), (?,'192.0.2.3','offline',?)`, sub, lastSeen, sub, lastSeen)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO ip_events(ip_record_id,ip_address,event_type,occurred_at) VALUES (?,'192.0.2.2','offline',?)`, id, eventDate); err != nil {
		t.Fatal(err)
	}
	var before time.Time
	if err = db.QueryRow(`SELECT UTC_TIMESTAMP()`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err = database.RunMigrations(db, migrations.FS, "."); err != nil {
		t.Fatal(err)
	}
	var known, unknown time.Time
	if err = db.QueryRow(`SELECT offline_since FROM ip_records WHERE ip_address='192.0.2.2'`).Scan(&known); err != nil || !known.Equal(eventDate) {
		t.Fatalf("有離線事件的紀錄：%v %v", known, err)
	}
	if err = db.QueryRow(`SELECT offline_since FROM ip_records WHERE ip_address='192.0.2.3'`).Scan(&unknown); err != nil || unknown.Before(before) {
		t.Fatalf("無離線事件的紀錄應從升級時保留：%v %v", unknown, err)
	}
	var source int64
	if err = db.QueryRow(`SELECT vrf_config_id FROM subnet_gateways WHERE ip_address='192.0.2.1'`).Scan(&source); err != nil || source != vrf {
		t.Fatalf("升級後的來源：%d %v", source, err)
	}
}
