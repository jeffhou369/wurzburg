import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { firstValueFrom } from 'rxjs';
import { appConfig } from '../app.config';
import { ToastService } from '../shared/components/toast.service';
import { AuthService, type ApiCurrentUser } from './auth.service';
import { CAMPUS_SETTINGS_URL } from './campus-state.service';
import { CampusTime } from './campus-time.service';
import { SHELL_TEXT } from './i18n/shell.i18n';
import { MOCK_DASHBOARD_SUMMARY } from './mock-api';
import { SidebarBadgesService } from './sidebar-badges.service';

const ADMIN: ApiCurrentUser = {
  id: 1,
  username: 'admin',
  display_name: '系統管理員',
  role: 'admin',
  auth_source: 'local',
};
const CAMPUS = {
  campus_name: '原有園區',
  timezone: 'UTC',
  public_base_url: 'https://original.example.com',
};
const PAGINATION = { page: 1, page_size: 50, total_items: 0, total_pages: 0 };
const SUBNETS = '/api/v1/subnets';
const CONFLICTS = '/api/v1/conflicts';

describe('正式側欄導覽同步', () => {
  let harness: RouterTestingHarness;
  let http: HttpTestingController;
  let auth: AuthService;
  let badges: SidebarBadgesService;
  let originalTitle: string;

  beforeEach(async () => {
    originalTitle = document.title;
    TestBed.configureTestingModule({
      providers: [...appConfig.providers, provideHttpClientTesting()],
    });
    http = TestBed.inject(HttpTestingController);
    auth = TestBed.inject(AuthService);
    badges = TestBed.inject(SidebarBadgesService);
    harness = await RouterTestingHarness.create();
  });

  afterEach(() => {
    document.title = originalTitle;
    http.verify();
  });

  const get = (url: string) =>
    http.expectOne((r) => r.method === 'GET' && r.url.split('?')[0] === url);
  const root = () => harness.routeNativeElement!;

  async function restoreAndOpen(url: string, user: ApiCurrentUser | null = ADMIN): Promise<void> {
    const navigation = harness.navigateByUrl(url);
    for (let i = 0; i < 50; i++) {
      const reads = http.match({ method: 'GET', url: '/api/v1/auth/me' });
      if (reads.length > 0) {
        expect(reads.length).toBe(1);
        for (const read of reads) {
          if (user) read.flush(user);
          else read.flush(null, { status: 401, statusText: 'Unauthorized' });
        }
        await navigation;
        return;
      }
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
    }
    throw new Error(`直接導覽至 ${url} 時未收到工作階段還原請求`);
  }

  function finishAudit(): void {
    get('/api/v1/audit/logs').flush({ items: [], pagination: PAGINATION });
  }

  function renderSidebar(): void {
    harness.detectChanges();
    if (!root().querySelector('.sidebar')) {
      root().querySelector<HTMLButtonElement>('.mobile-menu-toggle')!.click();
      harness.detectChanges();
    }
  }

  const input = (id: string) => root().querySelector<HTMLInputElement>(`#${id}`)!;
  function type(id: string, value: string): void {
    input(id).value = value;
    input(id).dispatchEvent(new Event('input', { bubbles: true }));
  }

  async function renderFields(): Promise<void> {
    harness.detectChanges();
    await harness.fixture.whenStable();
    harness.detectChanges();
  }

  function finishBadgeReads(): void {
    get(SUBNETS).flush({ pending_count: 0 });
    get(CONFLICTS).flush({ open_count: 0 });
  }

  it('直接進入管理頁會初始化兩個徽章，側欄讀到的是總數而非清單長度', async () => {
    await restoreAndOpen('/audit');
    finishAudit();
    get(CAMPUS_SETTINGS_URL).flush(CAMPUS);
    get(SUBNETS).flush({ pending_count: 128, items: [] });
    get(CONFLICTS).flush({ open_count: 7, items: [] });

    renderSidebar();
    expect(root().querySelector('a[href="/subnets"]')?.getAttribute('aria-label')).toBe(
      '網段，待檢視 128 筆',
    );
    expect(root().querySelector('a[href="/conflicts"]')?.getAttribute('aria-label')).toBe(
      '衝突，未處理 7 筆',
    );
  });

  it('未登入而被導往登入頁時不讀取側欄資料', async () => {
    await restoreAndOpen('/audit', null);
    expect(TestBed.inject(Router).url).toBe('/login?returnUrl=%2Faudit');
    expect(badges.pendingSubnetsCount()).toBe(0);
    expect(badges.openConflictsCount()).toBe(0);
    // verify 會拒絕工作階段還原以外的任何請求。
  });

  it('頁面接手計數時不重複讀取，離開後取消該頁仍在等待的計數', async () => {
    await restoreAndOpen('/audit');
    finishAudit();
    const campus = get(CAMPUS_SETTINGS_URL);
    const auditSubnets = get(SUBNETS);
    const auditConflicts = get(CONFLICTS);

    await harness.navigateByUrl('/subnets');
    expect(auditSubnets.cancelled).toBeTrue();
    expect(auditConflicts.cancelled).toBeTrue();
    const pageSubnets = get(SUBNETS);
    expect(pageSubnets.request.params.has('state')).toBeFalse();
    const subnetConflicts = get(CONFLICTS);
    get('/api/v1/subnets/undetermined').flush({ items: [] });

    await harness.navigateByUrl('/conflicts');
    expect(pageSubnets.cancelled).toBeTrue();
    expect(subnetConflicts.cancelled).toBeTrue();
    get(SUBNETS).flush({ pending_count: 4 });
    expect(badges.pendingSubnetsCount()).toBe(4);
    const pageConflicts = get(CONFLICTS);
    expect(pageConflicts.request.params.get('page')).toBe('1');

    await harness.navigateByUrl('/');
    expect(pageConflicts.cancelled).toBeTrue();
    http.expectNone((r) => r.url === CONFLICTS || r.url === CAMPUS_SETTINGS_URL);
    campus.flush(CAMPUS);
    get(SUBNETS).flush({ pending_count: 5, items: [] });
    get('/api/v1/dashboard/stats').flush({ ...MOCK_DASHBOARD_SUMMARY, open_conflicts_count: 3 });
    get('/api/v1/ip-records').flush({ items: [], pagination: PAGINATION });
    get('/api/v1/settings/wizard').flush({
      completed: true,
      current_step: 5,
      unfinished_items: [],
    });
    expect(badges.pendingSubnetsCount()).toBe(5);
    expect(badges.openConflictsCount()).toBe(3);
  });

  it('登出後清空徽章、取消舊工作階段的請求，新帳號重新初始化', async () => {
    await restoreAndOpen('/audit');
    finishAudit();
    const oldCampus = get(CAMPUS_SETTINGS_URL);
    get(SUBNETS).flush({ pending_count: 8 });
    const oldConflicts = get(CONFLICTS);
    expect(badges.pendingSubnetsCount()).toBe(8);

    const logout = firstValueFrom(auth.logout());
    http.expectOne({ method: 'POST', url: '/api/v1/auth/logout' }).flush(null);
    await logout;
    await harness.navigateByUrl('/login');
    expect(oldCampus.cancelled).toBeTrue();
    expect(oldConflicts.cancelled).toBeTrue();
    expect(badges.pendingSubnetsCount()).toBe(0);
    expect(badges.openConflictsCount()).toBe(0);

    await restoreAndOpen('/audit', { ...ADMIN, id: 2, username: 'another-admin' });
    finishAudit();
    get(CAMPUS_SETTINGS_URL).flush(CAMPUS);
    get(SUBNETS).flush({ pending_count: 2 });
    get(CONFLICTS).flush({ open_count: 6 });
    expect(badges.pendingSubnetsCount()).toBe(2);
    expect(badges.openConflictsCount()).toBe(6);
  });

  it('慢速園區 GET 保留已編輯的草稿，只填入未編輯的欄位', async () => {
    await restoreAndOpen('/settings');
    finishBadgeReads();
    const initial = get(CAMPUS_SETTINGS_URL);
    await renderFields();
    type('campusName', '草稿園區');
    type('publicBaseUrl', 'https://draft.example.com');
    initial.flush(CAMPUS);
    await renderFields();

    expect(input('campusName').value).toBe('草稿園區');
    expect(input('timezone').value).toBe(CAMPUS.timezone);
    expect(input('publicBaseUrl').value).toBe('https://draft.example.com');
  });

  it('先完成 PUT 時，舊 GET 不得回寫表單、側欄、分頁標題或時區', async () => {
    spyOn(TestBed.inject(ToastService), 'show');
    await restoreAndOpen('/settings');
    finishBadgeReads();
    const initial = get(CAMPUS_SETTINGS_URL);
    await renderFields();
    type('campusName', '新園區');
    type('timezone', 'Asia/Tokyo');
    root()
      .querySelector('form')!
      .dispatchEvent(new Event('submit', { cancelable: true }));
    const save = http.expectOne({ method: 'PUT', url: CAMPUS_SETTINGS_URL });
    expect(save.request.body).toEqual({ campus_name: '新園區', timezone: 'Asia/Tokyo' });
    save.flush({ ...save.request.body, public_base_url: 'https://saved.example.com' });
    initial.flush(CAMPUS);
    await renderFields();
    renderSidebar();

    expect(input('campusName').value).toBe('新園區');
    expect(input('timezone').value).toBe('Asia/Tokyo');
    expect(input('publicBaseUrl').value).toBe('https://saved.example.com');
    expect(root().querySelector('.brand-name')?.textContent?.trim()).toBe('新園區');
    expect(document.title).toBe(SHELL_TEXT.documentTitle('新園區'));
    expect(TestBed.inject(CampusTime).zone()).toBe('Asia/Tokyo');
  });
});
