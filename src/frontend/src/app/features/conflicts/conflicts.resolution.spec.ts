import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { AuthService } from '../../core/auth.service';
import { ToastService } from '../../shared/components/toast.service';
import { ConflictsPage } from './conflicts.page';

describe('衝突裁決的請求內容', () => {
  const collection = '/api/v1/conflicts';
  const detailUrl = `${collection}/7`;
  const originalMac = '02:00:00:00:00:01';
  const defaultMac = '02:00:00:00:00:02';
  const chosenMac = '02:00:00:00:00:03';
  const note = '已確認設備歸屬';
  const item = {
    id: 7,
    ip_record_id: 12,
    ip_address: '192.0.2.7',
    adopted_mac: originalMac,
    conflict_macs: [originalMac, defaultMac, chosenMac],
    status: 'open',
    has_owner: true,
    first_detected_at: '2026-07-01T02:00:00Z',
    last_detected_at: '2026-07-02T02:00:00Z',
  };
  const detail = { ...item, sources: [] };
  let fixture: ComponentFixture<ConflictsPage>;
  let http: HttpTestingController;

  const root = () => fixture.nativeElement as HTMLElement;

  async function renderForm(): Promise<void> {
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
  }

  function flushList(open: boolean): void {
    http.expectOne({ method: 'GET', url: `${collection}?page=1` }).flush({
      items: open ? [item] : [],
      open_count: open ? 1 : 0,
      pagination: { page: 1, page_size: 50, total_items: open ? 1 : 0, total_pages: 1 },
    });
  }

  function selectResolution(resolution: string): void {
    const radio = root().querySelector<HTMLInputElement>(
      `input[name="resolution"][value="${resolution}"]`,
    )!;
    radio.click();
  }

  function expectSubmission(expected: { resolution: string; note: string; adopted_mac?: string }) {
    root().querySelector('form')!.dispatchEvent(new Event('submit'));
    const post = http.expectOne({ method: 'POST', url: `${detailUrl}/resolve` });
    expect(post.request.headers.get('X-Requested-With')).toBe('XMLHttpRequest');
    expect(JSON.parse(post.request.serializeBody() as string)).toEqual(expected);
    post.flush({ ...detail, status: 'resolved' });
    flushList(false);
  }

  beforeEach(async () => {
    await TestBed.configureTestingModule({
      imports: [ConflictsPage],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: AuthService, useValue: { isAdmin: () => true } },
        { provide: ToastService, useValue: { show: jasmine.createSpy('show') } },
      ],
    }).compileComponents();
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(ConflictsPage);
    fixture.detectChanges();
    flushList(true);
    fixture.detectChanges();
    root().querySelector<HTMLButtonElement>('tbody button')!.click();
    http.expectOne({ method: 'GET', url: detailUrl }).flush(detail);
    await renderForm();

    const mac = root().querySelector<HTMLSelectElement>('#adoptedMacSelect')!;
    expect(mac.value).toBe(defaultMac);
    mac.value = chosenMac;
    mac.dispatchEvent(new Event('change'));
    const noteField = root().querySelector<HTMLTextAreaElement>('#resolveNote')!;
    noteField.value = note;
    noteField.dispatchEvent(new Event('input'));
  });

  afterEach(() => http.verify());

  it('選過新 MAC 後改為維持原採信時，省略 adopted_mac 並保留備註', async () => {
    selectResolution('keep_adopted');
    await renderForm();
    expect(root().querySelector('#adoptedMacSelect')).toBeNull();
    expectSubmission({ resolution: 'keep_adopted', note });
  });

  for (const resolution of ['adopt_new_keep_reg', 'adopt_new_release_reg']) {
    it(`${resolution} 送出選定的新 MAC 與備註`, async () => {
      selectResolution(resolution);
      await renderForm();
      expectSubmission({ resolution, adopted_mac: chosenMac, note });
    });
  }
});
