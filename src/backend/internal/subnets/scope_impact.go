package subnets

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"

	"github.com/jeffhou369/wurzburg/backend/internal/sqlutil"
)

// scopeImpact 是變更後的管理範圍與實際紀錄之差。重新歸屬保留登記、衝突、歷程與通知狀態。
type scopeImpact struct {
	deleted []affectedRecord
	moved   map[int64][]int64
}

func (p scopeImpact) moveCount() int {
	total := 0
	for _, ids := range p.moved {
		total += len(ids)
	}
	return total
}

func subnetImpact(ctx context.Context, tx *sql.Tx, current scopeRow, target *scopeRow, lock bool) (scopeImpact, error) {
	var result scopeImpact
	rows, err := queryScopeRows(ctx, tx, plainScopeRowsSQL)
	if err != nil {
		return result, err
	}
	before, err := loadSnapshot(ctx, tx, rows, lock)
	if err != nil {
		return result, err
	}
	next := make([]scopeRow, 0, len(rows))
	for _, v := range rows {
		if v.id != current.id {
			next = append(next, v)
		} else if target != nil {
			next = append(next, *target)
		}
	}
	after, err := loadSnapshot(ctx, tx, next, lock)
	if err != nil {
		return result, err
	}
	if target == nil {
		// 網段刪除後，其閘道會連動移除。其他來源的同位址閘道仍須排除。
		clear(after.gateways)
		gwQuery := gatewaysSQL + " WHERE subnet_id <> ?"
		if lock {
			gwQuery += shareModeLockSuffix
		}
		if err := loadGateways(ctx, tx, gwQuery, after, current.id); err != nil {
			return result, err
		}
	}
	cidrs := []string{current.cidr}
	if target != nil && target.cidr != current.cidr {
		cidrs = append(cidrs, target.cidr)
	}
	return loadScopeImpact(ctx, tx, current.id, lock, before, after, cidrs...)
}

func loadScopeImpact(ctx context.Context, tx *sql.Tx, subnetID int64, lock bool, before, after *Snapshot, cidrs ...string) (scopeImpact, error) {
	candidates, err := loadCandidates(ctx, tx, subnetID, lock, cidrs...)
	if err != nil {
		return scopeImpact{}, err
	}
	impact, err := compareScopeCandidates(subnetID, before, after, candidates)
	if err != nil {
		return scopeImpact{}, err
	}
	return impact, fillOwnerUsernames(ctx, tx, impact.deleted)
}

func compareScopeCandidates(subnetID int64, before, after *Snapshot, candidates []affectedRecord) (scopeImpact, error) {
	result := scopeImpact{moved: make(map[int64][]int64)}
	for _, rec := range candidates {
		previous, err := before.ResolveIP(rec.ip)
		if err != nil {
			return result, err
		}
		following, err := after.ResolveIP(rec.ip)
		if err != nil {
			return result, err
		}
		if rec.subnetID != subnetID && previous.SubnetID != subnetID && following.SubnetID != subnetID {
			continue
		}
		if !following.ShouldHaveRecord {
			result.deleted = append(result.deleted, rec)
		} else if rec.subnetID != following.SubnetID {
			result.moved[following.SubnetID] = append(result.moved[following.SubnetID], rec.id)
		}
	}
	return result, nil
}

func (s *ScopeService) moveRecords(ctx context.Context, tx *sql.Tx, moves map[int64][]int64) error {
	for subnetID, ids := range moves {
		for _, chunk := range sqlutil.Chunk(ids, scopeDeleteChunk) {
			args := []any{subnetID, s.clock.Now()}
			args = append(args, sqlutil.Args(chunk)...)
			if err := execExpectedScopeRows(ctx, tx, len(chunk), `UPDATE ip_records SET subnet_id=?,updated_at=? WHERE id IN (`+sqlutil.Placeholders(len(chunk))+`)`, args...); err != nil {
				return fmt.Errorf("重新歸屬 IP 紀錄失敗: %w", err)
			}
		}
	}
	return nil
}

func (s *ScopeService) applyImpact(tx *sql.Tx, r *http.Request, id int64, impact scopeImpact, op, token, action, kind, summary string) error {
	if !s.previewTokenMatches(op, impact.deleted, token) {
		return newScopeError(http.StatusConflict, "preview_mismatch", "刪除清單已異動或尚未確認，請重新預覽")
	}
	if err := s.deleteWithAudit(r.Context(), tx, r, id, impact.deleted, action, kind, summary); err != nil {
		return err
	}
	return s.moveRecords(r.Context(), tx, impact.moved)
}

func clearKnownPrefixes(ctx context.Context, tx *sql.Tx, network *net.IPNet) error {
	first := network.IP.To4()
	last := make(net.IP, len(first))
	for i := range first {
		last[i] = first[i] | ^network.Mask[i]
	}
	return clearKnownPrefixRange(ctx, tx, first.String(), last.String())
}

func clearKnownPrefixRange(ctx context.Context, tx *sql.Tx, first, last string) error {
	_, err := execScopeRows(ctx, tx, `DELETE FROM undetermined_prefixes WHERE INET_ATON(ip_address) BETWEEN INET_ATON(?) AND INET_ATON(?)`, first, last)
	return err
}

func execScopeRows(ctx context.Context, tx *sql.Tx, query string, args ...any) (int64, error) {
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("讀取受影響筆數失敗: %w", err)
	}
	return n, nil
}

func execExpectedScopeRows(ctx context.Context, tx *sql.Tx, want int, query string, args ...any) error {
	n, err := execScopeRows(ctx, tx, query, args...)
	if err != nil {
		return err
	}
	if n != int64(want) {
		return fmt.Errorf("預期影響 %d 筆，實際 %d 筆", want, n)
	}
	return nil
}
