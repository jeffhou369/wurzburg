package test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jeffhou369/wurzburg/backend/internal/subnets"
	"github.com/jeffhou369/wurzburg/backend/internal/testutil"
	"github.com/jeffhou369/wurzburg/backend/migrations"
)

func TestScopeRemediation(t *testing.T) {
	f := newReviewFixture(t)
	f.srv.Mount(subnets.NewScopeService(f.db, f.clk, f.srv.Audit, ""))
	owner := f.seed.SeedUser("scope-owner", "user", "ad", "owner@example.test", "擁有者")
	owned := &testutil.IPRecordSeedOpts{Registration: "registered", OwnerUserID: &owner, OwnerMail: "owner@example.test"}
	call := func(method, path string, body any, status int) []byte {
		t.Helper()
		w := f.request(method, path, body, f.adminID, "admin")
		if w.Code != status {
			t.Fatalf("%s %s 期待 %d，得到 %d %s", method, path, status, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	preview := func(path string, body any, total, nOwned int) string {
		t.Helper()
		var p struct {
			Token   string `json:"preview_token"`
			Total   int    `json:"total_ip_records"`
			Owned   int    `json:"owned_ip_records"`
			Confirm bool   `json:"requires_confirm"`
		}
		if err := json.Unmarshal(call(http.MethodPost, path, body, 200), &p); err != nil {
			t.Fatal(err)
		}
		if p.Total != total || p.Owned != nOwned || p.Confirm != (total > 0) || (p.Token != "") != (total > 0) {
			t.Fatalf("預覽內容不符 %s: %+v", path, p)
		}
		return p.Token
	}
	create := func(cidr string) (int64, string) {
		t.Helper()
		var result struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(call("POST", "/api/v1/subnets", map[string]string{"cidr": cidr}, 201), &result); err != nil {
			t.Fatal(err)
		}
		return result.ID, fmt.Sprintf("/api/v1/subnets/%d", result.ID)
	}
	assertOwner := func(record, sub int64) {
		t.Helper()
		var assigned, ownerID int64
		if err := f.db.QueryRow("SELECT subnet_id,owner_user_id FROM ip_records WHERE id=?", record).Scan(&assigned, &ownerID); err != nil || assigned != sub || ownerID != owner {
			t.Fatalf("IP %d 歸屬 %d 擁有者 %d；預期 %d、%d，錯誤 %v", record, assigned, ownerID, sub, owner, err)
		}
	}
	parent, parentURL := create("10.61.0.0/16")
	record := f.seed.SeedIPRecord("10.61.2.99", "00:11:22:33:44:99", parent, owned)
	child, childURL := create("10.61.2.0/24")
	assertOwner(record, child)

	// 重建升級前的舊資料，確認修復遷移只調整歸屬，重複執行也保留登記。
	if _, err := f.db.Exec("UPDATE ip_records SET subnet_id=? WHERE id=?", parent, record); err != nil {
		t.Fatal(err)
	}
	migration, err := migrations.FS.ReadFile("20261201000300_repair_subnet_ownership.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(migration), "-- +goose Down")
	if _, err := f.db.Exec(up); err != nil {
		t.Fatalf("升級前既有 IP 資料修復失敗: %v", err)
	}
	assertOwner(record, child)
	// 即使尚未修復舊歸屬，取消較大的網段也要在交易內重新歸屬，不可誤刪登記。
	if _, err := f.db.Exec("UPDATE ip_records SET subnet_id=? WHERE id=?", parent, record); err != nil {
		t.Fatal(err)
	}
	state := map[string]string{"state": "unmanaged", "exclude_reason": "other"}
	preview(parentURL+"/state/preview", state, 0, 0)
	call("PUT", parentURL+"/state", state, 200)
	assertOwner(record, child)

	// 刪除子網段後，父網段不納管，因此必須預覽、確認及保留逐筆稽核。
	token := preview(childURL+"/delete/preview", nil, 1, 1)
	if w := f.request("DELETE", childURL, map[string]string{"preview_token": token}, owner, "user"); w.Code != 403 {
		t.Fatalf("一般使用者刪除網段得到 %d", w.Code)
	}
	call("DELETE", childURL, nil, 409)
	if _, err := f.db.Exec("UPDATE ip_records SET owner_mail=? WHERE id=?", "new@example.test", record); err != nil {
		t.Fatal(err)
	}
	call("DELETE", childURL, map[string]string{"preview_token": token}, 409)
	token = preview(childURL+"/delete/preview", nil, 1, 1)
	call("DELETE", childURL, map[string]string{"preview_token": token}, 204)
	var details string
	if err := f.db.QueryRow("SELECT details_json FROM audit_logs WHERE action='subnet.manual_delete_records'").Scan(&details); err != nil || !strings.Contains(details, "new@example.test") {
		t.Fatalf("刪除缺少登記明細 %q %v", details, err)
	}

	call("PUT", parentURL+"/state", map[string]string{"state": "managed"}, 200)
	child, childURL = create("10.61.3.0/24")
	other := f.seed.SeedIPRecord("10.61.3.10", "00:11:22:33:44:10", child, owned)
	preview(childURL+"/delete/preview", nil, 0, 0)
	call("DELETE", childURL, nil, 204)
	assertOwner(other, parent)

	eid := f.seed.SeedExclusionRange(parent, "10.61.3.1", "10.61.3.2", "dhcp")
	edit := fmt.Sprintf("%s/exclusions/%d", parentURL, eid)
	input := map[string]string{"start_ip": "10.61.3.1", "end_ip": "10.61.3.10", "reason": "wireless", "comment": "變更測試"}
	if w := f.request("POST", edit+"/preview", input, owner, "user"); w.Code != 403 {
		t.Fatalf("一般使用者預覽排除得到 %d", w.Code)
	}
	call("PUT", edit, input, 409)
	input["preview_token"] = preview(edit+"/preview", input, 1, 1)
	call("PUT", edit, input, 200)
	if err := f.db.QueryRow("SELECT details_json FROM audit_logs WHERE action='exclusion.update_delete'").Scan(&details); err != nil || !strings.Contains(details, "10.61.3.10") {
		t.Fatalf("修改排除範圍缺少稽核 %q %v", details, err)
	}
	var n int
	if err := f.db.QueryRow("SELECT COUNT(*) FROM ip_records WHERE id=?", other).Scan(&n); err != nil || n != 0 {
		t.Fatalf("確認後未刪除排除範圍內紀錄 %d %v", n, err)
	}
	call("PUT", edit, map[string]string{"start_ip": "192.0.2.1", "end_ip": "192.0.2.2", "reason": "other"}, 422)
	discovered := f.seed.SeedSubnet("10.62.0.0/24", "managed", nil)
	call("POST", fmt.Sprintf("/api/v1/subnets/%d/delete/preview", discovered), nil, 422)
	call("DELETE", fmt.Sprintf("/api/v1/subnets/%d", discovered), nil, 422)
}
