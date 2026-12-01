import { TestBed, ComponentFixture } from '@angular/core/testing';
import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Dialog } from '@angular/cdk/dialog';
import { Subject } from 'rxjs';
import { AuthService } from '../../core/auth.service';
import { SubnetsPage } from './subnets.page';

describe('網段管理的預覽與確認', () => {
  const base = '/api/v1/subnets';
  const item = base + '/8';
  const subnet = {
    id: 8,
    cidr: '192.0.2.0/24',
    state: 'managed',
    is_discovered: false,
    description: '管理網段',
    source_missing: false,
    ip_count: 10,
    online_count: 5,
    gateways: [],
    exclusions: [
      { id: 2, start_ip: '192.0.2.2', end_ip: '192.0.2.9', reason: 'dhcp', comment: '測試' },
    ],
  };
  let http: HttpTestingController;
  let fixture: ComponentFixture<SubnetsPage>;
  let confirm: Subject<boolean>;
  let open: jasmine.Spy;
  beforeEach(async () => {
    confirm = new Subject<boolean>();
    open = jasmine.createSpy('open').and.returnValue({ closed: confirm });
    await TestBed.configureTestingModule({
      imports: [SubnetsPage],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: AuthService, useValue: { isAdmin: () => true } },
        { provide: Dialog, useValue: { open } },
      ],
    }).compileComponents();
    fixture = TestBed.createComponent(SubnetsPage);
    http = TestBed.inject(HttpTestingController);
    fixture.detectChanges();
    http.expectOne(base).flush({ items: [subnet], pending_count: 0 });
    http.expectOne(base + '/undetermined').flush({ items: [] });
    fixture.detectChanges();
    click(subnet.cidr);
    http.expectOne(item).flush(subnet);
    fixture.detectChanges();
    await fixture.whenStable();
  });
  afterEach(() => http.verify());
  function click(text: string) {
    const buttons = (fixture.nativeElement as HTMLElement).querySelectorAll('button');
    const button = [...buttons].find((el) => el.textContent?.trim() === text);
    expect(button).withContext(text).toBeDefined();
    button!.click();
  }
  function input(name: string, value: string) {
    const el = (fixture.nativeElement as HTMLElement).querySelector<HTMLInputElement>(
      `input[name="${name}"]`,
    )!;
    el.value = value;
    el.dispatchEvent(new Event('input'));
  }
  function flushReload(detail: boolean) {
    if (detail) http.expectOne(item).flush(subnet);
    http.expectOne(base).flush({ items: [], pending_count: 0 });
    http.expectOne(base + '/undetermined').flush({ items: [] });
  }
  it('修改排除範圍先預覽並送出使用者確認的一份內容', async () => {
    click('修改排除範圍');
    fixture.detectChanges();
    await fixture.whenStable();
    input('endIp', '192.0.2.20');
    click('儲存排除範圍');
    const url = item + '/exclusions/2';
    const req = http.expectOne(url + '/preview');
    expect(req.request.body.end_ip).toBe('192.0.2.20');
    req.flush({
      requires_confirm: true,
      total_ip_records: 4,
      owned_ip_records: 1,
      preview_token: 'preview',
    });
    expect(open.calls.mostRecent().args[1].data.message).toContain('其中 1 筆已有擁有者');
    http.expectNone(url);
    input('endIp', '192.0.2.77');
    confirm.next(true);
    const put = http.expectOne({ method: 'PUT', url });
    expect(put.request.body).toEqual({ ...req.request.body, preview_token: 'preview' });
    put.flush(subnet.exclusions[0]);
    flushReload(true);
  });
  it('取消手動網段刪除時保留網段', () => {
    click('刪除手動網段');
    http.expectOne(item + '/delete/preview').flush({
      requires_confirm: true,
      total_ip_records: 3,
      owned_ip_records: 2,
      preview_token: 'preview',
    });
    confirm.next(false);
    http.expectNone({ method: 'DELETE', url: item });
  });
  it('縮小 CIDR 沒有刪除紀錄時能直接儲存', () => {
    input('cidr', '192.0.2.0/25');
    click('儲存網段');
    const preview = http.expectOne(item + '/cidr/preview');
    expect(preview.request.body.cidr).toBe('192.0.2.0/25');
    preview.flush({
      requires_confirm: false,
      total_ip_records: 0,
      owned_ip_records: 0,
      preview_token: '',
    });
    expect(open).not.toHaveBeenCalled();
    const put = http.expectOne({ method: 'PUT', url: item });
    expect(put.request.body.cidr).toBe('192.0.2.0/25');
    put.flush({});
    flushReload(true);
  });
});
