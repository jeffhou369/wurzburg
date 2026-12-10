package test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/jeffhou369/wurzburg/backend/internal/config"
	"github.com/jeffhou369/wurzburg/backend/internal/conflicts"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/iprecords"
	"github.com/jeffhou369/wurzburg/backend/internal/reconciliation"
	"github.com/jeffhou369/wurzburg/backend/internal/server"
	"github.com/jeffhou369/wurzburg/backend/internal/subnets"
	"github.com/jeffhou369/wurzburg/backend/internal/testutil"
)

// RunCard04ConflictRegressions 沿用既有的 MariaDB 測試環境，不另啟容器。
func RunCard04ConflictRegressions(t *testing.T, b *saBase) {
	t.Run("Card04ResolveAtomicity", func(t *testing.T) { card04ResolveAtomicity(t, b) })
	t.Run("Card04ResolveAfterConcurrentAutoResolution", func(t *testing.T) { card04ResolveAfterConcurrentAutoResolution(t, b) })
	t.Run("Card04FailedLiveSource", func(t *testing.T) { card04FailedLiveSource(t, b) })
	t.Run("Card04FailedHistoricalSource", func(t *testing.T) { card04FailedHistoricalSource(t, b) })
}

func newCard04Rig(t *testing.T, b *saBase, cidr string) *rrRig {
	t.Helper()
	srv := server.New(&config.Config{Port: 8080, CampusName: "Würzburg", AppEnv: "test"}, b.db, b.clk)
	srv.Mount(conflicts.NewHandler(b.db, b.clk, srv.Audit, nil), iprecords.NewHandler(b.db, b.clk, srv.Settings, srv.Audit))
	seeder := testutil.NewSeeder(t, b.db, b.clk)
	seeder.SeedSubnet(cidr, "managed", nil)
	return &rrRig{
		t: t, ctx: context.Background(), db: b.db, clk: b.clk, seeder: seeder, router: apiRouter(t, srv),
		svc:     reconciliation.NewService(b.db, b.clk, srv.Settings, subnets.NewResolver(b.db), nil),
		adminID: b.adminID,
		userID:  b.chenID,
	}
}

func card04OpenConflict(rig *rrRig, addr string) *rrConflict {
	rig.t.Helper()
	a, b := rig.newSource("card04-a-"+addr), rig.newSource("card04-b-"+addr)
	rig.round([]*interfaces.PollOutput{rig.obs(a, addr, rrMAC1), rig.obs(b)})
	rig.register(addr)
	rig.round([]*interfaces.PollOutput{rig.obs(a, addr, rrMAC1), rig.obs(b, addr, rrMAC2)})
	rig.wantActiveConflict(addr, "open", rrMAC1, rrMAC1, rrMAC2)
	return rig.activeConflict(addr)
}

func card04AssertIP(t *testing.T, db *sql.DB, addr, wantMAC, wantRegistration string, wantRegistered bool) {
	t.Helper()
	var mac, registration, mail string
	var owner, expires bool
	if err := db.QueryRow(`SELECT mac_address, registration, owner_mail, owner_user_id IS NOT NULL, expires_at IS NOT NULL FROM ip_records WHERE ip_address = ?`, addr).
		Scan(&mac, &registration, &mail, &owner, &expires); err != nil {
		t.Fatalf("查詢 IP 紀錄失敗: %v", err)
	}
	wantMail := ""
	if wantRegistered {
		wantMail = "chen@example.com"
	}
	if mac != wantMAC || registration != wantRegistration || mail != wantMail || owner != wantRegistered || expires != wantRegistered {
		t.Fatalf("IP %s 裁決後欄位不符預期：MAC %s，登記 %s，擁有者信箱 %q，擁有者存在 %v，到期時間存在 %v", addr, mac, registration, mail, owner, expires)
	}
}

func card04AuditCount(t *testing.T, db *sql.DB, conflictID int64, want int) {
	t.Helper()
	var got int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE action = 'conflict.resolve' AND target_id = ?`, fmt.Sprint(conflictID)).Scan(&got); err != nil || got != want {
		t.Fatalf("裁決稽核筆數 = %d，預期 %d，查詢錯誤 %v", got, want, err)
	}
}

func card04ResolveAtomicity(t *testing.T, b *saBase) {
	const addr, peer = "10.24.41.11", "10.24.41.110"
	rig := newCard04Rig(t, b, "10.24.41.0/24")
	conflict := card04OpenConflict(rig, addr)
	keep := card04OpenConflict(rig, peer)
	path := fmt.Sprintf("/api/v1/conflicts/%d/resolve", conflict.ID)
	targetKeys := []string{"unreg|" + addr + "|" + rrMAC1, "unreg|" + addr + "|" + rrMAC2,
		"expiry|" + addr + "|2027-02-10|1", "expiry|" + addr + "|2027-02-10|2"}
	peerKeys := []string{"unreg|" + peer + "|" + rrMAC1, "expiry|" + peer + "|2027-02-10|1"}
	for _, key := range append(append([]string(nil), targetKeys...), peerKeys...) {
		kind := "unregistered_digest"
		if strings.HasPrefix(key, "expiry|") {
			kind = "expiry_reminder"
		}
		rig.seeder.SeedNotificationState(key, kind, true)
	}
	wantKeys := func(t *testing.T, targetCount int) {
		t.Helper()
		for _, group := range []struct {
			keys []string
			want int
		}{{targetKeys, targetCount}, {peerKeys, 1}} {
			for _, key := range group.keys {
				var count int
				if err := b.db.QueryRow(`SELECT COUNT(*) FROM notification_states WHERE dedup_key = ?`, key).Scan(&count); err != nil || count != group.want {
					t.Errorf("去重鍵 %s 筆數 = %d，預期 %d，查詢錯誤 %v", key, count, group.want, err)
				}
			}
		}
	}
	wantUnchanged := func(t *testing.T) {
		t.Helper()
		card04AssertIP(t, b.db, addr, rrMAC1, "registered", true)
		if got := rig.with(t).activeConflict(addr); !reflect.DeepEqual(got, conflict) {
			t.Errorf("原衝突不可變更：實際 %+v，原值 %+v", got, conflict)
		}
		wantKeys(t, 1)
		card04AuditCount(t, b.db, conflict.ID, 0)
	}

	for _, mac := range []string{"not-a-mac", "02:00:00:00:00:03"} {
		rec := rig.asAdmin(http.MethodPost, path, map[string]string{"resolution": "adopt_new_release_reg", "adopted_mac": mac})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("不合法或不在候選中的 MAC 應回 422：%d %s", rec.Code, rec.Body.String())
		}
		wantUnchanged(t)
	}

	release := map[string]string{"resolution": "adopt_new_release_reg", "note": "換機釋放登記"}
	for _, step := range []string{"UPDATE ON ip_records", "DELETE ON notification_states", "UPDATE ON ip_conflicts", "INSERT ON audit_logs"} {
		t.Run(step, func(t *testing.T) {
			// 故障由 MariaDB 在指定寫入點觸發；不用替身資料庫推論回滾結果。
			const name = "card04_fail_resolve_step"
			b.installTrigger(t, name, `CREATE TRIGGER `+name+` BEFORE `+step+` FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = '測試裁決寫入失敗'`)
			rec := rig.asAdmin(http.MethodPost, path, release)
			if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "測試裁決寫入失敗") {
				t.Fatalf("寫入失敗應回 500 且不回傳資料庫錯誤原文：%d %s", rec.Code, rec.Body.String())
			}
			wantUnchanged(t)
		})
	}

	// 不傳 adopted_mac：稽核須寫入真正採用的候選，而非空字串。
	if rec := rig.asAdmin(http.MethodPost, path, release); rec.Code != http.StatusOK {
		t.Fatalf("釋放登記失敗：%d %s", rec.Code, rec.Body.String())
	}
	rig.wantResolvedLast(addr, "adopt_new_release_reg")
	card04AssertIP(t, b.db, addr, rrMAC2, "unregistered", false)
	wantKeys(t, 0)
	card04AuditCount(t, b.db, conflict.ID, 1)
	var detailJSON string
	if err := b.db.QueryRow(`SELECT details_json FROM audit_logs WHERE action = 'conflict.resolve' AND target_id = ?`, fmt.Sprint(conflict.ID)).Scan(&detailJSON); err != nil {
		t.Fatalf("查詢裁決稽核明細失敗: %v", err)
	}
	var detail map[string]string
	if err := json.Unmarshal([]byte(detailJSON), &detail); err != nil || detail["before_mac"] != rrMAC1 || detail["after_mac"] != rrMAC2 {
		t.Fatalf("稽核應記錄實際採信的 MAC：%s，解析錯誤 %v", detailJSON, err)
	}

	// 明確指定候選 MAC 並保留登記時，仍應換 MAC，但不清除去重狀態。
	if rec := rig.asAdmin(http.MethodPost, fmt.Sprintf("/api/v1/conflicts/%d/resolve", keep.ID), map[string]string{
		"resolution": "adopt_new_keep_reg", "adopted_mac": "0200.0000.0002",
	}); rec.Code != http.StatusOK {
		t.Fatalf("採信新 MAC 並保留登記失敗：%d %s", rec.Code, rec.Body.String())
	}
	rig.wantResolvedLast(peer, "adopt_new_keep_reg")
	card04AssertIP(t, b.db, peer, rrMAC2, "registered", true)
	wantKeys(t, 0)
}

func card04ResolveAfterConcurrentAutoResolution(t *testing.T, b *saBase) {
	const addr = "10.24.42.11"
	rig := newCard04Rig(t, b, "10.24.42.0/24")
	conflict := card04OpenConflict(rig, addr)
	tx, err := b.db.BeginTx(rig.ctx, nil)
	if err != nil {
		t.Fatalf("開啟整併情境交易失敗: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	// 暫不提交自動解消，讓管理員請求一定會碰到實際的 InnoDB 列鎖。
	if _, err := tx.ExecContext(rig.ctx, `UPDATE ip_conflicts SET status = 'resolved', resolution = 'auto_vanished', resolved_by = 'system', resolved_at = ? WHERE id = ?`, rig.clk.Now(), conflict.ID); err != nil {
		t.Fatalf("設定併發自動解消情境失敗: %v", err)
	}
	result := &saAsyncResult{done: make(chan struct{})}
	defer func() {
		if !result.finished() {
			_ = tx.Rollback()
			result.wait(t)
		}
	}()
	go func() {
		defer close(result.done)
		result.rec = rig.asAdmin(http.MethodPost, fmt.Sprintf("/api/v1/conflicts/%d/resolve", conflict.ID), map[string]string{
			"resolution": "adopt_new_release_reg", "adopted_mac": rrMAC2,
		})
	}()
	saWaitLockWaits(t, b.rootDB, 1)
	if result.finished() {
		t.Fatal("持鎖期間裁決請求不應完成")
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交自動解消失敗: %v", err)
	}
	if rec := result.wait(t); rec.Code != http.StatusConflict {
		t.Fatalf("解鎖後應拒絕使用舊狀態裁決：%d %s", rec.Code, rec.Body.String())
	}
	rig.wantResolvedLast(addr, "auto_vanished")
	card04AssertIP(t, b.db, addr, rrMAC1, "registered", true)
	card04AuditCount(t, b.db, conflict.ID, 0)
}

func card04Absent(rig *rrRig, addr string, want int) {
	rig.t.Helper()
	c := rig.activeConflict(addr)
	if c == nil || c.Status != "in_progress" {
		rig.t.Fatalf("位址 %s 應有處理中衝突，實際 %+v", addr, c)
	}
	var got int
	if err := rig.db.QueryRow(`SELECT other_mac_absent_rounds FROM ip_conflicts WHERE id = ?`, c.ID).Scan(&got); err != nil || got != want {
		rig.t.Fatalf("位址 %s 缺席輪數 = %d，預期 %d，查詢錯誤 %v", addr, got, want, err)
	}
}

func card04FailedLiveSource(t *testing.T, b *saBase) {
	const held, control = "10.24.43.11", "10.24.43.12"
	rig := newCard04Rig(t, b, "10.24.43.0/24")
	a, old, late := rig.newSource("card04-live-a"), rig.newSource("card04-live-b"), rig.newSource("card04-live-c")
	adopted := rig.obs(a, held, rrMAC1, control, rrMAC1)
	rig.round([]*interfaces.PollOutput{adopted, rig.obs(old, held, rrMAC2, control, rrMAC2), rig.obs(late)})
	rig.keepAdopted(held)
	rig.keepAdopted(held) // 同秒重送相同裁決；仍是處理中，不應誤回 409。
	rig.keepAdopted(control)

	// 兩筆都只剩採信 MAC；late 才首次看到 held，沒有出現在本次衝突的來源歷史中。
	oldAdopted := rig.obs(old, held, rrMAC1, control, rrMAC1)
	rig.round([]*interfaces.PollOutput{adopted, oldAdopted, rig.obs(late, held, rrMAC1)})
	card04Absent(rig, held, 1)
	card04Absent(rig, control, 1)
	rig.wantSightings(held, 3)
	var historical int
	if err := b.db.QueryRow(`SELECT COUNT(*) FROM conflict_sources WHERE conflict_id = ? AND vrf_config_id = ?`, rig.activeConflict(held).ID, late.vrfID).Scan(&historical); err != nil || historical != 0 {
		t.Fatalf("對照條件錯誤：晚加入來源不應已有歷史，實際 %d 筆，查詢錯誤 %v", historical, err)
	}

	rig.round([]*interfaces.PollOutput{adopted, oldAdopted}, late)
	card04Absent(rig, held, 1)
	rig.wantSightings(held, 3)
	rig.wantResolvedLast(control, "keep_adopted")
	rig.round([]*interfaces.PollOutput{adopted, oldAdopted, rig.obs(late, held, rrMAC1)})
	rig.wantResolvedLast(held, "keep_adopted")
}

func card04FailedHistoricalSource(t *testing.T, b *saBase) {
	const held, empty = "10.24.44.11", "10.24.44.12"
	rig := newCard04Rig(t, b, "10.24.44.0/24")
	a, old, unrelated := rig.newSource("card04-history-a"), rig.newSource("card04-history-b"), rig.newSource("card04-history-c")
	rig.round([]*interfaces.PollOutput{
		rig.obs(a, held, rrMAC1, empty, rrMAC1), rig.obs(old, held, rrMAC2, empty, rrMAC2), rig.obs(unrelated),
	})
	rig.keepAdopted(held)
	rig.keepAdopted(empty)

	// 舊來源的觀測老化移除，同 VRF 的第二個 MAC 仍在，所以缺席輪數維持零。
	both := rig.obs(a, held, rrMAC1, held, rrMAC2, empty, rrMAC1, empty, rrMAC2)
	for i := 0; i < 2; i++ {
		rig.round([]*interfaces.PollOutput{both, rig.obs(old)})
	}
	rig.wantSightings(held, 1)
	rig.wantSightings(empty, 1)
	card04Absent(rig, held, 0)

	// 舊來源失敗時，held 即使只有採信 MAC 也不前進；empty 最後一筆現存觀測也在這段期間移除。
	for i := 0; i < 2; i++ {
		rig.round([]*interfaces.PollOutput{rig.obs(a, held, rrMAC1)}, old)
		card04Absent(rig, held, 0)
	}
	rig.wantSightings(empty, 0)
	card04Absent(rig, empty, 0)
	rig.round([]*interfaces.PollOutput{rig.obs(unrelated)}, old)
	card04Absent(rig, empty, 0)

	// 舊來源恢復且未回報這兩個 IP。empty 無現存觀測可再移除，仍須重新決策。
	adopted := rig.obs(a, held, rrMAC1)
	rig.round([]*interfaces.PollOutput{adopted, rig.obs(old)})
	rig.wantResolvedLast(empty, "keep_adopted")
	card04Absent(rig, held, 1)
	// 另一個來源又失敗，但成功來源確實回報其他 MAC，連續缺席仍必須歸零。
	rig.round([]*interfaces.PollOutput{rig.obs(a, held, rrMAC1, held, rrMAC2)}, old)
	card04Absent(rig, held, 0)
	rig.round([]*interfaces.PollOutput{adopted, rig.obs(old)})
	card04Absent(rig, held, 1)
	rig.round([]*interfaces.PollOutput{adopted, rig.obs(old)})
	rig.wantResolvedLast(held, "keep_adopted")
}
