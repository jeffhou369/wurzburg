package authsource

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	ber "github.com/go-asn1-ber/asn1-ber"
	"github.com/go-ldap/ldap/v3"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/tlsutil"
)

const hardeningTestBaseDN = "dc=campus,dc=test"

func TestADCampusCAAndErrorClassification(t *testing.T) {
	cert, ca := newHardeningTestCA(t)
	path := filepath.Join(t.TempDir(), "test-ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tlsutil.EnvExtraCAFile, path)

	for _, tc := range []struct {
		name       string
		startTLS   bool
		bindCode   uint16
		searchCode uint16
		userCode   uint16
		omitEntry  bool
		want       error
	}{
		{name: "LDAPS 信任園區 CA"},
		{name: "StartTLS 信任園區 CA", startTLS: true},
		{name: "服務帳號密碼錯誤是來源故障", bindCode: ldap.LDAPResultInvalidCredentials, want: interfaces.ErrAuthUnavailable},
		{name: "搜尋基底不存在是來源故障", searchCode: ldap.LDAPResultNoSuchObject, want: interfaces.ErrAuthUnavailable},
		{name: "找不到帳號是帳密錯誤", omitEntry: true, want: interfaces.ErrInvalidCredentials},
		{name: "使用者繫結的帳密錯誤", userCode: ldap.LDAPResultInvalidCredentials, want: interfaces.ErrInvalidCredentials},
		{name: "使用者繫結的服務端故障", userCode: ldap.LDAPResultUnavailable, want: interfaces.ErrAuthUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, finished := startHardeningTestLDAP(t, func(raw net.Conn) error {
				return serveHardeningTestLDAP(raw, cert, hardeningLDAPScript{
					startTLS: tc.startTLS, bindCode: tc.bindCode, searchCode: tc.searchCode,
					userCode: tc.userCode, omitEntry: tc.omitEntry,
				})
			})
			cfg := hardeningTestADConfig(addr, tc.startTLS)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			info, err := NewADClient(cfg).Authenticate(ctx, "tester", "synthetic-user-password")
			if !errors.Is(err, tc.want) {
				t.Fatalf("預期 %v，實際 %v", tc.want, err)
			}
			if tc.want == nil && (info == nil || info.Username != "tester" || info.AuthSource != "ad") {
				t.Fatalf("驗證結果不符：%+v", info)
			}
			if err := waitHardeningTestLDAP(t, finished); err != nil {
				t.Fatalf("測試用 LDAP 伺服器失敗：%v", err)
			}
		})
	}

	t.Run("沒有園區 CA 時拒絕憑證", func(t *testing.T) {
		t.Setenv(tlsutil.EnvExtraCAFile, "")
		addr, finished := startHardeningTestLDAP(t, func(raw net.Conn) error {
			return serveHardeningTestLDAP(raw, cert, hardeningLDAPScript{})
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := NewADClient(hardeningTestADConfig(addr, false)).Authenticate(ctx, "tester", "synthetic-user-password"); !errors.Is(err, interfaces.ErrAuthUnavailable) {
			t.Fatalf("未受信任的 CA 應拒絕，實際 %v", err)
		}
		if err := waitHardeningTestLDAP(t, finished); err == nil {
			t.Fatal("不應與未受信任的伺服器完成 TLS 交握")
		}
	})
}

func TestADRequestDeadlineAcrossLDAPStages(t *testing.T) {
	cert, ca := newHardeningTestCA(t)
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	for _, tc := range []struct {
		stage    string
		startTLS bool
	}{
		{stage: "TLS 交握"},
		{stage: "StartTLS 要求", startTLS: true},
		{stage: "TLS 交握", startTLS: true},
		{stage: "服務帳號繫結", startTLS: true},
		{stage: "搜尋", startTLS: true},
		{stage: "使用者繫結", startTLS: true},
	} {
		t.Run(fmt.Sprintf("%s/StartTLS=%t", tc.stage, tc.startTLS), func(t *testing.T) {
			reached := make(chan struct{})
			addr, _ := startHardeningTestLDAP(t, func(raw net.Conn) error {
				return serveHardeningTestLDAP(raw, cert, hardeningLDAPScript{
					startTLS: tc.startTLS, stallStage: tc.stage, reached: reached,
				})
			})
			cfg := hardeningTestADConfig(addr, tc.startTLS)
			cfg.RootCAs = roots
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()
			result := startHardeningTestAuth(ctx, cfg)
			select {
			case err := <-result:
				if !errors.Is(err, interfaces.ErrAuthUnavailable) || time.Now().Before(deadline) {
					t.Fatalf("請求應因逾時中止，實際 %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("驗證未在請求逾時後返回")
			}
			select {
			case <-reached:
			default:
				t.Fatalf("測試用 LDAP 伺服器未進入階段：%s", tc.stage)
			}
		})
	}
}

func TestADRequestCancelInterruptsSearch(t *testing.T) {
	cert, ca := newHardeningTestCA(t)
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	reached := make(chan struct{})
	addr, finished := startHardeningTestLDAP(t, func(raw net.Conn) error {
		return serveHardeningTestLDAP(raw, cert, hardeningLDAPScript{stallStage: "搜尋", reached: reached})
	})
	cfg := hardeningTestADConfig(addr, false)
	cfg.RootCAs = roots
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := startHardeningTestAuth(ctx, cfg)
	select {
	case <-reached:
	case err := <-result:
		t.Fatalf("請求在進入搜尋前中止：%v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("測試用 LDAP 伺服器未收到搜尋要求")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, interfaces.ErrAuthUnavailable) {
			t.Fatalf("取消請求應中止搜尋，實際 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消請求後搜尋仍未返回")
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("取消請求後未關閉底層連線：%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消請求後未關閉底層連線")
	}
}

func startHardeningTestAuth(ctx context.Context, cfg ADConfig) <-chan error {
	result := make(chan error, 1)
	go func() {
		_, err := NewADClient(cfg).Authenticate(ctx, "tester", "synthetic-user-password")
		result <- err
	}()
	return result
}

func newHardeningTestCA(t *testing.T) (tls.Certificate, *x509.Certificate) {
	t.Helper()
	caPub, caKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Wurzburg Test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, caPub, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	serverPub, serverKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serverTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, ca, serverPub, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{serverDER}, PrivateKey: serverKey}, ca
}

func hardeningTestADConfig(addr string, startTLS bool) ADConfig {
	scheme := "ldaps://"
	if startTLS {
		scheme = "ldap://"
	}
	return ADConfig{
		URL: scheme + addr, UseTLS: startTLS, BaseDN: hardeningTestBaseDN,
		BindDN: "cn=service," + hardeningTestBaseDN, BindPassword: "synthetic-service-password",
	}
}

func startHardeningTestLDAP(t *testing.T, serve func(net.Conn) error) (string, <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	finished := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			finished <- err
			return
		}
		defer func() { _ = conn.Close() }()
		if err := conn.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
			finished <- err
			return
		}
		finished <- serve(conn)
	}()
	return listener.Addr().String(), finished
}

func waitHardeningTestLDAP(t *testing.T, finished <-chan error) error {
	t.Helper()
	select {
	case err := <-finished:
		return err
	case <-time.After(7 * time.Second):
		t.Fatal("測試用 LDAP 伺服器未結束")
		return nil
	}
}

type hardeningLDAPScript struct {
	startTLS   bool
	bindCode   uint16
	searchCode uint16
	userCode   uint16
	omitEntry  bool
	stallStage string
	reached    chan struct{}
}

func serveHardeningTestLDAP(raw net.Conn, cert tls.Certificate, script hardeningLDAPScript) error {
	finish := func(err error) error {
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, raw)
		return err
	}
	// 停在指定階段，不送出回應，直到用戶端逾時或取消並關閉底層連線。
	stall := func() error {
		close(script.reached)
		return finish(nil)
	}
	if script.startTLS {
		request, err := hardeningLDAPRead(raw, ldap.ApplicationExtendedRequest)
		if err != nil {
			return err
		}
		if script.stallStage == "StartTLS 要求" {
			return stall()
		}
		if err := hardeningLDAPReply(raw, request, hardeningLDAPResult(ldap.ApplicationExtendedResponse, ldap.LDAPResultSuccess)); err != nil {
			return err
		}
	}
	if script.stallStage == "TLS 交握" {
		return stall()
	}
	conn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err := conn.Handshake(); err != nil {
		return err
	}

	request, err := hardeningLDAPRead(conn, ldap.ApplicationBindRequest)
	if err != nil {
		return err
	}
	if script.stallStage == "服務帳號繫結" {
		return stall()
	}
	if err := hardeningLDAPReply(conn, request, hardeningLDAPResult(ldap.ApplicationBindResponse, script.bindCode)); err != nil || script.bindCode != ldap.LDAPResultSuccess {
		return finish(err)
	}

	request, err = hardeningLDAPRead(conn, ldap.ApplicationSearchRequest)
	if err != nil {
		return err
	}
	if script.stallStage == "搜尋" {
		return stall()
	}
	if script.searchCode == ldap.LDAPResultSuccess && !script.omitEntry {
		entry := ber.Encode(ber.ClassApplication, ber.TypeConstructed, ldap.ApplicationSearchResultEntry, nil, "")
		entry.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "cn=tester,"+hardeningTestBaseDN, ""))
		entry.AppendChild(ber.NewSequence(""))
		if err := hardeningLDAPReply(conn, request, entry); err != nil {
			return err
		}
	}
	if err := hardeningLDAPReply(conn, request, hardeningLDAPResult(ldap.ApplicationSearchResultDone, script.searchCode)); err != nil || script.searchCode != ldap.LDAPResultSuccess || script.omitEntry {
		return finish(err)
	}

	request, err = hardeningLDAPRead(conn, ldap.ApplicationBindRequest)
	if err != nil {
		return err
	}
	if script.stallStage == "使用者繫結" {
		return stall()
	}
	return finish(hardeningLDAPReply(conn, request, hardeningLDAPResult(ldap.ApplicationBindResponse, script.userCode)))
}

func hardeningLDAPRead(conn net.Conn, tag ber.Tag) (*ber.Packet, error) {
	packet, err := ber.ReadPacket(conn)
	if err == nil && (len(packet.Children) < 2 || packet.Children[1].Tag != tag) {
		return nil, fmt.Errorf("非預期的 LDAP 要求，預期標籤 %d", tag)
	}
	return packet, err
}

func hardeningLDAPResult(tag ber.Tag, code uint16) *ber.Packet {
	result := ber.Encode(ber.ClassApplication, ber.TypeConstructed, tag, nil, "")
	result.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagEnumerated, int64(code), ""))
	result.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "", ""))
	result.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "", ""))
	return result
}

func hardeningLDAPReply(conn net.Conn, request, response *ber.Packet) error {
	packet := ber.NewSequence("")
	packet.AppendChild(request.Children[0])
	packet.AppendChild(response)
	_, err := conn.Write(packet.Bytes())
	return err
}
