package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/config"
)

func TestConnectStartupDB_RejectsInvalidCAFirst(t *testing.T) {
	dir := t.TempDir()
	invalid := filepath.Join(dir, "invalid-ca.pem")
	if err := os.WriteFile(invalid, []byte("不是憑證"), 0o600); err != nil {
		t.Fatal("無法準備錯誤格式的測試檔案")
	}
	for _, tc := range []struct{ name, path string }{
		{"檔案不存在", filepath.Join(dir, "missing-ca.pem")},
		{"檔案格式錯誤", invalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, roots, err := connectStartupDB(t.Context(), &config.Config{ExtraCAFile: tc.path},
				func(context.Context, string, time.Duration) (*sql.DB, error) {
					t.Fatal("園區額外 CA 無效時，不應進入資料庫連線重試")
					return nil, nil
				})
			if err == nil || db != nil || roots != nil {
				t.Fatal("園區額外 CA 無效時應拒絕啟動")
			}
		})
	}
}

func TestConnectStartupDB_DoesNotDegradeAfterDatabaseTimeout(t *testing.T) {
	calls := 0
	db, roots, err := connectStartupDB(t.Context(), &config.Config{},
		func(_ context.Context, _ string, budget time.Duration) (*sql.DB, error) {
			calls++
			if budget != 30*time.Second {
				t.Errorf("啟動期資料庫連線應限於 30 秒，實際 %v", budget)
			}
			return nil, context.DeadlineExceeded
		})
	if calls != 1 || !errors.Is(err, context.DeadlineExceeded) || db != nil || roots != nil {
		t.Fatal("資料庫逾時應回傳啟動錯誤，不可降級啟動")
	}
}

func TestConnectStartupDB_PassesValidatedCampusRoots(t *testing.T) {
	caPath, cert := writeStartupTestCA(t)
	cfg := &config.Config{ExtraCAFile: caPath, DBHost: "localhost", DBPort: 3306, DBName: "wurzburg"}
	pool, err := sql.Open("mysql", cfg.DSN())
	if err != nil {
		t.Fatal("無法建立測試用連線池")
	}
	t.Cleanup(func() { _ = pool.Close() })
	db, roots, err := connectStartupDB(t.Context(), cfg,
		func(context.Context, string, time.Duration) (*sql.DB, error) { return pool, nil })
	if err != nil || db != pool || roots == nil {
		t.Fatal("有效的園區額外 CA 應隨資料庫連線池交給啟動流程")
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots}); err != nil {
		t.Fatal("啟動流程收到的信任庫應包含測試園區 CA")
	}
}

func writeStartupTestCA(t *testing.T) (string, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal("無法產生測試 CA 私鑰")
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "測試園區 CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal("無法產生測試 CA 憑證")
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal("無法解析測試 CA 憑證")
	}
	path := filepath.Join(t.TempDir(), "campus-ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal("無法寫入測試 CA 憑證")
	}
	return path, cert
}
