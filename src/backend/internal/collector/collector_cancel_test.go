package collector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
)

func loopbackSNMP(t *testing.T) (*net.UDPConn, interfaces.VRFReadInput) {
	t.Helper()
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := listener.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return listener, interfaces.VRFReadInput{
		MgmtIP: "127.0.0.1", SNMPPort: listener.LocalAddr().(*net.UDPAddr).Port,
		SNMPVersion: "v2c", SNMPCommunity: "loopback-test-only", TimeoutMs: 30_000,
	}
}

func TestSNMPReadCancellationWhileWaitingForResponse(t *testing.T) {
	for _, capture := range []bool{false, true} {
		name := "collect"
		if capture {
			name = "capture"
		}
		t.Run(name, func(t *testing.T) {
			listener, input := loopbackSNMP(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			col := NewSNMPCollector(nil)
			done := make(chan error, 1)
			go func() {
				if capture {
					done <- col.CaptureWalk(ctx, input, io.Discard)
					return
				}
				_, err := col.Collect(ctx, input)
				done <- err
			}()

			// 確認已送出請求，對端刻意不回覆，讓用戶端停在 UDP 待讀。
			if _, _, err := listener.ReadFromUDP(make([]byte, 2048)); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				t.Fatalf("收到回覆或取消前不應退出：%v", err)
			case <-time.After(30 * time.Millisecond):
			}
			cancel()
			select {
			case err := <-done:
				var collectErr *interfaces.CollectError
				if !errors.Is(err, context.Canceled) || errors.As(err, &collectErr) {
					t.Fatalf("應回傳取消而非設備讀取失敗：%v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("取消後 UDP 待讀未在一秒內退出")
			}
		})
	}
}

func TestSNMPCollectReceivesNormalResponses(t *testing.T) {
	listener, input := loopbackSNMP(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() {
		err := serveNormalLoopbackSNMP(listener, input.SNMPCommunity)
		if err != nil {
			cancel()
		}
		served <- err
	}()

	out, err := NewSNMPCollector(nil).Collect(ctx, input)
	_ = listener.Close() // 採集結束才停止回應，不依賴請求數。
	if serveErr := <-served; serveErr != nil {
		t.Fatal(serveErr)
	}
	if err != nil || out == nil || len(out.InterfaceAddresses) != 1 || out.InterfaceAddresses[0].IfName != "Vlan10" {
		t.Fatalf("正常回覆應產出介面位址，實際：%+v，錯誤：%v", out, err)
	}
}

func serveNormalLoopbackSNMP(listener *net.UDPConn, community string) error {
	const arpRoot = ".1.3.6.1.2.1.4.22.1"
	decoder := &gosnmp.GoSNMP{}
	buf := make([]byte, 2048)
	for {
		n, addr, err := listener.ReadFromUDP(buf)
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("讀取測試請求：%w", err)
		}
		request, err := decoder.SnmpDecodePacket(buf[:n])
		if err != nil {
			return fmt.Errorf("解析測試請求：%w", err)
		}
		if !addr.IP.IsLoopback() || request.Version != gosnmp.Version2c || request.Community != community || len(request.Variables) != 1 {
			return errors.New("收到不符合測試情境的 SNMP 請求")
		}

		oid := request.Variables[0].Name
		var vars []gosnmp.SnmpPDU
		switch request.PDUType {
		case gosnmp.GetBulkRequest:
			switch oid {
			case ".1.3.6.1.2.1.31.1.1.1.1":
				vars = append(vars, gosnmp.SnmpPDU{Name: oid + ".10", Type: gosnmp.OctetString, Value: "Vlan10"})
			case ".1.3.6.1.2.1.4.20.1.2":
				vars = append(vars, gosnmp.SnmpPDU{Name: oid + ".192.0.2.1", Type: gosnmp.Integer, Value: 10})
			case ".1.3.6.1.2.1.4.20.1.3":
				vars = append(vars, gosnmp.SnmpPDU{Name: oid + ".192.0.2.1", Type: gosnmp.IPAddress, Value: "255.255.255.0"})
			case arpRoot:
			default:
				return fmt.Errorf("未預期的 BulkWalk OID：%s", oid)
			}
			// 超出子樹的 OID 代表 walk 結束；空 ARP 表不妨礙回傳介面位址。
			vars = append(vars, gosnmp.SnmpPDU{Name: ".1.3.6.1.6.3.1.1", Type: gosnmp.Integer, Value: 0})
		case gosnmp.GetRequest:
			if oid != arpRoot {
				return fmt.Errorf("未預期的 GET OID：%s", oid)
			}
			// 空子樹時 BulkWalk 可能用 GET 確認根 OID 沒有純量值。
			vars = []gosnmp.SnmpPDU{{Name: oid, Type: gosnmp.NoSuchObject}}
		default:
			return fmt.Errorf("未預期的 SNMP 請求種類：%v", request.PDUType)
		}

		packet := &gosnmp.SnmpPacket{
			Version: gosnmp.Version2c, Community: community, PDUType: gosnmp.GetResponse,
			RequestID: request.RequestID, Variables: vars,
		}
		response, err := packet.MarshalMsg()
		if err != nil {
			return fmt.Errorf("編碼測試回覆：%w", err)
		}
		if _, err := listener.WriteToUDP(response, addr); err != nil {
			return fmt.Errorf("送出測試回覆：%w", err)
		}
	}
}
