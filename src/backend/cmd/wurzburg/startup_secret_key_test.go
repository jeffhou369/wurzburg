package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExecutableChecksProductionSecretKeyBeforeDatabase(t *testing.T) {
	const childEnv = "WURZBURG_SECRET_KEY_STARTUP_TEST_CHILD"
	if os.Getenv(childEnv) == "1" {
		main()
		return
	}

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const (
		lengthError      = "WURZBURG_SECRET_KEY 不可為空且至少需 32 位元組"
		placeholderError = "WURZBURG_SECRET_KEY 不可使用 README 的範例金鑰"
		caError          = "園區額外 CA 憑證設定無效"
	)
	for _, tc := range []struct {
		name string
		env  string
		key  string
		want string
	}{
		{"預設正式模式拒絕空值", "", "", lengthError},
		{"拒絕 31 位元組", "production", strings.Repeat("x", 31), lengthError},
		{"拒絕 32 字元範例", "production", strings.Repeat("0123456789abcdef", 2), placeholderError},
		{"拒絕 64 字元範例", "production", strings.Repeat("0123456789abcdef", 4), placeholderError},
		{"接受 32 位元組", "production", strings.Repeat("金", 10) + "xy", caError},
		{"接受非範例的 64 字元", "production", strings.Repeat("ab", 32), caError},
		{"開發模式不新增限制", "development", strings.Repeat("0123456789abcdef", 2), caError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestExecutableChecksProductionSecretKeyBeforeDatabase$")
			cmd.Env = append(os.Environ(),
				childEnv+"=1",
				"WURZBURG_ENV="+tc.env,
				"WURZBURG_SECRET_KEY="+tc.key,
				"WURZBURG_TRUSTED_PROXIES=",
				// 合格的金鑰應通過檢查，再因 CA 檔案不存在而停止，不需連線資料庫。
				"WURZBURG_EXTRA_CA_FILE="+filepath.Join(t.TempDir(), "missing-ca.pem"),
			)
			output, err := cmd.CombinedOutput()
			if tc.key != "" && strings.Contains(string(output), tc.key) {
				t.Fatal("啟動輸出不應包含金鑰值")
			}
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !strings.Contains(string(output), tc.want) {
				t.Fatalf("預期以狀態碼 1 結束且輸出包含 %q，得到 %v；輸出：%s", tc.want, err, output)
			}
		})
	}
}
