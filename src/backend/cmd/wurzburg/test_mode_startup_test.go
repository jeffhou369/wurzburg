package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExecutableRejectsTestMode(t *testing.T) {
	const childEnv = "WURZBURG_STARTUP_TEST_CHILD"
	if os.Getenv(childEnv) == "1" {
		main()
		return
	}

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestExecutableRejectsTestMode$")
	cmd.Env = append(os.Environ(),
		childEnv+"=1",
		"WURZBURG_ENV=test",
		"WURZBURG_TRUSTED_PROXIES=",
		"WURZBURG_EXTRA_CA_FILE="+filepath.Join(t.TempDir(), "missing-ca.pem"),
	)
	output, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !strings.Contains(string(output), testModeStartupError) {
		t.Fatalf("預期在啟動前因測試模式以狀態碼 1 結束，得到 %v；輸出：%s", err, output)
	}
}

func TestRunRejectsTestAppEnv(t *testing.T) {
	t.Setenv("WURZBURG_ENV", "test")
	t.Setenv("WURZBURG_TRUSTED_PROXIES", "")
	t.Setenv("WURZBURG_EXTRA_CA_FILE", filepath.Join(t.TempDir(), "missing-ca.pem"))

	if err := run(); err == nil || err.Error() != testModeStartupError {
		t.Fatalf("預期在載入 AppEnv 後因測試模式拒絕啟動，得到 %v", err)
	}
}
