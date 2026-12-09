package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testCA struct {
	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	certPEM []byte
}

func generateTestCA(t *testing.T, commonName string) testCA {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("產生測試 CA 私鑰失敗: %v", err)
	}

	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("產生測試 CA 憑證失敗: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("解析測試 CA 憑證失敗: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return testCA{cert: cert, key: key, certPEM: certPEM}
}

func generateSignedServerCert(t *testing.T, ca testCA, dnsName string) (tls.Certificate, *x509.Certificate) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("產生測試伺服器私鑰失敗: %v", err)
	}

	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("簽發測試伺服器憑證失敗: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("解析測試伺服器憑證失敗: %v", err)
	}

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("編碼測試伺服器私鑰失敗: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("組裝 tls.Certificate 失敗: %v", err)
	}
	return tlsCert, leaf
}

func TestLoadRootCAs_EmptyPath(t *testing.T) {
	for _, raw := range []string{"", "   \t\n"} {
		pool, err := LoadRootCAs(raw)
		if err != nil {
			t.Fatalf("空白路徑 %q 不應回傳錯誤: %v", raw, err)
		}
		if pool == nil {
			t.Fatalf("空白路徑 %q 應回傳非 nil 的 CertPool", raw)
		}
	}
}

func TestLoadRootCAs_ValidSingleAndMultiCertBundle(t *testing.T) {
	ca1 := generateTestCA(t, "Wurzburg Campus Root CA 1")
	ca2 := generateTestCA(t, "Wurzburg Campus Root CA 2")
	untrustedCA := generateTestCA(t, "Untrusted External CA")

	_, leaf1 := generateSignedServerCert(t, ca1, "ad.campus.internal")
	_, leaf2 := generateSignedServerCert(t, ca2, "smtp.campus.internal")
	_, untrustedLeaf := generateSignedServerCert(t, untrustedCA, "rogue.campus.internal")

	bundlePath := filepath.Join(t.TempDir(), "campus-ca-bundle.pem")
	bundleContent := append([]byte("# 園區額外 CA 測試集合\n"), ca1.certPEM...)
	bundleContent = append(bundleContent, '\n')
	bundleContent = append(bundleContent, ca2.certPEM...)
	if err := os.WriteFile(bundlePath, bundleContent, 0o600); err != nil {
		t.Fatalf("寫入測試憑證檔失敗: %v", err)
	}

	pool, err := LoadRootCAs("  " + bundlePath + "  ")
	if err != nil {
		t.Fatalf("載入合法園區 CA 集合失敗: %v", err)
	}

	if _, err := leaf1.Verify(x509.VerifyOptions{Roots: pool, DNSName: "ad.campus.internal"}); err != nil {
		t.Errorf("由 CA 1 簽發之憑證應通過驗證: %v", err)
	}
	if _, err := leaf2.Verify(x509.VerifyOptions{Roots: pool, DNSName: "smtp.campus.internal"}); err != nil {
		t.Errorf("由 CA 2 簽發之憑證應通過驗證: %v", err)
	}
	if _, err := untrustedLeaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "rogue.campus.internal"}); err == nil {
		t.Errorf("未受信任 CA 簽發之憑證不應通過驗證")
	}
}

func TestLoadRootCAs_ErrorCases(t *testing.T) {
	dir := t.TempDir()

	// 產生一個合法的私鑰 PEM 區塊（非 CERTIFICATE），確認不可被當成 CA 憑證接受
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("產生私鑰失敗: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("編碼私鑰失敗: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	emptyFile := filepath.Join(dir, "empty.pem")
	wsFile := filepath.Join(dir, "whitespace.pem")
	garbageFile := filepath.Join(dir, "garbage.pem")
	nonCertPEMFile := filepath.Join(dir, "private-key.pem")
	corruptCertFile := filepath.Join(dir, "corrupt-cert.pem")

	for p, data := range map[string][]byte{
		emptyFile:       {},
		wsFile:          []byte("   \n\t  "),
		garbageFile:     []byte("not a pem certificate"),
		nonCertPEMFile:  keyPEM,
		corruptCertFile: []byte("-----BEGIN CERTIFICATE-----\nINVALIDBASE64!!!\n-----END CERTIFICATE-----\n"),
	} {
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatalf("建立測試檔案 %s 失敗: %v", p, err)
		}
	}

	missingFile := filepath.Join(dir, "does-not-exist.pem")

	t.Run("檔案不存在", func(t *testing.T) {
		_, err := LoadRootCAs(missingFile)
		if err == nil {
			t.Fatal("檔案不存在應回傳錯誤")
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("錯誤應包裹 os.ErrNotExist，實際: %v", err)
		}
		if !strings.Contains(err.Error(), "無法讀取園區額外 CA 憑證檔") {
			t.Errorf("錯誤訊息應為明確繁體中文說明，實際: %v", err)
		}
	})

	t.Run("路徑為資料夾", func(t *testing.T) {
		_, err := LoadRootCAs(dir)
		if err == nil {
			t.Fatal("傳入資料夾路徑應回傳錯誤")
		}
		if !strings.Contains(err.Error(), "無法讀取園區額外 CA 憑證檔") {
			t.Errorf("錯誤訊息應為明確繁體中文說明，實際: %v", err)
		}
	})

	for _, tc := range []struct {
		name    string
		path    string
		wantSub string
	}{
		{"空檔案", emptyFile, "內容為空"},
		{"純空白檔案", wsFile, "內容為空"},
		{"非 PEM 內容", garbageFile, "未包含任何合法的 PEM 憑證"},
		{"僅含私鑰 PEM 區塊", nonCertPEMFile, "未包含任何合法的 PEM 憑證"},
		{"損毀的憑證區塊", corruptCertFile, "未包含任何合法的 PEM 憑證"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadRootCAs(tc.path)
			if err == nil {
				t.Fatalf("%s 應回傳錯誤", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("錯誤訊息應包含 %q，實際: %v", tc.wantSub, err)
			}
		})
	}
}

func TestBuildTLSConfig_DefaultsAndLiveHandshake(t *testing.T) {
	ca := generateTestCA(t, "Wurzburg Internal PKI")
	serverCert, _ := generateSignedServerCert(t, ca, "ldaps.campus.internal")

	caFile := filepath.Join(t.TempDir(), "campus-ca.pem")
	if err := os.WriteFile(caFile, ca.certPEM, 0o600); err != nil {
		t.Fatalf("寫入園區 CA 檔失敗: %v", err)
	}

	// 驗證預設 MinVersion 與 ServerName 修剪
	cfg, err := BuildTLSConfig(" ldaps.campus.internal ", caFile, 0)
	if err != nil {
		t.Fatalf("BuildTLSConfig 失敗: %v", err)
	}
	if cfg.MinVersion != tls.VersionTLS12 {
		t.Errorf("預設 MinVersion 應為 TLS 1.2 (%#x)，實際 %#x", tls.VersionTLS12, cfg.MinVersion)
	}
	if cfg.ServerName != "ldaps.campus.internal" {
		t.Errorf("ServerName 應為 ldaps.campus.internal，實際 %q", cfg.ServerName)
	}
	if cfg.RootCAs == nil {
		t.Fatal("RootCAs 不應為 nil")
	}

	// 驗證指定 TLS 1.3 版本保留
	cfg13, err := BuildTLSConfig("ldaps.campus.internal", caFile, tls.VersionTLS13)
	if err != nil {
		t.Fatalf("BuildTLSConfig(TLS 1.3) 失敗: %v", err)
	}
	if cfg13.MinVersion != tls.VersionTLS13 {
		t.Errorf("指定 MinVersion 應保留 TLS 1.3 (%#x)，實際 %#x", tls.VersionTLS13, cfg13.MinVersion)
	}

	// 啟動本機 TLS 伺服器並驗證實際交握：附加園區 CA 成功，未附加則失敗
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		t.Fatalf("啟動測試 TLS 監聽器失敗: %v", err)
	}
	defer func() { _ = ln.Close() }()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_ = c.(*tls.Conn).Handshake()
			}(conn)
		}
	}()

	// 1. 使用附加園區 CA 的設定應成功完成 TLS 交握
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 5 * time.Second},
		Config:    cfg,
	}
	conn, err := dialer.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("附加園區 CA 後 TLS 交握應成功，實際失敗: %v", err)
	}
	_ = conn.Close()

	// 2. 不附加園區 CA 時應因未知簽發單位拒絕交握
	noExtraCfg, err := BuildTLSConfig("ldaps.campus.internal", "", 0)
	if err != nil {
		t.Fatalf("BuildTLSConfig(無額外 CA) 失敗: %v", err)
	}
	badDialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 5 * time.Second},
		Config:    noExtraCfg,
	}
	badConn, err := badDialer.Dial("tcp", ln.Addr().String())
	if err == nil {
		_ = badConn.Close()
		t.Fatal("未附加自簽園區 CA 時 TLS 交握不應成功")
	}
	var certErr *tls.CertificateVerificationError
	if !errors.As(err, &certErr) {
		t.Errorf("未附加園區 CA 應回傳 *tls.CertificateVerificationError，實際: %T (%v)", err, err)
	}

	// 3. 傳入無效憑證檔路徑時 BuildTLSConfig 應回傳錯誤
	if _, err := BuildTLSConfig("ldaps.campus.internal", filepath.Join(t.TempDir(), "missing.pem"), 0); err == nil {
		t.Error("BuildTLSConfig 遇無效額外 CA 檔案應回傳錯誤")
	}

	_ = ln.Close()
	<-done
}

func TestValidateExtraCAFile(t *testing.T) {
	if err := ValidateExtraCAFile(""); err != nil {
		t.Errorf("空字串不應回傳錯誤: %v", err)
	}
	if err := ValidateExtraCAFile("   "); err != nil {
		t.Errorf("純空白不應回傳錯誤: %v", err)
	}

	ca := generateTestCA(t, "Wurzburg Validate CA")
	validPath := filepath.Join(t.TempDir(), "valid.pem")
	if err := os.WriteFile(validPath, ca.certPEM, 0o600); err != nil {
		t.Fatalf("寫入測試憑證失敗: %v", err)
	}
	if err := ValidateExtraCAFile(validPath); err != nil {
		t.Errorf("合法憑證檔應通過驗證: %v", err)
	}

	invalidPath := filepath.Join(t.TempDir(), "invalid.pem")
	if err := os.WriteFile(invalidPath, []byte("invalid"), 0o600); err != nil {
		t.Fatalf("寫入無效測試檔失敗: %v", err)
	}
	if err := ValidateExtraCAFile(invalidPath); err == nil {
		t.Error("格式錯誤的憑證檔應回傳錯誤")
	}

	if err := ValidateExtraCAFile(filepath.Join(t.TempDir(), "nonexistent.pem")); err == nil {
		t.Error("不存在的憑證檔應回傳錯誤")
	}
}
