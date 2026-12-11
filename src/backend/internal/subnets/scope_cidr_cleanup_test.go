package subnets

import (
	"database/sql"
	"errors"
	"net/netip"
	"slices"
	"testing"
)

func TestCIDRCleanupIPv4Bounds(t *testing.T) {
	for _, tc := range []struct {
		cidr, first, last string
	}{
		{"192.0.2.17/0", "0.0.0.0", "255.255.255.255"},
		{"10.0.0.79/26", "10.0.0.64", "10.0.0.127"},
		{"192.0.2.11/31", "192.0.2.10", "192.0.2.11"},
		{"0.0.0.0/32", "0.0.0.0", "0.0.0.0"},
		{"255.255.255.255/32", "255.255.255.255", "255.255.255.255"},
	} {
		t.Run(tc.cidr, func(t *testing.T) {
			p := newCIDRCleanup(1, netip.MustParsePrefix(tc.cidr))
			if p.first.String() != tc.first || p.last.String() != tc.last {
				t.Fatalf("CIDR 起訖應為 %s–%s，得到 %s–%s", tc.first, tc.last, p.first, p.last)
			}
		})
	}
}

func TestCIDRCleanupProjectsExclusionIntersection(t *testing.T) {
	const target, other = 1, 2
	after, err := newScopeSnapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	p := newCIDRCleanup(target, netip.MustParsePrefix("10.0.0.64/26"))
	perSubnet := func(id, subnetID int64, start, end, reason string) exclusionRow {
		return exclusionRow{id: id, subnetID: subnetID, start: netip.MustParseAddr(start), end: netip.MustParseAddr(end), reason: reason}
	}
	for _, row := range []exclusionRow{
		// 完全在內（含兩端）、只交於下界、只交於上界、以及兩端都在外但涵蓋整個網段。
		perSubnet(1, target, "10.0.0.64", "10.0.0.127", "dhcp"),
		perSubnet(2, target, "10.0.0.9", "10.0.0.64", "wireless"),
		perSubnet(3, target, "10.0.0.127", "10.0.0.200", "other"),
		perSubnet(4, target, "10.0.0.9", "10.0.0.200", "dhcp"),
		// 完全在下界外、在上界外，以及不受影響的其他網段。
		perSubnet(5, target, "10.0.0.2", "10.0.0.9", "other"),
		perSubnet(6, target, "10.0.0.128", "10.0.0.129", "wireless"),
		perSubnet(7, other, "10.0.0.9", "10.0.0.200", "other"),
	} {
		p.projectExclusion(after, row)
	}
	wantClipped := []exclusionRow{
		perSubnet(2, target, "10.0.0.64", "10.0.0.64", "wireless"),
		perSubnet(3, target, "10.0.0.127", "10.0.0.127", "other"),
		perSubnet(4, target, "10.0.0.64", "10.0.0.127", "dhcp"),
	}
	if !slices.Equal(p.clippedExclusions, wantClipped) || !slices.Equal(p.removedExclusions, []int64{5, 6}) {
		t.Fatalf("剪裁或移除計畫錯誤：剪裁 %+v，移除 %v", p.clippedExclusions, p.removedExclusions)
	}
	if len(after.exclusions[target]) != 4 || len(after.exclusions[other]) != 1 {
		t.Fatalf("最終排除範圍筆數錯誤：%+v", after.exclusions)
	}
}

func TestCIDRCleanupProjectedScopeUsesSurvivingGatewaySources(t *testing.T) {
	const target, parent = 1, 2
	const oldCIDR, newCIDR, parentCIDR = "10.0.1.0/24", "10.0.1.0/25", "10.0.0.0/16"
	getSnapshot := func(cidr string) *Snapshot {
		t.Helper()
		snap, err := newScopeSnapshot([]scopeRow{{id: target, cidr: cidr, state: StateManaged}, {id: parent, cidr: parentCIDR, state: StateManaged}})
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	for _, reverse := range []bool{false, true} {
		before, after := getSnapshot(oldCIDR), getSnapshot(newCIDR)
		p := newCIDRCleanup(target, netip.MustParsePrefix(newCIDR))
		gateways := []gatewayRow{
			{id: 10, subnetID: target, ip: netip.MustParseAddr("10.0.1.129")},
			{id: 11, subnetID: target, ip: netip.MustParseAddr("10.0.1.129")},
			{id: 12, subnetID: target, ip: netip.MustParseAddr("10.0.1.130")},
			{id: 13, subnetID: parent, ip: netip.MustParseAddr("10.0.1.130")},
			{id: 14, subnetID: target, ip: netip.MustParseAddr("10.0.1.0")},
			{id: 15, subnetID: target, ip: netip.MustParseAddr("10.0.1.127")},
		}
		if reverse {
			slices.Reverse(gateways)
		}
		for _, row := range gateways {
			before.addGateway(row)
			p.projectGateway(after, row)
		}
		slices.Sort(p.removedGateways)
		if !p.hasRetainedGateway || !slices.Equal(p.removedGateways, []int64{10, 11, 12}) {
			t.Fatalf("閘道清理必須依來源列，只能刪目標網段越界的列：%+v", p)
		}

		ex := exclusionRow{id: 20, subnetID: target, start: netip.MustParseAddr("10.0.1.120"), end: netip.MustParseAddr("10.0.1.140"), reason: "dhcp"}
		before.addExclusion(ex)
		p.projectExclusion(after, ex)
		owner := sql.NullInt64{Int64: 99, Valid: true}
		impact, err := compareScopeCandidates(target, before, after, []affectedRecord{
			// 目標網段是唯一的閘道來源，移除後改歸屬。
			{id: 1, subnetID: target, ip: "10.0.1.129", ownerID: owner},
			// 父網段仍有人回報同位址閘道，不可改歸屬。
			{id: 2, subnetID: target, ip: "10.0.1.130", ownerID: owner},
			// 位址仍落在剪裁後的排除範圍。
			{id: 3, subnetID: target, ip: "10.0.1.125"},
			// 越界的排除端點不會排除父網段位址。
			{id: 4, subnetID: target, ip: "10.0.1.140", ownerID: owner},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(impact.deleted) != 2 || impact.deleted[0].id != 2 || impact.deleted[1].id != 3 || countOwned(impact.deleted) != 1 ||
			len(impact.moved) != 1 || !slices.Equal(impact.moved[parent], []int64{1, 4}) {
			t.Fatalf("最終管理範圍、刪除計數或歸屬錯誤（反序=%t）：%+v", reverse, impact)
		}
	}
}

func TestCIDRCleanupExpansionKeepsValidAttachmentsAndRecords(t *testing.T) {
	const target, parent = 1, 2
	rows := []scopeRow{
		{id: target, cidr: "10.0.1.64/26", state: StateManaged},
		{id: parent, cidr: "10.0.0.0/16", state: StateManaged},
	}
	before, err := newScopeSnapshot(rows)
	if err != nil {
		t.Fatal(err)
	}
	rows[0].cidr = "10.0.1.0/24"
	after, err := newScopeSnapshot(rows)
	if err != nil {
		t.Fatal(err)
	}
	p := newCIDRCleanup(target, netip.MustParsePrefix(rows[0].cidr))
	g := gatewayRow{id: 1, subnetID: target, ip: netip.MustParseAddr("10.0.1.127")}
	e := exclusionRow{id: 2, subnetID: target, start: netip.MustParseAddr("10.0.1.100"), end: netip.MustParseAddr("10.0.1.110"), reason: "dhcp"}
	before.addGateway(g)
	before.addExclusion(e)
	p.projectGateway(after, g)
	p.projectExclusion(after, e)
	if !p.hasRetainedGateway || len(p.removedGateways)+len(p.clippedExclusions)+len(p.removedExclusions) != 0 {
		t.Fatalf("擴大網段時既有有效的附屬資料不可變動：%+v", p)
	}
	impact, err := compareScopeCandidates(target, before, after, []affectedRecord{
		{id: 1, subnetID: target, ip: "10.0.1.65"},
		{id: 2, subnetID: parent, ip: "10.0.1.200"},
	})
	if err != nil || len(impact.deleted) != 0 || !slices.Equal(impact.moved[target], []int64{2}) {
		t.Fatalf("擴大納管網段應保留舊紀錄並重新歸屬父網段紀錄：%+v，%v", impact, err)
	}
}

func TestCIDRPlanSkipsEquivalentPrefixAndRejectsDuplicate(t *testing.T) {
	row := scopeRow{id: 1, cidr: "10.0.1.0/24", state: StateManaged}
	target, err := parseTargetCIDR(" 10.0.1.65/24 ")
	if err != nil {
		t.Fatal(err)
	}
	for _, lock := range []bool{false, true} {
		// 這兩種情況在讀取或鎖定附屬資料前就能判斷，不需要交易替身。
		impact, p, err := planCIDRChange(t.Context(), nil, []scopeRow{row}, row, target, lock)
		if err != nil || p != nil || len(impact.deleted) != 0 || impact.moveCount() != 0 {
			t.Fatalf("同一個正規化 CIDR 不應觸發清理或重新歸屬：%+v，%+v，%v", impact, p, err)
		}
		duplicate := scopeRow{id: 2, cidr: "10.0.1.0/25", state: StateManaged}
		_, _, err = planCIDRChange(t.Context(), nil, []scopeRow{row, duplicate}, row, netip.MustParsePrefix(duplicate.cidr), lock)
		var se *scopeError
		if !errors.As(err, &se) || se.code != "duplicate_cidr" {
			t.Fatalf("相同 CIDR 應拒絕而不是合併：%v", err)
		}
	}
}
