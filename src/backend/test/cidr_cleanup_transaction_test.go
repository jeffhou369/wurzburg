package test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/jeffhou369/wurzburg/backend/internal/dedupkey"
	"github.com/jeffhou369/wurzburg/backend/internal/subnets"
	"github.com/jeffhou369/wurzburg/backend/internal/testutil"
)

func TestCIDRCleanupRollsBackOnSummaryAuditFailure(t *testing.T) {
	f := newReviewFixture(t)
	f.srv.Mount(subnets.NewScopeService(f.db, f.clk, f.srv.Audit, ""))
	const oldCIDR, newCIDR = "10.62.1.0/24", "10.62.1.0/25"
	const moveIP, deleteIP, mac = "10.62.1.129", "10.62.1.130", "00:11:22:33:44:55"
	parent := f.seed.SeedSubnet("10.62.0.0/16", "managed", nil)
	target := f.seed.SeedSubnet(oldCIDR, "managed", nil)
	left, _ := f.seed.SeedSwitch("cidr-left", "192.0.2.10", "ios-xe", "v2c")
	right, _ := f.seed.SeedSwitch("cidr-right", "192.0.2.11", "ios-xe", "v2c")
	f.seed.SeedGateway(target, moveIP, "Vlan10", left)
	f.seed.SeedGateway(target, deleteIP, "Vlan10", left)
	otherGateway := f.seed.SeedGateway(parent, deleteIP, "Vlan20", right)
	clipped := f.seed.SeedExclusionRange(target, "10.62.1.120", "10.62.1.140", "dhcp")
	removed := f.seed.SeedExclusionRange(target, "10.62.1.150", "10.62.1.160", "other")
	kept := f.seed.SeedExclusionRange(target, "10.62.1.5", "10.62.1.10", "wireless")
	if _, err := f.db.Exec(`UPDATE exclusion_ranges SET comment=? WHERE id=?`, "保留原因說明", clipped); err != nil {
		t.Fatal(err)
	}
	owner := f.seed.SeedUser("cidr-cleanup-owner", "user", "ad", "owner@example.test", "擁有者")
	expires := f.clk.Now().AddDate(1, 0, 0)
	opts := &testutil.IPRecordSeedOpts{Registration: "registered", OwnerUserID: &owner, OwnerMail: "owner@example.test", ExpiresAt: &expires}
	movedIPID := f.seed.SeedIPRecord(moveIP, mac, target, opts)
	deletedIPID := f.seed.SeedIPRecord(deleteIP, mac, target, opts)
	movedConflict := f.seed.SeedConflict(movedIPID, moveIP, mac, []string{mac, "00:11:22:33:44:66"}, "open")
	deletedConflict := f.seed.SeedConflict(deletedIPID, deleteIP, mac, []string{mac, "00:11:22:33:44:77"}, "open")
	moveKey := dedupkey.Expiry(moveIP, expires.Format("2006-01-02"), 1)
	deleteKey := dedupkey.Expiry(deleteIP, expires.Format("2006-01-02"), 1)
	f.seed.SeedNotificationState(moveKey, "expiry_reminder", true)
	f.seed.SeedNotificationState(deleteKey, "expiry_reminder", true)

	assertCount := func(want int, query string, args ...any) {
		t.Helper()
		var got int
		if err := f.db.QueryRow(query, args...).Scan(&got); err != nil || got != want {
			t.Fatalf("%s：預期 %d 筆，得到 %d 筆，錯誤 %v", query, want, got, err)
		}
	}
	const auditCount = `SELECT COUNT(*) FROM audit_logs WHERE action IN ('subnet.update','subnet.cidr_change_delete')`
	assertBefore := func() {
		t.Helper()
		assertCount(1, `SELECT COUNT(*) FROM subnets WHERE id=? AND cidr=? AND NOT source_missing AND description=''`, target, oldCIDR)
		assertCount(1, `SELECT COUNT(*) FROM exclusion_ranges WHERE id=? AND end_ip='10.62.1.140' AND reason='dhcp' AND comment='保留原因說明'`, clipped)
		assertCount(2, `SELECT COUNT(*) FROM exclusion_ranges WHERE id IN (?,?)`, removed, kept)
		assertCount(2, `SELECT COUNT(*) FROM subnet_gateways WHERE subnet_id=?`, target)
		assertCount(1, `SELECT COUNT(*) FROM subnet_gateways WHERE id=? AND subnet_id=?`, otherGateway, parent)
		assertCount(2, `SELECT COUNT(*) FROM ip_records WHERE id IN (?,?) AND subnet_id=? AND owner_user_id=?`, movedIPID, deletedIPID, target, owner)
		assertCount(2, `SELECT COUNT(*) FROM ip_conflicts WHERE id IN (?,?)`, movedConflict, deletedConflict)
		assertCount(2, `SELECT COUNT(*) FROM notification_states WHERE dedup_key IN (?,?)`, moveKey, deleteKey)
		assertCount(0, auditCount)
	}
	path := fmt.Sprintf("/api/v1/subnets/%d", target)
	preview := f.request(http.MethodPost, path+"/cidr/preview", map[string]string{"cidr": newCIDR}, f.adminID, "admin")
	var p struct {
		Token   string `json:"preview_token"`
		Total   int    `json:"total_ip_records"`
		Owned   int    `json:"owned_ip_records"`
		Confirm bool   `json:"requires_confirm"`
	}
	if err := json.Unmarshal(preview.Body.Bytes(), &p); err != nil || preview.Code != http.StatusOK || p.Token == "" || p.Total != 1 || p.Owned != 1 || !p.Confirm {
		t.Fatalf("只應預覽仍有其他來源閘道的位址：%d %s（%v）", preview.Code, preview.Body.String(), err)
	}
	assertBefore()
	update := func(token string, wantStatus int) {
		t.Helper()
		body := map[string]string{"cidr": newCIDR, "description": "縮小網段", "preview_token": token}
		w := f.request(http.MethodPut, path, body, f.adminID, "admin")
		if w.Code != wantStatus {
			t.Fatalf("更新應回 %d，得到 %d %s", wantStatus, w.Code, w.Body.String())
		}
	}
	update("", http.StatusConflict)
	assertBefore()

	if _, err := f.db.Exec(`CREATE TRIGGER cidr_fail_summary BEFORE INSERT ON audit_logs FOR EACH ROW
		BEGIN IF NEW.action='subnet.update' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='CIDR summary failure'; END IF; END`); err != nil {
		t.Fatal(err)
	}
	update(p.Token, http.StatusInternalServerError)
	assertBefore()
	if _, err := f.db.Exec(`DROP TRIGGER cidr_fail_summary`); err != nil {
		t.Fatal(err)
	}
	update(p.Token, http.StatusOK)

	assertCount(1, `SELECT COUNT(*) FROM subnets WHERE id=? AND cidr=? AND source_missing AND description='縮小網段'`, target, newCIDR)
	assertCount(1, `SELECT COUNT(*) FROM subnets WHERE id=? AND NOT source_missing`, parent)
	assertCount(1, `SELECT COUNT(*) FROM exclusion_ranges WHERE id=? AND start_ip='10.62.1.120' AND end_ip='10.62.1.127' AND reason='dhcp' AND comment='保留原因說明'`, clipped)
	assertCount(0, `SELECT COUNT(*) FROM exclusion_ranges WHERE id=?`, removed)
	assertCount(1, `SELECT COUNT(*) FROM exclusion_ranges WHERE id=? AND start_ip='10.62.1.5' AND end_ip='10.62.1.10'`, kept)
	assertCount(0, `SELECT COUNT(*) FROM subnet_gateways WHERE subnet_id=?`, target)
	assertCount(1, `SELECT COUNT(*) FROM subnet_gateways WHERE id=? AND subnet_id=? AND ip_address=?`, otherGateway, parent, deleteIP)
	assertCount(1, `SELECT COUNT(*) FROM ip_records WHERE id=? AND subnet_id=? AND owner_user_id=? AND expires_at=?`, movedIPID, parent, owner, expires)
	assertCount(0, `SELECT COUNT(*) FROM ip_records WHERE id=?`, deletedIPID)
	assertCount(1, `SELECT COUNT(*) FROM ip_conflicts WHERE id=? AND ip_record_id=?`, movedConflict, movedIPID)
	assertCount(0, `SELECT COUNT(*) FROM ip_conflicts WHERE id=?`, deletedConflict)
	assertCount(1, `SELECT COUNT(*) FROM notification_states WHERE dedup_key=?`, moveKey)
	assertCount(0, `SELECT COUNT(*) FROM notification_states WHERE dedup_key=?`, deleteKey)
	assertCount(2, auditCount)
	assertCount(1, `SELECT COUNT(*) FROM audit_logs WHERE action='subnet.update'
		AND JSON_EXTRACT(details_json,'$.clipped_exclusions')=1 AND JSON_EXTRACT(details_json,'$.removed_exclusions')=1
		AND JSON_EXTRACT(details_json,'$.removed_gateways')=2 AND JSON_EXTRACT(details_json,'$.moved_count')=1`)
	assertCount(1, `SELECT COUNT(*) FROM audit_logs WHERE action='subnet.cidr_change_delete'
		AND JSON_EXTRACT(details_json,'$.owned_deleted_count')=1
		AND JSON_UNQUOTE(JSON_EXTRACT(details_json,'$.owned_deleted_details[0].ip_address'))=?`, deleteIP)
}
