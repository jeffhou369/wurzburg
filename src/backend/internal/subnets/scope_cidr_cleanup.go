package subnets

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/sqlutil"
)

// cidrCleanup 記錄最終範圍與要更動的附屬資料列。計畫只在記憶體建立，通過 IP 刪除確認後才寫入。
type cidrCleanup struct {
	subnetID           int64
	first, last        netip.Addr
	clippedExclusions  []exclusionRow
	removedExclusions  []int64
	removedGateways    []int64
	hasRetainedGateway bool
}

func newCIDRCleanup(subnetID int64, target netip.Prefix) *cidrCleanup {
	first := target.Masked().Addr()
	last := first.As4()
	binary.BigEndian.PutUint32(last[:], binary.BigEndian.Uint32(last[:])|(^uint32(0)>>target.Bits()))
	return &cidrCleanup{subnetID: subnetID, first: first, last: netip.AddrFrom4(last)}
}

func (p *cidrCleanup) projectGateway(after *Snapshot, row gatewayRow) {
	if row.subnetID == p.subnetID {
		if row.ip.Compare(p.first) < 0 || row.ip.Compare(p.last) > 0 {
			p.removedGateways = append(p.removedGateways, row.id)
			return
		}
		p.hasRetainedGateway = true
	}
	// 先按來源列過濾，再以位址合併，避免誤移除其他網段的同位址閘道。
	after.addGateway(row)
}

func (p *cidrCleanup) projectExclusion(after *Snapshot, row exclusionRow) {
	if row.subnetID == p.subnetID {
		if row.end.Compare(p.first) < 0 || row.start.Compare(p.last) > 0 {
			p.removedExclusions = append(p.removedExclusions, row.id)
			return
		}
		clipped := row
		if clipped.start.Compare(p.first) < 0 {
			clipped.start = p.first
		}
		if clipped.end.Compare(p.last) > 0 {
			clipped.end = p.last
		}
		if clipped != row {
			p.clippedExclusions = append(p.clippedExclusions, clipped)
			row = clipped
		}
	}
	after.addExclusion(row)
}

// planCIDRChange 讓預覽與確認從同一批附屬資料列建立變更前後的快照。
// 確認使用 runScopeTx 已鎖定的網段列，再鎖附屬資料與 IP 候選列；預覽只做一致性讀取。
func planCIDRChange(ctx context.Context, tx *sql.Tx, scope []scopeRow, row scopeRow, target netip.Prefix, lock bool) (scopeImpact, *cidrCleanup, error) {
	var impact scopeImpact
	current, err := parseTargetCIDR(row.cidr)
	if err != nil {
		return impact, nil, fmt.Errorf("網段 %d 的 CIDR 無法解析: %w", row.id, err)
	}
	canonical := target.String()
	next := slices.Clone(scope)
	for i, v := range scope {
		if v.id == row.id {
			next[i].cidr = canonical
		} else if v.cidr == canonical {
			return impact, nil, newScopeError(http.StatusUnprocessableEntity, "duplicate_cidr", "CIDR 更新失敗或與現有網段衝突")
		}
	}
	if current == target {
		return impact, nil, nil
	}

	before, err := newScopeSnapshot(scope)
	if err != nil {
		return impact, nil, err
	}
	after, err := newScopeSnapshot(next)
	if err != nil {
		return impact, nil, err
	}
	cleanup := newCIDRCleanup(row.id, target)
	suffix := ""
	if lock {
		suffix = shareModeLockSuffix
	}
	if err := readGatewayRows(ctx, tx, gatewaysSQL+" ORDER BY id"+suffix, func(g gatewayRow) {
		before.addGateway(g)
		cleanup.projectGateway(after, g)
	}); err != nil {
		return impact, nil, fmt.Errorf("載入閘道位址失敗: %w", err)
	}
	if err := readExclusionRows(ctx, tx, exclusionsSQL+suffix, func(e exclusionRow) {
		before.addExclusion(e)
		cleanup.projectExclusion(after, e)
	}); err != nil {
		return impact, nil, fmt.Errorf("載入排除範圍失敗: %w", err)
	}
	impact, err = loadScopeImpact(ctx, tx, row.id, lock, before, after, current.String(), canonical)
	if err != nil {
		return impact, nil, err
	}
	return impact, cleanup, nil
}

func (p *cidrCleanup) apply(ctx context.Context, tx *sql.Tx, now time.Time) error {
	for _, row := range p.clippedExclusions {
		// 只更新端點及時間，保留原 ID、原因與說明。
		if err := execExpectedScopeRows(ctx, tx, 1, `UPDATE exclusion_ranges SET start_ip=?,end_ip=?,updated_at=? WHERE subnet_id=? AND id=?`,
			row.start.String(), row.end.String(), now, p.subnetID, row.id); err != nil {
			return fmt.Errorf("剪裁排除範圍失敗: %w", err)
		}
	}
	if err := p.deleteRows(ctx, tx, `DELETE FROM exclusion_ranges WHERE subnet_id=? AND id IN (`, p.removedExclusions); err != nil {
		return fmt.Errorf("移除越界排除範圍失敗: %w", err)
	}
	if err := p.deleteRows(ctx, tx, `DELETE FROM subnet_gateways WHERE subnet_id=? AND id IN (`, p.removedGateways); err != nil {
		return fmt.Errorf("移除越界閘道位址失敗: %w", err)
	}
	return nil
}

func (p *cidrCleanup) deleteRows(ctx context.Context, tx *sql.Tx, query string, ids []int64) error {
	for _, chunk := range sqlutil.Chunk(ids, scopeDeleteChunk) {
		args := append([]any{p.subnetID}, sqlutil.Args(chunk)...)
		if err := execExpectedScopeRows(ctx, tx, len(chunk), query+sqlutil.Placeholders(len(chunk))+")", args...); err != nil {
			return err
		}
	}
	return nil
}
