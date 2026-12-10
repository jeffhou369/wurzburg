package oui

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// 以標準庫驅動替身執行正式分頁與交易程式；不把這些測試當成 MariaDB 語法或鎖定驗證。
type ouiDBStub struct {
	query    func(string, []driver.NamedValue) (driver.Rows, error)
	exec     func(string, []driver.NamedValue) error
	begin    func(driver.TxOptions) error
	commit   func() error
	rollback func() error
}

func (d *ouiDBStub) Driver() driver.Driver {
	return d
}

func (d *ouiDBStub) Open(string) (driver.Conn, error) {
	return d, nil
}

func (d *ouiDBStub) Connect(context.Context) (driver.Conn, error) {
	return d, nil
}

func (*ouiDBStub) Close() error { return nil }

func (d *ouiDBStub) Commit() error   { return d.commit() }
func (d *ouiDBStub) Rollback() error { return d.rollback() }

func (*ouiDBStub) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("不預期準備 SQL")
}

func (d *ouiDBStub) Begin() (driver.Tx, error) {
	return d.BeginTx(context.Background(), driver.TxOptions{})
}

func (d *ouiDBStub) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if err := d.begin(opts); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *ouiDBStub) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return d.query(query, args)
}

func (d *ouiDBStub) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := d.exec(query, args); err != nil {
		return nil, err
	}
	return driver.RowsAffected(1), nil
}

type ouiTestRows struct {
	columns []string
	rows    [][]driver.Value
	endErr  error
	closed  bool
}

func (r *ouiTestRows) Columns() []string { return r.columns }
func (r *ouiTestRows) Close() error {
	r.closed = true
	return nil
}

func (r *ouiTestRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		if r.endErr != nil {
			return r.endErr
		}
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

func ouiTestService(t *testing.T, d *ouiDBStub) (*Service, context.Context) {
	t.Helper()
	db := sql.OpenDB(d)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	s := NewService(db, nil, nil)
	s.replaceCache([]Entry{{Prefix: "AABBCC", PrefixLength: 24, VendorName: "新廠商"}})
	return s, ctx
}

func TestRecomputeIPVendorsUsesBoundedKeyset(t *testing.T) {
	const rowCount = 2*ipVendorBatchSize + 1
	const upperID = int64(rowCount*3 + 6)
	pages, writes, commits := 0, 0, 0
	var activeRows *ouiTestRows
	d := &ouiDBStub{
		query: func(query string, args []driver.NamedValue) (driver.Rows, error) {
			if strings.Contains(query, "MAX(id)") {
				return &ouiTestRows{columns: []string{"max_id"}, rows: [][]driver.Value{{upperID}}}, nil
			}
			last := int64(pages * ipVendorBatchSize * 3)
			if !strings.Contains(query, "id > ? AND id <= ?") || !strings.Contains(query, "ORDER BY id LIMIT ?") || strings.Contains(query, "OFFSET") ||
				len(args) != 3 || args[0].Value != last || args[1].Value != upperID || args[2].Value != int64(ipVendorBatchSize) {
				return nil, fmt.Errorf("未依預期的游標分頁：%s、%v", query, args)
			}
			activeRows = &ouiTestRows{columns: []string{"id", "mac_address"}}
			for i := pages*ipVendorBatchSize + 1; i <= min((pages+1)*ipVendorBatchSize, rowCount); i++ {
				activeRows.rows = append(activeRows.rows, []driver.Value{int64(i * 3), "aa:bb:cc:12:34:56"})
			}
			pages++
			return activeRows, nil
		},
		begin: func(opts driver.TxOptions) error {
			if activeRows == nil || !activeRows.closed || opts.Isolation != driver.IsolationLevel(sql.LevelReadCommitted) {
				return errors.New("須在關閉分頁結果後才開始短交易")
			}
			return nil
		},
		exec: func(query string, args []driver.NamedValue) error {
			want := min(ipVendorBatchSize, rowCount-writes*ipVendorBatchSize)
			if !strings.Contains(query, "ip.id = batch.ip_id") || !strings.Contains(query, "CAST(ip.mac_address AS BINARY) = CAST(batch.mac AS BINARY)") ||
				len(args) != want*3 || strings.Count(query, "?") != len(args) {
				return errors.New("更新需有界，並比對讀取時的主鍵及 MAC")
			}
			for i := range want {
				id := int64((writes*ipVendorBatchSize + i + 1) * 3)
				if args[i*3].Value != id || args[i*3+1].Value != "aa:bb:cc:12:34:56" || args[i*3+2].Value != "新廠商" {
					return errors.New("更新批次內容錯誤")
				}
			}
			writes++
			return nil
		},
		commit:   func() error { commits++; return nil },
		rollback: func() error { return errors.New("不預期回滾") },
	}
	s, ctx := ouiTestService(t, d)
	if err := s.RecomputeExistingIPVendors(ctx); err != nil {
		t.Fatal(err)
	}
	if pages != 3 || writes != 3 || commits != 3 {
		t.Fatalf("預期三筆獨立交易，實際讀 %d 批、寫 %d 批、提交 %d 批", pages, writes, commits)
	}
}

func TestRecomputeIPVendorsReportsBatchFailure(t *testing.T) {
	for _, phase := range []string{"scan", "rows", "exec", "commit", "cancel"} {
		t.Run(phase, func(t *testing.T) {
			injected := errors.New("注入的批次錯誤")
			pages, begins, commits, rollbacks := 0, 0, 0, 0
			var cancel context.CancelFunc
			d := &ouiDBStub{
				query: func(query string, _ []driver.NamedValue) (driver.Rows, error) {
					if strings.Contains(query, "MAX(id)") {
						return &ouiTestRows{columns: []string{"max_id"}, rows: [][]driver.Value{{int64(ipVendorBatchSize + 3)}}}, nil
					}
					pages++
					page := &ouiTestRows{columns: []string{"id", "mac_address"}}
					if pages == 1 {
						for i := range ipVendorBatchSize {
							page.rows = append(page.rows, []driver.Value{int64(i + 1), "aa:bb:cc:12:34:56"})
						}
						return page, nil
					}
					switch phase {
					case "scan":
						page.rows = append(page.rows, []driver.Value{"not an id", "aa:bb:cc:12:34:56"})
					case "rows":
						page.endErr = injected
					case "cancel":
						cancel()
						return nil, context.Canceled
					default:
						page.rows = append(page.rows, []driver.Value{int64(ipVendorBatchSize + 1), "aa:bb:cc:12:34:56"})
					}
					return page, nil
				},
				begin: func(driver.TxOptions) error { begins++; return nil },
				exec: func(string, []driver.NamedValue) error {
					if pages == 2 && phase == "exec" {
						return injected
					}
					return nil
				},
				commit: func() error {
					if pages == 2 && phase == "commit" {
						return injected
					}
					commits++
					return nil
				},
				rollback: func() error { rollbacks++; return nil },
			}
			s, ctx := ouiTestService(t, d)
			ctx, cancel = context.WithCancel(ctx)
			defer cancel()
			err := s.RecomputeExistingIPVendors(ctx)
			switch phase {
			case "scan":
				if err == nil || !strings.Contains(err.Error(), "讀取 IP 廠商名稱重算批次失敗") {
					t.Fatalf("Scan 錯誤未回傳：%v", err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("取消未回傳：%v", err)
				}
			default:
				if !errors.Is(err, injected) {
					t.Fatalf("批次錯誤未回傳：%v", err)
				}
			}
			wantBegins, wantRollbacks := 1, 0
			if phase == "exec" || phase == "commit" {
				wantBegins++
			}
			if phase == "exec" {
				wantRollbacks++
			}
			if pages != 2 || begins != wantBegins || commits != 1 || rollbacks != wantRollbacks {
				t.Fatalf("只應保留首批提交，實際讀 %d 批、啟動 %d 筆、提交 %d 筆、回滾 %d 筆", pages, begins, commits, rollbacks)
			}
		})
	}
}

func TestOUIRecomputeCanCancelWhileOperationIsHeld(t *testing.T) {
	s := NewService(nil, nil, nil)
	if err := s.beginOperation(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.RecomputeExistingIPVendors(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("等候另一作業時應能取消：%v", err)
	}
	s.endOperation()
	if err := s.RecomputeExistingIPVendors(t.Context()); err != nil {
		t.Fatalf("取消不應破壞後續作業：%v", err)
	}
}
