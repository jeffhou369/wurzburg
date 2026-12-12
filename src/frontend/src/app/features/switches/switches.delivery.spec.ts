import { Dialog } from '@angular/cdk/dialog';
import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed, fakeAsync, tick } from '@angular/core/testing';
import { Subject } from 'rxjs';
import type { components } from '../../core/api.types';
import { ToastService } from '../../shared/components/toast.service';
import { SwitchesPage } from './switches.page';

describe('交換器頁的同步與錯誤回饋', () => {
  const switchesUrl = '/api/v1/switches';
  const statusUrl = '/api/v1/sync/status';
  const triggerUrl = '/api/v1/sync/trigger';
  const sw: components['schemas']['Switch'] = {
    id: 2,
    name: '核心交換器',
    mgmt_ip: '192.0.2.1',
    platform: 'ios-xe',
    snmp_version: 'v3',
    snmp_port: 161,
    timeout_ms: 3000,
    enabled: true,
    role_label: '測試',
    vrf_configs: [
      {
        id: 4,
        switch_id: 2,
        vrf_name: '辦公室',
        is_default: false,
        enabled: true,
        last_status: 'failed',
        last_error_class: 'timeout',
        last_error_summary: 'SNMP 請求逾時',
        has_credential: true,
      },
    ],
  };
  let fixture: ComponentFixture<SwitchesPage>;
  let http: HttpTestingController;
  let toast: jasmine.Spy;
  let confirmation: Subject<boolean>;

  const root = () => fixture.nativeElement as HTMLElement;
  const status = (
    in_progress: boolean,
    round_incomplete = false,
  ): components['schemas']['SyncStatus'] => ({
    in_progress,
    round_incomplete,
    last_sync_at: null,
    last_sync_success: false,
  });

  function loadPage(items: components['schemas']['Switch'][] = []): void {
    fixture.detectChanges();
    http.expectOne({ method: 'GET', url: switchesUrl }).flush({ items });
    http.expectOne({ method: 'GET', url: statusUrl }).flush(status(false));
    fixture.detectChanges();
  }

  beforeEach(() => {
    toast = jasmine.createSpy('show');
    confirmation = new Subject<boolean>();
    TestBed.configureTestingModule({
      imports: [SwitchesPage],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: ToastService, useValue: { show: toast } },
        { provide: Dialog, useValue: { open: () => ({ closed: confirmation }) } },
      ],
    });
    fixture = TestBed.createComponent(SwitchesPage);
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => http.verify());

  it('防止重複觸發與重疊查詢；收到完成狀態後只重載一次', fakeAsync(() => {
    loadPage();
    const page = fixture.componentInstance;
    const button = root().querySelector<HTMLButtonElement>('.header-actions button')!;
    button.click();
    page.triggerSync();
    const trigger = http.expectOne({ method: 'POST', url: triggerUrl });
    fixture.detectChanges();
    expect(button.disabled).toBeTrue();
    trigger.flush({ message: '已觸發立即同步' });

    const first = http.expectOne({ method: 'GET', url: statusUrl });
    tick(2000);
    page.loadSyncStatus();
    page.triggerSync();
    http.expectNone(statusUrl);
    http.expectNone(triggerUrl);
    first.flush(status(true));
    fixture.detectChanges();
    expect(root().querySelector('.header-actions .status-online')!.textContent).toContain('同步中');
    tick(999);
    http.expectNone(statusUrl);
    tick(1);
    http.expectOne({ method: 'GET', url: statusUrl }).flush(status(false, true));
    http.expectOne({ method: 'GET', url: switchesUrl }).flush({ items: [] });
    fixture.detectChanges();
    expect(button.disabled).toBeFalse();
    expect(root().querySelector('.header-actions .status-online')).toBeNull();
    expect(root().textContent).toContain('本輪未完成');
    tick(2000);
    http.expectNone(statusUrl);
    http.expectNone(switchesUrl);
  }));

  it('銷毀頁面時中止初始狀態與交換器清單查詢', fakeAsync(() => {
    fixture.detectChanges();
    const initial = http.expectOne(statusUrl);
    const cards = http.expectOne(switchesUrl);
    fixture.componentInstance.triggerSync();
    http.expectNone(triggerUrl);
    fixture.destroy();
    expect(initial.cancelled).toBeTrue();
    expect(cards.cancelled).toBeTrue();
    tick(2000);
    http.expectNone(statusUrl);
  }));

  it('銷毀頁面時中止未回應的同步觸發，不顯示 toast 或開始追蹤', fakeAsync(() => {
    loadPage();
    fixture.componentInstance.triggerSync();
    const trigger = http.expectOne({ method: 'POST', url: triggerUrl });
    fixture.destroy();
    expect(trigger.cancelled).toBeTrue();
    tick(2000);
    http.expectNone(statusUrl);
    expect(toast).not.toHaveBeenCalled();
  }));

  it('進入頁面時會追蹤已在執行的同步，銷毀時取消等待中的計時器', fakeAsync(
    () => {
      fixture.detectChanges();
      http.expectOne(switchesUrl).flush({ items: [] });
      http.expectOne(statusUrl).flush(status(true));
      tick(1000);
      http.expectOne(statusUrl).flush(status(true));
      fixture.destroy();
      // 處理即時工作，不快轉到下一次輪詢；若計時器未取消，fakeAsync 會報錯。
      tick(0);
      http.expectNone(statusUrl);
      http.expectNone(switchesUrl);
    },
    { flush: false },
  ));

  it('銷毀頁面時中止輪詢中的查詢，不讓回覆排入下一次查詢', fakeAsync(() => {
    loadPage();
    fixture.componentInstance.triggerSync();
    http.expectOne(triggerUrl).flush({ message: '已觸發立即同步' });
    http.expectOne(statusUrl).flush(status(true));
    tick(1000);
    const poll = http.expectOne(statusUrl);
    fixture.destroy();
    expect(poll.cancelled).toBeTrue();
    tick(2000);
    http.expectNone(statusUrl);
    http.expectNone(switchesUrl);
  }));

  it('讀取錯誤用繁中呈現，並同步更新展開按鈕名稱、狀態及受控內容', () => {
    loadPage([sw]);
    expect(root().textContent).toContain('失敗：讀取逾時');
    expect(root().textContent).not.toContain('timeout');
    const button = root().querySelector<HTMLButtonElement>('[aria-controls="vrf-error-4"]')!;
    const detail = root().querySelector<HTMLElement>('#vrf-error-4')!;
    expect(button.getAttribute('aria-label')).toBe('展開 核心交換器 · 辦公室 的讀取錯誤詳情');
    expect(button.getAttribute('aria-expanded')).toBe('false');
    expect(detail.hidden).toBeTrue();
    button.click();
    fixture.detectChanges();
    expect(button.getAttribute('aria-label')).toBe('收合 核心交換器 · 辦公室 的讀取錯誤詳情');
    expect(button.getAttribute('aria-expanded')).toBe('true');
    expect(detail.hidden).toBeFalse();
    expect(detail.textContent).toContain('SNMP 請求逾時');
    button.click();
    fixture.detectChanges();
    expect(button.getAttribute('aria-expanded')).toBe('false');
    expect(detail.hidden).toBeTrue();
  });

  it('交換器刪除失敗時顯示交換器名稱及 API 原因，不重載清單', () => {
    loadPage([sw]);
    root().querySelector<HTMLButtonElement>('button[aria-label="刪除交換器"]')!.click();
    confirmation.next(true);
    confirmation.complete();
    http
      .expectOne({ method: 'DELETE', url: `${switchesUrl}/2` })
      .flush(
        { code: 'not_found', message: '找不到交換器' },
        { status: 404, statusText: 'Not Found' },
      );
    expect(toast).toHaveBeenCalledOnceWith(
      '刪除交換器「核心交換器」失敗',
      'danger',
      '找不到交換器',
    );
    http.expectNone(switchesUrl);
  });

  it('刪除 VRF 讀取設定時若沒有 API 原因，提供繁中後續步驟', () => {
    loadPage([sw]);
    root().querySelector<HTMLButtonElement>('button[aria-label="刪除 VRF 設定"]')!.click();
    http
      .expectOne({ method: 'DELETE', url: `${switchesUrl}/2/vrfs/4` })
      .flush(null, { status: 503, statusText: 'Service Unavailable' });
    expect(toast).toHaveBeenCalledOnceWith(
      '刪除 VRF 讀取設定失敗',
      'danger',
      '無法確認刪除結果，請重新整理清單後再試。',
    );
    http.expectNone(switchesUrl);
  });
});
