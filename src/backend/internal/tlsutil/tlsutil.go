// Package tlsutil 提供 Würzburg 共用的 TLS 信任庫與組態建立工具，
// 支援在保留系統預設根憑證的前提下，原生附加園區額外 CA PEM 憑證檔
// （對應環境變數 WURZBURG_EXTRA_CA_FILE），供 LDAPS／StartTLS 與 SMTP TLS 共用。
package tlsutil

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"strings"
)

// EnvExtraCAFile 為指定園區額外 CA PEM 憑證檔路徑的環境變數名稱。
const EnvExtraCAFile = "WURZBURG_EXTRA_CA_FILE"

// LoadRootCAs 載入系統根憑證池，並在 extraCAFile 非空時附加該 PEM 檔案內的所有 CA 憑證。
//
// 若作業系統不支援載入系統根憑證池，將回退為空的憑證池再附加園區憑證。
// 當 extraCAFile 非空但檔案無法讀取、內容為空或不含任何合法 PEM 憑證時，
// 回傳明確的繁體中文錯誤，絕不靜默忽略。
func LoadRootCAs(extraCAFile string) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}

	path := strings.TrimSpace(extraCAFile)
	if path == "" {
		return pool, nil
	}

	pemData, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("無法讀取園區額外 CA 憑證檔 %q: %w", path, err)
	}
	if len(bytes.TrimSpace(pemData)) == 0 {
		return nil, fmt.Errorf("園區額外 CA 憑證檔 %q 內容為空", path)
	}
	if ok := pool.AppendCertsFromPEM(pemData); !ok {
		return nil, fmt.Errorf("園區額外 CA 憑證檔 %q 未包含任何合法的 PEM 憑證", path)
	}

	return pool, nil
}

// BuildTLSConfig 建立含園區額外 CA 信任庫的用戶端 TLS 組態。
//
// 若 minVersion 為 0，預設採用 tls.VersionTLS12。
func BuildTLSConfig(serverName, extraCAFile string, minVersion uint16) (*tls.Config, error) {
	if minVersion == 0 {
		minVersion = tls.VersionTLS12
	}

	rootCAs, err := LoadRootCAs(extraCAFile)
	if err != nil {
		return nil, err
	}

	return &tls.Config{
		ServerName: strings.TrimSpace(serverName),
		MinVersion: minVersion,
		RootCAs:    rootCAs,
	}, nil
}

// ValidateExtraCAFile 供應用程式啟動期早期驗證園區額外 CA 憑證檔。
//
// 若 path 為空字串或僅含空白，代表未設定額外 CA，回傳 nil；
// 否則即時檢核檔案可讀取且包含合法 PEM 憑證，避免啟動後才於連線時失敗。
func ValidateExtraCAFile(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	_, err := LoadRootCAs(path)
	return err
}
