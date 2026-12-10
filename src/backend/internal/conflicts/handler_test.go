package conflicts

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jeffhou369/wurzburg/backend/internal/audit"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
)

const (
	originalMAC  = "00:11:22:33:44:55"
	candidateMAC = "aa:bb:cc:dd:ee:ff"
)

func TestResolveAdoptedMAC(t *testing.T) {
	for _, tc := range []struct {
		name, input, original, want, code string
		candidates                        []string
	}{
		{"省略時略過與原採信相同的不同寫法及不合法候選", "", "0011.2233.4455", candidateMAC, "", []string{originalMAC, "不合法", "00:11:22:33:44:55:66:77", "AA-BB-CC-DD-EE-FF"}},
		{"大寫與外圍空白正規化", " AA:BB:CC:DD:EE:FF ", originalMAC, candidateMAC, "", []string{"aabb.ccdd.eeff"}},
		{"Cisco 點分格式正規化", "aabb.ccdd.eeff", originalMAC, candidateMAC, "", []string{candidateMAC}},
		{"指定不合法的 MAC", "not-a-mac", originalMAC, "", "invalid_mac", []string{"not-a-mac", candidateMAC}},
		{"指定只有空白的 MAC", " ", originalMAC, "", "invalid_mac", []string{candidateMAC}},
		{"指定 EUI-64", "00:11:22:33:44:55:66:77", originalMAC, "", "invalid_mac", []string{"00:11:22:33:44:55:66:77"}},
		{"指定的合法 MAC 不在清單中", "de:ad:be:ef:00:01", originalMAC, "", "invalid_mac", []string{candidateMAC}},
		{"沒有合法且不同的候選", "", originalMAC, "", "missing_mac", []string{"00-11-22-33-44-55", "不合法"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, code, _ := resolveAdoptedMAC(tc.input, tc.original, tc.candidates)
			if got != tc.want || code != tc.code {
				t.Fatalf("MAC／錯誤代碼 = %q／%q，預期 %q／%q", got, code, tc.want, tc.code)
			}
		})
	}
}

const (
	updateIP     = "UPDATE ip_records"
	deleteDedup  = "DELETE FROM notification_states"
	updateStatus = "UPDATE ip_conflicts"
	insertAudit  = "INSERT INTO audit_logs"
)

var errResolveWrite = errors.New("測試用資料庫錯誤，不應出現在回應")

// resolveDriver 只驗證交易內的讀寫順序與錯誤傳遞，不模擬提交後的資料庫狀態或成功回應。
type resolveDriver struct {
	t          *testing.T
	status     string
	failAt     string
	inTx       bool
	committed  bool
	rolledBack bool
	queries    int
	writes     []string
}

func (d *resolveDriver) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *resolveDriver) Driver() driver.Driver                        { return d }
func (d *resolveDriver) Open(string) (driver.Conn, error)             { return d, nil }
func (d *resolveDriver) Close() error                                 { return nil }
func (d *resolveDriver) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("測試不支援預先準備語句")
}

func (d *resolveDriver) Begin() (driver.Tx, error) {
	d.inTx = true
	return d, nil
}

func (d *resolveDriver) Commit() error {
	d.inTx = false
	d.committed = true
	return nil
}

func (d *resolveDriver) Rollback() error {
	d.inTx = false
	d.rolledBack = true
	return nil
}

func (d *resolveDriver) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	steps := []struct {
		sql  string
		args []int64
		row  resolveRow
	}{
		{"SELECT ip_record_id FROM ip_conflicts WHERE id = ?", []int64{7}, resolveRow{columns: []string{"ip_record_id"}, values: []driver.Value{int64(42)}}},
		{"SELECT id FROM ip_records WHERE id = ? FOR UPDATE", []int64{42}, resolveRow{columns: []string{"id"}, values: []driver.Value{int64(42)}}},
		{"SELECT ip_address, adopted_mac, conflict_macs, status FROM ip_conflicts WHERE id = ? AND ip_record_id = ? FOR UPDATE", []int64{7, 42}, resolveRow{
			columns: []string{"ip_address", "adopted_mac", "conflict_macs", "status"},
			values:  []driver.Value{"10.10.10.50", originalMAC, `["00:11:22:33:44:55","aa:bb:cc:dd:ee:ff"]`, d.status},
		}},
	}
	if !d.inTx || d.queries >= len(steps) {
		d.t.Errorf("交易或讀取順序錯誤：%s", query)
		return nil, errResolveWrite
	}
	step := steps[d.queries]
	d.queries++
	if strings.Join(strings.Fields(query), " ") != step.sql || len(args) != len(step.args) {
		d.t.Errorf("鎖定順序或查詢目標錯誤：%s，參數 %v", query, args)
		return nil, errResolveWrite
	}
	for i, want := range step.args {
		if args[i].Value != want {
			d.t.Errorf("第 %d 個參數 = %v，預期 %d", i+1, args[i].Value, want)
			return nil, errResolveWrite
		}
	}
	return &step.row, nil
}

func (d *resolveDriver) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if !d.inTx || d.queries != 3 {
		d.t.Errorf("未完成鎖定讀取就執行寫入：%s", query)
		return nil, errResolveWrite
	}
	for _, prefix := range []string{updateIP, deleteDedup, updateStatus, insertAudit} {
		if strings.HasPrefix(query, prefix) {
			d.writes = append(d.writes, prefix)
			if prefix == d.failAt {
				return nil, errResolveWrite
			}
			return driver.RowsAffected(1), nil
		}
	}
	d.t.Errorf("未預期的寫入：%s", query)
	return nil, errResolveWrite
}

type resolveRow struct {
	columns []string
	values  []driver.Value
}

func (r *resolveRow) Columns() []string { return r.columns }
func (r *resolveRow) Close() error      { return nil }
func (r *resolveRow) Next(dest []driver.Value) error {
	if r.values == nil {
		return io.EOF
	}
	copy(dest, r.values)
	r.values = nil
	return nil
}

func TestHandleResolveRejectsOrRollsBack(t *testing.T) {
	const release = `{"resolution":"adopt_new_release_reg"}`
	const keep = `{"resolution":"keep_adopted"}`
	const adopt = `{"resolution":"adopt_new_keep_reg"}`
	for _, tc := range []struct {
		name, status, body, failAt, code string
		httpCode                         int
		writes                           []string
	}{
		{"鎖內重查已解消時不釋放登記", "resolved", release, "", "already_resolved", http.StatusConflict, nil},
		{"鎖內重查已解消時不改為處理中", "resolved", keep, "", "already_resolved", http.StatusConflict, nil},
		{"合法但不在候選清單的 MAC 不寫入", "open", `{"resolution":"adopt_new_release_reg","adopted_mac":"de:ad:be:ef:00:01"}`, "", "invalid_mac", http.StatusUnprocessableEntity, nil},
		{"維持採信時也不接受指定的非法 MAC", "open", `{"resolution":"keep_adopted","adopted_mac":"not-a-mac"}`, "", "invalid_mac", http.StatusUnprocessableEntity, nil},
		{"保留登記時更新 IP 失敗", "open", adopt, updateIP, "db_error", http.StatusInternalServerError, []string{updateIP}},
		{"釋放登記時更新 IP 失敗", "open", release, updateIP, "db_error", http.StatusInternalServerError, []string{updateIP}},
		{"清除去重狀態失敗", "open", release, deleteDedup, "db_error", http.StatusInternalServerError, []string{updateIP, deleteDedup}},
		{"解消衝突失敗", "in_progress", release, updateStatus, "db_error", http.StatusInternalServerError, []string{updateIP, deleteDedup, updateStatus}},
		{"更新為處理中失敗", "open", keep, updateStatus, "db_error", http.StatusInternalServerError, []string{updateStatus}},
		{"稽核失敗", "open", release, insertAudit, "db_error", http.StatusInternalServerError, []string{updateIP, deleteDedup, updateStatus, insertAudit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &resolveDriver{t: t, status: tc.status, failAt: tc.failAt}
			db := sql.OpenDB(d)
			defer func() { _ = db.Close() }()
			clk := clock.NewTestClock(time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC))
			h := NewHandler(db, clk, audit.NewLogger(db, clk), nil)
			router := chi.NewRouter()
			h.RegisterRoutes(router)
			req := httptest.NewRequest(http.MethodPost, "/conflicts/7/resolve", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			user := &auth.User{ID: 1, Username: "admin", Role: "admin"}
			router.ServeHTTP(rec, req.WithContext(auth.WithUser(req.Context(), user)))
			var body struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != tc.httpCode || body.Code != tc.code {
				t.Fatalf("預期 HTTP %d／%s，實際 %d %s", tc.httpCode, tc.code, rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), errResolveWrite.Error()) {
				t.Fatal("回應不可洩漏資料庫錯誤原文")
			}
			if d.queries != 3 || !reflect.DeepEqual(d.writes, tc.writes) || d.committed || !d.rolledBack {
				t.Fatalf("讀取 %d 次，寫入 %v（預期 %v），提交 %v，回滾 %v", d.queries, d.writes, tc.writes, d.committed, d.rolledBack)
			}
		})
	}
}
