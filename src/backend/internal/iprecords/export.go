package iprecords

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"

	"github.com/jeffhou369/wurzburg/backend/internal/auth"
)

const (
	exportSheetName = "IP管理表"
	exportMIME      = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

var errExportQuery = errors.New("匯出查詢失敗")

func (h *Handler) handleExportExcel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if ctx.Err() != nil {
		return
	}
	// 每個請求使用獨立私有目錄。先備妥成品才能設定 Content-Length，
	// 並在送出下載標頭前處理建置錯誤。代價是每個請求在下載結束前
	// 都會在暫存空間保留一份壓縮成品。
	dir, err := os.MkdirTemp("", "wurzburg-ips-")
	if err != nil {
		writeExportError(ctx, w, err)
		return
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("無法清理 Excel 匯出暫存")
		}
	}()
	file, err := os.CreateTemp(dir, "download-*.xlsx")
	if err != nil {
		writeExportError(ctx, w, err)
		return
	}
	defer func() { _ = file.Close() }()

	u := auth.UserFromContext(ctx)
	q := h.newRecordQuery(ctx, parseFiltersFromRequest(r), u.ID)
	if err := h.writeExportWorkbook(ctx, file, dir, q); err != nil {
		writeExportError(ctx, w, err)
		return
	}
	info, err := file.Stat()
	if err != nil {
		writeExportError(ctx, w, err)
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		writeExportError(ctx, w, err)
		return
	}
	if ctx.Err() != nil {
		return
	}

	filename := "wurzburg-ips-" + h.clock.Now().In(q.loc).Format("20060102-150405") + ".xlsx"
	w.Header().Set("Content-Type", exportMIME)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(http.StatusOK)
	// 回應開始後無法改回 JSON；Content-Length 讓下載端能辨識傳輸不完整。
	n, err := io.Copy(exportContextWriter{ctx: ctx, dst: w}, file)
	if (err != nil || n != info.Size()) && ctx.Err() == nil {
		slog.Warn("Excel 匯出傳輸未完成")
	}
}

func writeExportError(ctx context.Context, w http.ResponseWriter, err error) {
	if ctx.Err() != nil {
		return
	}
	if errors.Is(err, errExportQuery) {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "匯出查詢失敗")
		return
	}
	auth.WriteError(w, http.StatusInternalServerError, "export_error", "產生 Excel 匯出檔失敗")
}

func (h *Handler) writeExportWorkbook(ctx context.Context, dst io.Writer, dir string, q recordQuery) error {
	xf := excelize.NewFile(excelize.Options{TmpDir: dir})
	// 建置階段結束就清理工作表暫存，不等下載結束；私有目錄由請求統一清理。
	defer func() {
		if err := xf.Close(); err != nil {
			slog.Warn("無法清理 Excel 工作表暫存")
		}
	}()
	if err := xf.SetSheetName("Sheet1", exportSheetName); err != nil {
		return err
	}
	sw, err := xf.NewStreamWriter(exportSheetName)
	if err != nil {
		return err
	}
	headers := []any{"狀態", "IP 位址", "MAC 位址", "廠商", "裝置類型", "主機名稱", "網段", "交換器", "介面", "擁有者", "擁有者信箱", "備註", "到期日", "最後見到"}
	if err := sw.SetRow("A1", headers); err != nil {
		return err
	}
	if err := h.writeExportRows(ctx, q, sw); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := sw.Flush(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// excelize v2.11.1 的 Write 經 WriteToBuffer 在記憶體組好整份壓縮 ZIP，
	// 再複製到暫存成品。TmpDir 只指定中間暫存的位置，不會消除 ZIP 緩衝。
	// 寫入目的地時可檢查取消，但無法在函式庫建置 ZIP 的過程中中斷。
	return xf.Write(exportContextWriter{ctx: ctx, dst: dst})
}

func (h *Handler) writeExportRows(ctx context.Context, q recordQuery, sw *excelize.StreamWriter) error {
	// 不查 COUNT、不加 LIMIT/OFFSET；逐列交給 StreamWriter，不累積 DTO。
	rows, err := h.db.QueryContext(ctx, q.selectSQL(), q.args...)
	if err != nil {
		return fmt.Errorf("%w: %w", errExportQuery, err)
	}
	defer func() { _ = rows.Close() }()

	for rowNum := 2; rows.Next(); rowNum++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		item, err := q.scan(rows)
		if err != nil {
			return fmt.Errorf("%w: %w", errExportQuery, err)
		}
		axis, err := excelize.CoordinatesToCellName(1, rowNum)
		if err != nil {
			return err
		}
		expStr := ""
		if item.ExpiresAt != nil {
			expStr = item.ExpiresAt.In(q.loc).Format("2006-01-02 15:04") + " " + q.loc.String()
		}
		lastSeenStr := item.LastSeenAt.In(q.loc).Format("2006-01-02 15:04") + " " + q.loc.String()
		// 傳入字串值，不建立公式或超連結。單引號保留既有的輸出語意。
		if err := sw.SetRow(axis, []any{
			item.StateLabel,
			item.IPAddress,
			item.MACAddress,
			sanitizeExcelCell(item.VendorName),
			sanitizeExcelCell(item.DeviceType),
			sanitizeExcelCell(item.Hostname),
			item.SubnetCIDR,
			sanitizeExcelCell(strings.Join(item.SwitchNames, ", ")),
			sanitizeExcelCell(strings.Join(item.IfNames, ", ")),
			sanitizeExcelCell(item.OwnerUsername),
			sanitizeExcelCell(item.OwnerMail),
			sanitizeExcelCell(item.Notes),
			expStr,
			lastSeenStr,
		}); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%w: %w", errExportQuery, err)
	}
	return nil
}

func sanitizeExcelCell(val string) string {
	if val != "" {
		switch val[0] {
		case '=', '+', '-', '@', '\t', '\r':
			return "'" + val
		}
	}
	return val
}

type exportContextWriter struct {
	ctx context.Context
	dst io.Writer
}

func (w exportContextWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.dst.Write(p)
}
