package reconciliation

import "testing"

func TestComputeInProgressAbsentRounds(t *testing.T) {
	const adopted = "00:11:22:33:44:55"
	const other = "aa:bb:cc:dd:ee:ff"

	t.Run("本輪相關來源讀取失敗時不加計缺席輪數", func(t *testing.T) {
		got := computeInProgressAbsentRounds(1, adopted, map[string]bool{adopted: true}, true)
		if got != 1 {
			t.Fatalf("讀取失敗的輪次不可加計缺席輪數：實際 %d，預期 1", got)
		}
	})

	t.Run("所有相關來源正常且僅回報採信 MAC 時加計一輪", func(t *testing.T) {
		got := computeInProgressAbsentRounds(1, adopted, map[string]bool{adopted: true}, false)
		if got != 2 {
			t.Fatalf("正常輪次未見其他 MAC 應加計一輪：實際 %d，預期 2", got)
		}
	})

	t.Run("即使有其他來源讀取失敗，只要本輪有成功來源回報非採信 MAC 仍須歸零", func(t *testing.T) {
		got := computeInProgressAbsentRounds(1, adopted, map[string]bool{adopted: true, other: true}, true)
		if got != 0 {
			t.Fatalf("本輪仍看到非採信 MAC 時缺席輪數必須歸零：實際 %d，預期 0", got)
		}
	})

	t.Run("沒有新回報時也只暫停有相關失敗來源的缺席輪數", func(t *testing.T) {
		if got := computeInProgressAbsentRounds(1, adopted, nil, true); got != 1 {
			t.Errorf("有相關失敗來源時應保留原值：實際 %d，預期 1", got)
		}
		if got := computeInProgressAbsentRounds(1, adopted, nil, false); got != 2 {
			t.Errorf("無相關失敗來源時應加計一輪：實際 %d，預期 2", got)
		}
	})
}
