import { TestBed } from '@angular/core/testing';
import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { NotificationsPage } from './notifications.page';

describe('NotificationsPage', () => {
  let httpTesting: HttpTestingController;

  beforeEach(async () => {
    await TestBed.configureTestingModule({
      imports: [NotificationsPage],
      providers: [provideHttpClient(), provideHttpClientTesting()],
    }).compileComponents();

    httpTesting = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    httpTesting.verify();
  });

  it('快速切換狀態時以最後請求為準，讀取失敗顯示重試', () => {
    const fx = TestBed.createComponent(NotificationsPage);
    fx.detectChanges();
    const old = httpTesting.expectOne((r) => r.url.endsWith('/logs'));
    fx.componentInstance.onStatusChange();
    httpTesting
      .expectOne((r) => r.url.endsWith('/logs'))
      .flush({}, { status: 503, statusText: 'Unavailable' });
    old.flush({ items: [], pagination: { page: 1, total_items: 0, total_pages: 0 } });
    fx.detectChanges();
    expect(fx.nativeElement.querySelector('[role="alert"]').textContent).toContain('重新載入');
  });

  it('去重狀態末頁消失後回到最後有效頁', () => {
    const fx = TestBed.createComponent(NotificationsPage);
    fx.componentInstance.loadStates(2);
    httpTesting
      .expectOne((r) => r.params.get('page') === '2')
      .flush({ items: [], pagination: { page: 2, total_pages: 1, total_items: 50 } });
    httpTesting
      .expectOne((r) => r.params.get('page') === '1')
      .flush({ items: [], pagination: { page: 1, total_pages: 0, total_items: 0 } });
  });

  it('應該成功載入通知寄送紀錄並顯示狀態標籤', () => {
    const fixture = TestBed.createComponent(NotificationsPage);
    fixture.detectChanges();

    const req = httpTesting.expectOne((r) => r.url === '/api/v1/notifications/logs');
    expect(req.request.method).toBe('GET');
    req.flush({
      items: [
        {
          id: 1,
          notif_type: 'unregistered_digest',
          dedup_key: 'unreg|10.20.1.10|aa:bb:cc',
          recipient: 'admin@example.com',
          subject: '[Würzburg] 未登記在線位址彙整',
          status: 'sent',
          attempt_count: 1,
          created_at: '2026-11-12T02:00:00Z',
          sent_at: '2026-11-12T02:00:00Z',
        },
        {
          id: 2,
          notif_type: 'expiry_reminder',
          dedup_key: 'expiry|10.20.1.20|2026-11-12|1',
          recipient: 'user@example.com',
          subject: '[Würzburg] 請重新確認您的 IP 登記',
          status: 'failed',
          attempt_count: 3,
          last_error: 'SMTP connection timeout',
          created_at: '2026-11-12T03:00:00Z',
        },
      ],
      pagination: { page: 1, page_size: 50, total_items: 2, total_pages: 1 },
    });

    fixture.detectChanges();
    const compiled = fixture.nativeElement as HTMLElement;
    expect(compiled.textContent).toContain('未登記彙整');
    expect(compiled.textContent).toContain('到期催認');
    expect(compiled.textContent).toContain('SMTP connection timeout');
  });

  it('長收件人、主旨與錯誤網址保留完整內容，且不搶走固定欄位空間', () => {
    const fixture = TestBed.createComponent(NotificationsPage);
    const host = fixture.nativeElement as HTMLElement;
    host.style.width = '1400px';
    fixture.detectChanges();
    const recipient = `${'layout-recipient'.repeat(3)}@example.test, another@example.test`;
    const subject = '合成通知主旨與測試內容'.repeat(20);
    const lastError = `SMTP 驗證失敗：https://smtp.example.test/help/${'long-url-segment'.repeat(50)}`;
    httpTesting
      .expectOne((r) => r.url === '/api/v1/notifications/logs')
      .flush({
        items: [
          {
            id: 3,
            notif_type: 'unregistered_weekly',
            recipient,
            subject,
            last_error: lastError,
            status: 'failed',
            attempt_count: 3,
            created_at: '2026-11-17T02:00:00Z',
          },
        ],
        pagination: { page: 1, page_size: 50, total_items: 1, total_pages: 1 },
      });
    fixture.detectChanges();
    const table = host.querySelector<HTMLTableElement>('table')!;
    const cells = table.querySelectorAll<HTMLTableCellElement>('tbody td');
    expect(getComputedStyle(table).tableLayout).toBe('fixed');
    expect(cells[2].textContent).toBe(recipient);
    expect(cells[3].textContent).toBe(subject);
    expect(cells[5].textContent).toContain(lastError);
    for (const index of [0, 1, 4, 6]) {
      expect(getComputedStyle(cells[index]).whiteSpace).toBe('nowrap');
    }
    for (const index of [2, 3, 5]) {
      expect(getComputedStyle(cells[index]).overflowWrap).toBe('anywhere');
      expect(cells[index].scrollWidth).toBeLessThanOrEqual(cells[index].clientWidth + 1);
    }
    expect(
      cells[5].getBoundingClientRect().width / table.getBoundingClientRect().width,
    ).toBeCloseTo(0.22, 2);
    expect([...table.querySelectorAll('th')].every((th) => th.scope === 'col')).toBeTrue();
    const region = host.querySelector<HTMLElement>('.table-wrap')!;
    expect(region.tabIndex).toBe(0);
    expect(region.getAttribute('role')).toBe('region');
    expect(region.getAttribute('aria-label')).toBeTruthy();
    host.style.width = '375px';
    fixture.detectChanges();
    expect(region.scrollWidth).toBeGreaterThan(region.clientWidth);
    expect(region.getBoundingClientRect().width).toBeLessThanOrEqual(375);
    expect(host.scrollWidth).toBeLessThanOrEqual(375);
  });

  it('狀態篩選會回到第一頁，換頁時保留篩選條件', async () => {
    const fixture = TestBed.createComponent(NotificationsPage);
    fixture.detectChanges();
    const empty = {
      items: [],
      pagination: { page: 1, page_size: 50, total_items: 0, total_pages: 0 },
    };
    httpTesting.expectOne((r) => r.url === '/api/v1/notifications/logs').flush(empty);
    fixture.detectChanges();
    await fixture.whenStable();
    const host = fixture.nativeElement as HTMLElement;
    const select = host.querySelector<HTMLSelectElement>('#statusFilter')!;
    select.value = 'failed';
    select.dispatchEvent(new Event('change'));
    const filtered = httpTesting.expectOne((r) => r.url === '/api/v1/notifications/logs');
    expect(filtered.request.params.get('status')).toBe('failed');
    expect(filtered.request.params.get('page')).toBe('1');
    const entry = (id: number) => ({
      id,
      notif_type: 'test_mail',
      recipient: 'layout@example.test',
      subject: '合成分頁資料',
      status: 'failed',
      attempt_count: 3,
      last_error: '合成寄送錯誤',
      created_at: '2026-11-17T02:00:00Z',
    });
    filtered.flush({
      items: Array.from({ length: 50 }, (_, index) => entry(index + 1)),
      pagination: { page: 1, page_size: 50, total_items: 51, total_pages: 2 },
    });
    fixture.detectChanges();
    const next = [...host.querySelectorAll<HTMLButtonElement>('.pagination-btns button')].find(
      (button) => button.textContent?.trim() === '下一頁',
    )!;
    next.click();
    const pageTwo = httpTesting.expectOne((r) => r.url === '/api/v1/notifications/logs');
    expect(pageTwo.request.params.get('status')).toBe('failed');
    expect(pageTwo.request.params.get('page')).toBe('2');
    pageTwo.flush({
      items: [entry(51)],
      pagination: { page: 2, page_size: 50, total_items: 51, total_pages: 2 },
    });
    fixture.detectChanges();
    select.value = '';
    select.dispatchEvent(new Event('change'));
    const reset = httpTesting.expectOne((r) => r.url === '/api/v1/notifications/logs');
    expect(reset.request.params.has('status')).toBeFalse();
    expect(reset.request.params.get('page')).toBe('1');
    reset.flush(empty);
  });

  it('切換至去重狀態分頁應載入狀態並可呼叫重設', () => {
    const fixture = TestBed.createComponent(NotificationsPage);
    fixture.detectChanges();

    // 初始載入 logs
    httpTesting
      .expectOne((r) => r.url === '/api/v1/notifications/logs')
      .flush({
        items: [],
        pagination: { page: 1, page_size: 50, total_items: 0, total_pages: 0 },
      });
    fixture.detectChanges();

    // 切換至 states tab
    fixture.componentInstance.switchTab('states');
    fixture.detectChanges();

    const stateReq = httpTesting.expectOne((r) => r.url === '/api/v1/notifications/states');
    expect(stateReq.request.method).toBe('GET');
    stateReq.flush({
      items: [
        {
          id: 10,
          dedup_key: 'unreg|10.20.1.10|aa:bb:cc',
          notif_type: 'unregistered_digest',
          is_notified: true,
          notified_at: '2026-11-12T02:00:00Z',
          updated_at: '2026-11-12T02:00:00Z',
        },
      ],
      pagination: { page: 1, page_size: 50, total_items: 1, total_pages: 1 },
    });

    fixture.detectChanges();
    const compiled = fixture.nativeElement as HTMLElement;
    expect(compiled.textContent).toContain('unreg|10.20.1.10|aa:bb:cc');
    const table = compiled.querySelector<HTMLTableElement>('.states-table')!;
    expect(getComputedStyle(table).tableLayout).toBe('auto');
    expect(table.querySelectorAll('th').length).toBe(5);
    expect(table.querySelector('colgroup')).toBeNull();
    expect(getComputedStyle(table.querySelector<HTMLElement>('.wrap-cell')!).overflowWrap).toBe(
      'anywhere',
    );
    expect(getComputedStyle(table.querySelector<HTMLElement>('.time-cell')!).whiteSpace).toBe(
      'nowrap',
    );

    // 觸發重設
    fixture.componentInstance.resetState('unreg|10.20.1.10|aa:bb:cc');
    const resetReq = httpTesting.expectOne(
      '/api/v1/notifications/states/unreg%7C10.20.1.10%7Caa%3Abb%3Acc/reset',
    );
    expect(resetReq.request.method).toBe('POST');
    resetReq.flush(null, { status: 204, statusText: 'No Content' });

    // 重設後自動重新載入清單
    const reloadReq = httpTesting.expectOne((r) => r.url === '/api/v1/notifications/states');
    reloadReq.flush({
      items: [],
      pagination: { page: 1, page_size: 50, total_items: 0, total_pages: 0 },
    });
  });
});
