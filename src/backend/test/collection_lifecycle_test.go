package test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/dashboard"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/purge"
	"github.com/jeffhou369/wurzburg/backend/internal/reconciliation"
	"github.com/jeffhou369/wurzburg/backend/internal/subnets"
	"github.com/jeffhou369/wurzburg/backend/internal/switches"
)

func TestCollectionSourceLifecycle(t *testing.T) {
	f := newReviewFixture(t)
	ctx := context.Background()
	scope := subnets.NewScopeService(f.db, f.clk, f.srv.Audit, "")
	rec := reconciliation.NewService(f.db, f.clk, f.srv.Settings, subnets.NewResolver(f.db), nil)
	f.srv.Mount(switches.NewHandler(f.db, f.clk, nil, f.srv.Audit, nil), dashboard.NewHandler(f.db, f.clk, nil))
	a, va := f.seed.SeedSwitch("來源 A", "192.0.2.1", "ios-xe", "v3")
	b, vb := f.seed.SeedSwitch("來源 B", "192.0.2.2", "nx-os", "v3")
	ip := "10.55.0.10"
	x := &interfaces.PollOutput{SwitchID: a, VRFConfigID: va, VRFName: "default", ConfigRevision: 1}
	y := &interfaces.PollOutput{SwitchID: b, VRFConfigID: vb, VRFName: "default", ConfigRevision: 1}
	apply := func(out ...*interfaces.PollOutput) {
		t.Helper()
		if err := scope.ApplyInterfaceAddresses(ctx, out); err != nil {
			t.Fatal(err)
		}
	}
	round := func(out ...*interfaces.PollOutput) {
		t.Helper()
		if err := rec.ReconcileObservations(ctx, out, nil); err != nil {
			t.Fatal(err)
		}
	}
	count := func(want int, q string, args ...any) {
		t.Helper()
		var n int
		if err := f.db.QueryRow(q, args...).Scan(&n); err != nil || n != want {
			t.Fatalf("計數 %d，預期 %d，錯誤 %v", n, want, err)
		}
	}
	mutate := func(method, path string, body any, code int) {
		t.Helper()
		w := f.request(method, path, body, f.adminID, "admin")
		if w.Code != code {
			t.Fatalf("%s %s 回應 %d，預期 %d：%s", method, path, w.Code, code, w.Body.String())
		}
	}
	update := func(path string, body any, code int) { mutate(http.MethodPut, path, body, code) }
	swPath := fmt.Sprintf("/api/v1/switches/%d", a)
	t.Run("成功來源可替換空快照並保留其他來源", func(t *testing.T) {
		x.ARPObservations = []interfaces.ARPObservation{{IPAddress: ip, MACAddress: rrMAC1}}
		round(x)
		count(1, "SELECT COUNT(*) FROM undetermined_prefixes WHERE ip_address=?", ip)
		addr := interfaces.InterfaceAddress{IPAddress: "10.55.0.1", NetMask: "255.255.255.0", IfName: "Vlan1"}
		x.InterfaceAddresses = []interfaces.InterfaceAddress{addr}
		y.InterfaceAddresses = []interfaces.InterfaceAddress{addr}
		apply(x, y)
		count(0, "SELECT COUNT(*) FROM undetermined_prefixes WHERE ip_address=?", ip)
		x.InterfaceAddresses = nil
		apply(x)
		count(1, "SELECT COUNT(*) FROM subnet_gateways WHERE ip_address=?", addr.IPAddress)
		count(1, "SELECT COUNT(*) FROM subnets WHERE cidr='10.55.0.0/24' AND NOT source_missing")
		y.InterfaceAddresses = nil
		apply(y)
		count(0, "SELECT COUNT(*) FROM subnet_gateways WHERE ip_address=?", addr.IPAddress)
		count(1, "SELECT COUNT(*) FROM subnets WHERE cidr='10.55.0.0/24' AND source_missing")
		var id int64
		if err := f.db.QueryRow("SELECT id FROM subnets WHERE cidr='10.55.0.0/24'").Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Exec("UPDATE subnets SET state='managed' WHERE id=?", id); err != nil {
			t.Fatal(err)
		}
		x.ARPObservations = append(x.ARPObservations, interfaces.ARPObservation{IPAddress: addr.IPAddress, MACAddress: rrMAC2})
		round(x)
		count(2, "SELECT COUNT(*) FROM ip_records WHERE presence='online'")
	})
	t.Run("無關 VRF、寫入故障與遲到結果", func(t *testing.T) {
		update(fmt.Sprintf("%s/vrfs/%d", swPath, vb), map[string]any{"enabled": false}, 404)
		count(2, "SELECT COUNT(*) FROM arp_sightings WHERE vrf_config_id=?", va)
		if _, err := f.db.Exec(`CREATE TRIGGER reject_vrf_audit BEFORE INSERT ON audit_logs FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='拒絕寫入'`); err != nil {
			t.Fatal(err)
		}
		update(fmt.Sprintf("%s/vrfs/%d", swPath, va), map[string]any{"enabled": false}, 500)
		count(2, "SELECT COUNT(*) FROM arp_sightings WHERE vrf_config_id=?", va)
		if _, err := f.db.Exec("DROP TRIGGER reject_vrf_audit"); err != nil {
			t.Fatal(err)
		}
		f.clk.Advance(100 * 24 * time.Hour)
		update(swPath, map[string]any{"snmp_port": 1161, "timeout_ms": 4200, "role_label": "A", "notes": "保留"}, 200)
		update(swPath, map[string]any{"enabled": false}, 200)
		count(1, "SELECT COUNT(*) FROM switches WHERE id=? AND snmp_port=1161 AND timeout_ms=4200 AND role_label='A' AND notes='保留'", a)
		x.InterfaceAddresses = []interfaces.InterfaceAddress{{IPAddress: "10.55.0.1", NetMask: "255.255.255.0"}}
		apply(x)
		round(x)
		count(0, "SELECT COUNT(*) FROM arp_sightings WHERE vrf_config_id=?", va)
		count(0, "SELECT COUNT(*) FROM subnet_gateways WHERE vrf_config_id=?", va)
		ps := purge.NewService(f.db, f.clk, f.srv.Settings, f.srv.Audit)
		if n, err := ps.RunAutoPurge(ctx); err != nil || n != 0 {
			t.Fatalf("剛離線應保留：%d %v", n, err)
		}
		update(swPath, map[string]any{"enabled": true}, 200)
		apply(x)
		round(x)
		count(0, "SELECT COUNT(*) FROM arp_sightings WHERE vrf_config_id=?", va)
		f.clk.Advance(91 * 24 * time.Hour)
		if n, err := ps.RunAutoPurge(ctx); err != nil || n != 2 {
			t.Fatalf("滿保留期應清除：%d %v", n, err)
		}
		mutate(http.MethodPost, swPath+"/vrfs", map[string]any{"vrf_name": "PROD", "snmp_context": "PROD"}, 201)
		var prod int64
		if err := f.db.QueryRow("SELECT id FROM vrf_read_configs WHERE switch_id=? AND vrf_name='PROD'", a).Scan(&prod); err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("%s/vrfs/%d", swPath, prod)
		update(path, map[string]any{"vrf_name": "LAB", "snmp_context": "LAB", "enabled": false}, 200)
		mutate(http.MethodDelete, path, nil, 204)
		count(3, "SELECT COUNT(*) FROM audit_logs WHERE action IN ('vrf.create','vrf.update','vrf.delete') AND target_id=?", fmt.Sprint(prod))
	})
	t.Run("儀表板排除停用設備失敗狀態", func(t *testing.T) {
		update(swPath, map[string]any{"enabled": false}, 200)
		if _, err := f.db.Exec("UPDATE vrf_read_configs SET last_status='failed' WHERE id=?", va); err != nil {
			t.Fatal(err)
		}
		w := f.request(http.MethodGet, "/api/v1/dashboard/stats", nil, f.adminID, "user")
		var stats struct {
			Failed  int `json:"failed_vrf_count"`
			Options []struct {
				ID   int64
				Name string
			} `json:"switch_options"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil || w.Code != 200 || stats.Failed != 0 || len(stats.Options) != 2 || stats.Options[0].ID != a || stats.Options[1].ID != b {
			t.Fatalf("儀表板選項與失敗筆數：%s", w.Body.String())
		}
	})
}

func TestCollectionConflictSourceHistory(t *testing.T) {
	r := newRRRig(t)
	r.seeder.SeedSubnet("10.20.55.0/24", "managed", nil)
	a := r.newSource("歷史來源")
	const ip = "10.20.55.9"
	first := r.clk.Now()
	r.round([]*interfaces.PollOutput{r.obs(a, ip, rrMAC1)})
	r.register(ip)
	// 原來源離線後才回報新 MAC，衝突必須能指出上一次採信 MAC 的來源。
	r.round([]*interfaces.PollOutput{r.obs(a)})
	r.round([]*interfaces.PollOutput{r.obs(a)})
	if r.ip(ip).Presence != "offline" {
		t.Fatal("測試前提：已登記 IP 應離線")
	}
	changed := r.clk.Now()
	r.round([]*interfaces.PollOutput{r.obs(a, ip, rrMAC2)})
	c := r.activeConflict(ip)
	if c == nil {
		t.Fatal("應開立衝突")
	}
	path := fmt.Sprintf("/api/v1/conflicts/%d", c.ID)
	check := func() {
		t.Helper()
		w := r.asAdmin(http.MethodGet, path, nil)
		var d struct {
			Sources []struct {
				MAC   string    `json:"mac_address"`
				First time.Time `json:"first_seen_at"`
				Last  time.Time `json:"last_seen_at"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil || w.Code != 200 || len(d.Sources) != 2 {
			t.Fatalf("衝突來源不完整：%s", w.Body.String())
		}
		for _, s := range d.Sources {
			want := first
			if s.MAC == rrMAC2 {
				want = changed
			}
			if !s.First.Equal(want) || !s.Last.Equal(want) {
				t.Fatalf("MAC %s 來源時間 %v–%v，預期 %v", s.MAC, s.First, s.Last, want)
			}
		}
	}
	check()
	r.round([]*interfaces.PollOutput{r.obs(a)})
	r.round([]*interfaces.PollOutput{r.obs(a)})
	check()
}
