package subnets

import (
	"context"

	"errors"
	"fmt"
	"net"

	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/pipeline"
)

// ApplyInterfaceAddresses 實作 pipeline.SubnetScopeProcessor，從採集到的介面位址表發現網段與閘道位址。
func (s *ScopeService) ApplyInterfaceAddresses(ctx context.Context, outputs []*interfaces.PollOutput) error {
	if s.db == nil || len(outputs) == 0 {
		return nil
	}

	for _, out := range outputs {
		if out != nil {
			if err := s.replaceSourceAddresses(ctx, out); err != nil {
				return err
			}
		}
	}
	return nil
}

// replaceSourceAddresses 只替換成功讀取的來源，空清單亦代表可靠的觀測結果。
func (s *ScopeService) replaceSourceAddresses(ctx context.Context, out *interfaces.PollOutput) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ok, err := pipeline.LockPollSource(ctx, tx, out.SwitchID, out.VRFConfigID, out.ConfigRevision)
	if err != nil || !ok {
		return err
	}
	if err := NewResolver(s.db).LockScope(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM subnet_gateways WHERE vrf_config_id=?`, out.VRFConfigID); err != nil {
		return err
	}
	now := s.clock.Now()
	for _, addr := range out.InterfaceAddresses {
		cidr, err := toNetworkCIDR(addr.IPAddress, addr.NetMask)
		if err != nil {
			continue
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO subnets(cidr,state,is_discovered,source_missing,created_at,updated_at)
    VALUES (?,'pending',TRUE,FALSE,?,?) ON DUPLICATE KEY UPDATE id=LAST_INSERT_ID(id), source_missing=FALSE`, cidr, now, now)
		if err != nil {
			return fmt.Errorf("更新發現網段 %s 失敗: %w", cidr, err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO subnet_gateways(subnet_id,ip_address,if_index,if_name,switch_id,vrf_name,vrf_config_id,created_at)
  VALUES (?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE if_name=VALUES(if_name),if_index=VALUES(if_index)`, id, addr.IPAddress, addr.IfIndex, addr.IfName, out.SwitchID, out.VRFName, out.VRFConfigID, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM undetermined_prefixes WHERE (INET_ATON(ip_address) & INET_ATON(?))=(INET_ATON(?) & INET_ATON(?))`, addr.NetMask, addr.IPAddress, addr.NetMask); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE subnets s SET source_missing=NOT EXISTS(SELECT 1 FROM subnet_gateways g WHERE g.subnet_id=s.id) WHERE s.is_discovered=TRUE`); err != nil {
		return err
	}
	return tx.Commit()
}

func toNetworkCIDR(ipStr, maskStr string) (string, error) {
	ip := net.ParseIP(ipStr).To4()
	if ip == nil {
		return "", errors.New("invalid IPv4")
	}
	maskIP := net.ParseIP(maskStr).To4()
	if maskIP == nil {
		return "", errors.New("invalid NetMask")
	}
	mask := net.IPv4Mask(maskIP[0], maskIP[1], maskIP[2], maskIP[3])
	ones, bits := mask.Size()
	if bits != 32 || (ones == 0 && maskStr != "0.0.0.0") {
		return "", errors.New("non-contiguous mask")
	}
	if ones == 32 {
		return "", errors.New("ignore /32 host loopback")
	}
	ipNet := &net.IPNet{IP: ip.Mask(mask), Mask: mask}
	return ipNet.String(), nil
}

// ---------------------------------------------------------------------------
// 錯誤表達
// ---------------------------------------------------------------------------
