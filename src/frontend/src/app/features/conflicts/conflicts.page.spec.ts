import { TestBed } from '@angular/core/testing';
import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ConflictsPage } from './conflicts.page';

describe('衝突清單', () => {
  it('可從第 51 筆開啟詳情並讀取各來源首末觀測時間', () => {
    TestBed.configureTestingModule({
      imports: [ConflictsPage],
      providers: [provideHttpClient(), provideHttpClientTesting()],
    });
    const http = TestBed.inject(HttpTestingController);
    const fx = TestBed.createComponent(ConflictsPage);
    const item = {
      id: 1,
      ip_address: '192.0.2.1',
      adopted_mac: '02:00:00:00:00:01',
      conflict_macs: [],
      status: 'open',
    };
    const pagination = { page: 1, page_size: 50, total_items: 51, total_pages: 2 };
    fx.detectChanges();
    http
      .expectOne((r) => r.params.get('page') === '1')
      .flush({ items: [item], open_count: 51, pagination });
    fx.detectChanges();
    (fx.nativeElement.querySelector('nav button:last-child') as HTMLButtonElement).click();
    const row = { ...item, id: 51, ip_address: '192.0.2.51' };
    http
      .expectOne((r) => r.params.get('page') === '2')
      .flush({ items: [row], open_count: 51, pagination: { ...pagination, page: 2 } });
    fx.detectChanges();
    (fx.nativeElement.querySelector('tbody button') as HTMLButtonElement).click();
    http.expectOne('/api/v1/conflicts/51').flush({
      ...row,
      sources: [
        {
          mac_address: item.adopted_mac,
          switch_name: 'SW',
          vrf_name: 'default',
          if_name: 'Vl10',
          first_seen_at: '2026-07-01T02:00:00Z',
          last_seen_at: '2026-07-02T02:00:00Z',
        },
      ],
    });
    fx.detectChanges();
    expect(fx.nativeElement.textContent).toContain('首次見到');
    expect(fx.nativeElement.textContent).toContain('最近見到');
    http.verify();
  });
});
