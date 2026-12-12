import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { NavigationEnd, provideRouter, Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { filter, firstValueFrom } from 'rxjs';
import { routes } from '../app.routes';
import { type ApiCurrentUser, AuthService } from './auth.service';

const ME_USER: ApiCurrentUser = {
  id: 2,
  username: 'alice',
  display_name: 'Alice',
  role: 'user',
  auth_source: 'ad',
};

const ME_ADMIN: ApiCurrentUser = {
  id: 1,
  username: 'admin',
  display_name: '系統管理員',
  role: 'admin',
  auth_source: 'local',
};

const ADMIN_PAGES = [
  {
    url: '/switches',
    selector: 'app-switches-page',
    reads: ['/api/v1/switches', '/api/v1/sync/status'],
  },
  {
    url: '/notifications',
    selector: 'app-notifications-page',
    reads: ['/api/v1/notifications/logs'],
  },
  { url: '/audit', selector: 'app-audit-page', reads: ['/api/v1/audit/logs'] },
  { url: '/settings', selector: 'app-settings-page', reads: [] },
];

const CAMPUS_READ = '/api/v1/settings/campus';
const WORKBENCH_READS = [
  CAMPUS_READ,
  '/api/v1/ip-records',
  '/api/v1/dashboard/stats',
  '/api/v1/subnets',
];

describe('正式路由的登入與權限', () => {
  let httpTesting: HttpTestingController;
  let router: Router;
  let harness: RouterTestingHarness;

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [provideHttpClient(), provideHttpClientTesting(), provideRouter(routes)],
    });
    httpTesting = TestBed.inject(HttpTestingController);
    router = TestBed.inject(Router);
    harness = await RouterTestingHarness.create();
  });

  afterEach(() => httpTesting.verify());

  async function openDirectly(url: string, user: ApiCurrentUser | null): Promise<void> {
    const navigation = harness.navigateByUrl(url);
    for (let i = 0; i < 50; i++) {
      const requests = httpTesting.match({ method: 'GET', url: '/api/v1/auth/me' });
      if (requests.length > 0) {
        expect(requests.length).toBe(1);
        for (const request of requests) {
          if (user) {
            request.flush(user);
          } else {
            request.flush(null, { status: 401, statusText: 'Unauthorized' });
          }
        }
        await navigation;
        return;
      }
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
    }
    throw new Error(`直接導覽至 ${url} 時未收到 GET /api/v1/auth/me`);
  }

  function expectPage(url: string, selector: string): void {
    expect(router.url).toBe(url);
    const root = harness.routeNativeElement;
    expect(!!root && (root.matches(selector) || !!root.querySelector(selector)))
      .withContext(`應呈現 ${selector}`)
      .toBeTrue();
  }

  function finishPageReads(...urls: string[]): void {
    // 頁面資料不是此測試的驗證範圍；只回應已知的唯讀請求，其他請求仍由 verify 檢查。
    const requests = httpTesting.match(
      (request) => request.method === 'GET' && urls.includes(request.url.split('?')[0]),
    );
    for (const request of requests) {
      request.flush(null, { status: 503, statusText: 'Service Unavailable' });
    }
  }

  it('未登入直接開啟網段頁後，可登入並回原網址與查詢字串', async () => {
    await openDirectly('/subnets?search=x', null);
    expectPage('/login?returnUrl=%2Fsubnets%3Fsearch%3Dx', 'app-login-page');
    await harness.fixture.whenStable();

    const form = harness.routeNativeElement!.querySelector('form')!;
    const username = form.querySelector<HTMLInputElement>('input[name="username"]')!;
    const password = form.querySelector<HTMLInputElement>('input[name="password"]')!;
    username.value = ME_USER.username;
    password.value = 'test-only-password';
    for (const input of [username, password]) {
      input.dispatchEvent(new Event('input', { bubbles: true }));
    }

    const landed = firstValueFrom(
      router.events.pipe(filter((event) => event instanceof NavigationEnd)),
    );
    form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    httpTesting
      .expectOne({ method: 'POST', url: '/api/v1/auth/login/org' })
      .flush({ user: ME_USER });
    await landed;
    harness.detectChanges();

    expectPage('/subnets?search=x', 'app-subnets-page');
    expect(TestBed.inject(AuthService).currentUser()?.role).toBe('user');
    finishPageReads(CAMPUS_READ, '/api/v1/subnets', '/api/v1/subnets/undetermined');
  });

  it('未登入直接開啟管理頁時應先登入，並保留原目的地', async () => {
    await openDirectly('/settings?tab=admins', null);
    expectPage('/login?returnUrl=%2Fsettings%3Ftab%3Dadmins', 'app-login-page');
  });

  it('未登入直接開啟改密碼頁時應返回登入頁，且不以改密碼頁為目的地', async () => {
    await openDirectly('/change-password', null);
    expectPage('/login?returnUrl=%2F', 'app-login-page');
  });

  it('需強制改密碼的管理員直接開啟管理頁時應先進入改密碼頁', async () => {
    await openDirectly('/switches', { ...ME_ADMIN, requires_password_change: true });
    expectPage('/change-password?returnUrl=%2Fswitches', 'app-change-password-page');
  });

  for (const { url, selector, reads } of ADMIN_PAGES) {
    it(`一般使用者直接開啟 ${url} 時應轉往工作臺`, async () => {
      await openDirectly(url, ME_USER);
      expectPage('/', 'app-workbench-page');
      expect(harness.routeNativeElement?.querySelector(selector)).toBeNull();
      finishPageReads(...WORKBENCH_READS);
    });

    it(`系統管理員可直接開啟 ${url}`, async () => {
      await openDirectly(url, ME_ADMIN);
      expectPage(url, selector);
      finishPageReads(CAMPUS_READ, ...reads);
    });
  }

  it('系統管理員也無法直接開啟已退役的 /showcase', async () => {
    await openDirectly('/showcase', ME_ADMIN);
    expectPage('/', 'app-workbench-page');
    expect(harness.routeNativeElement?.querySelector('app-showcase-page')).toBeNull();
    finishPageReads(...WORKBENCH_READS, '/api/v1/settings/wizard');
  });
});
