import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import type { components } from '../../core/api.types';
import { CampusTime } from '../../core/campus-time.service';
import { ConflictsPage } from './conflicts.page';

describe('衝突詳情的契約資料', () => {
  const url = '/api/v1/conflicts';
  const zone = 'America/Los_Angeles';
  const detail: components['schemas']['ConflictDetail'] = {
    id: 7,
    ip_record_id: 12,
    ip_address: '192.0.2.7',
    adopted_mac: '02:00:00:00:00:01',
    conflict_macs: ['02:00:00:00:00:01', '02:00:00:00:00:02'],
    status: 'resolved',
    resolution: 'adopt_new_release_reg',
    has_owner: false,
    first_detected_at: '2026-07-01T02:00:00Z',
    last_detected_at: '2026-07-02T02:00:00Z',
    resolved_at: '2026-07-03T02:00:00Z',
    resolved_by: 'ops-reviewer',
    note: '已確認設備歸屬',
    sources: [
      {
        mac_address: '02:00:00:00:00:02',
        switch_name: '測試交換器',
        vrf_name: '辦公室',
        if_name: 'Vlan12',
        first_seen_at: '2026-07-01T03:00:00Z',
        last_seen_at: '2026-07-02T03:00:00Z',
      },
    ],
  };
  let fixture: ComponentFixture<ConflictsPage>;
  let http: HttpTestingController;

  const root = () => fixture.nativeElement as HTMLElement;
  const campusTime = (iso: string) =>
    new Date(iso).toLocaleString('zh-TW', { timeZone: zone, hour12: false });

  function displayDetail(response: typeof detail): HTMLElement {
    fixture.detectChanges();
    http.expectOne(`${url}?page=1`).flush({
      items: [response],
      open_count: 0,
      pagination: { page: 1, page_size: 50, total_items: 1, total_pages: 1 },
    });
    fixture.detectChanges();
    root().querySelector<HTMLButtonElement>('tbody button')!.click();
    http.expectOne(`${url}/${response.id}`).flush(response);
    fixture.detectChanges();
    return root().querySelector('[role="dialog"]')!;
  }

  function field(sheet: HTMLElement, label: string): HTMLElement {
    const term = Array.from(sheet.querySelectorAll('dt')).find((dt) => dt.textContent === label);
    return term!.nextElementSibling as HTMLElement;
  }

  beforeEach(() => {
    TestBed.configureTestingModule({
      imports: [ConflictsPage],
      providers: [provideHttpClient(), provideHttpClientTesting()],
    });
    TestBed.inject(CampusTime).zone.set(zone);
    fixture = TestBed.createComponent(ConflictsPage);
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => http.verify());

  it('展示已解消衝突的摘要、裁決紀錄與園區時間，介面名稱和位址採等寬字族', () => {
    const sheet = displayDetail(detail);
    const region = root().querySelector<HTMLElement>('[role="region"][aria-label="衝突清單"]')!;
    expect(region.tabIndex).toBe(0);
    const button = region.querySelector<HTMLButtonElement>('tbody button')!;
    expect(button.textContent?.trim()).toBe(detail.ip_address);
    expect(button.hasAttribute('aria-label')).toBeFalse();
    expect(button.hasAttribute('aria-labelledby')).toBeFalse();
    expect(button.getAttribute('aria-description')).toBe('查看 192.0.2.7 的衝突詳情');

    expect(field(sheet, '狀態').textContent?.trim()).toBe('已解消');
    expect(field(sheet, '擁有者').textContent?.trim()).toBe('未登記');
    expect(field(sheet, '裁決方式').textContent?.trim()).toBe('改採信新的 MAC，並釋放登記');
    expect(field(sheet, '處理帳號').textContent?.trim()).toBe('ops-reviewer');
    expect(field(sheet, '處置說明').textContent?.trim()).toBe('已確認設備歸屬');
    expect(sheet.textContent).not.toContain('adopt_new_release_reg');

    const monoFields = {
      'IP 位址': detail.ip_address,
      '採信 MAC': detail.adopted_mac,
      '觀測到的 MAC': detail.conflict_macs.join(', '),
      首次發現: campusTime(detail.first_detected_at),
      最近發現: campusTime(detail.last_detected_at),
      解消時間: campusTime(detail.resolved_at!),
    };
    for (const [label, value] of Object.entries(monoFields)) {
      expect(field(sheet, label).textContent?.trim()).toBe(value);
      expect(field(sheet, label).classList.contains('font-mono')).toBeTrue();
    }
    const sourceValues = Array.from(sheet.querySelectorAll('.source-row .font-mono')).map((node) =>
      node.textContent?.trim(),
    );
    expect(sourceValues).toEqual([
      detail.sources[0].mac_address,
      detail.sources[0].if_name,
      campusTime(detail.sources[0].first_seen_at),
      campusTime(detail.sources[0].last_seen_at),
    ]);
  });

  it('尚未解消時呈現已作出的裁決與處理帳號，不把空時間顯示成日期', () => {
    const sheet = displayDetail({
      ...detail,
      status: 'in_progress',
      resolution: 'keep_adopted',
      resolved_at: null,
      note: '',
    });
    expect(field(sheet, '狀態').textContent?.trim()).toBe('處理中');
    expect(field(sheet, '裁決方式').textContent?.trim()).toBe('維持原本的採信 MAC');
    expect(field(sheet, '處理帳號').textContent?.trim()).toBe('ops-reviewer');
    expect(field(sheet, '解消時間').textContent?.trim()).toBe('—');
    expect(field(sheet, '處置說明').textContent?.trim()).toBe('—');
  });

  it('自動解消的方式與處理者以繁中顯示', () => {
    const sheet = displayDetail({ ...detail, resolution: 'auto_vanished', resolved_by: 'system' });
    expect(field(sheet, '裁決方式').textContent?.trim()).toBe('MAC 不一致已消失，系統自動解消');
    expect(field(sheet, '處理帳號').textContent?.trim()).toBe('系統');
  });
});
