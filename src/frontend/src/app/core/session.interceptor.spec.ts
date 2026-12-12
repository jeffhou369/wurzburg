import { Dialog } from '@angular/cdk/dialog';
import {
  HttpClient,
  HttpErrorResponse,
  provideHttpClient,
  withInterceptors,
} from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { AuthRedirectService } from './auth-redirect.service';
import { AuthService } from './auth.service';
import { sessionInterceptor } from './session.interceptor';

@Component({ standalone: true, template: '' })
class StubPage {}

describe('全域工作階段攔截器', () => {
  let http: HttpClient;
  let httpTesting: HttpTestingController;
  let auth: AuthService;
  let router: Router;

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(withInterceptors([sessionInterceptor])),
        provideHttpClientTesting(),
        { provide: Dialog, useValue: { closeAll: jasmine.createSpy('closeAll') } },
        provideRouter([
          { path: 'login', component: StubPage },
          { path: 'subnets', component: StubPage },
        ]),
      ],
    });
    http = TestBed.inject(HttpClient);
    httpTesting = TestBed.inject(HttpTestingController);
    auth = TestBed.inject(AuthService);
    router = TestBed.inject(Router);
    auth.currentUser.set({
      id: '1',
      username: 'operator',
      displayName: '系統管理員',
      role: 'admin',
      authSource: 'local',
      requiresPasswordChange: false,
    });
  });

  afterEach(() => httpTesting.verify());

  it('收到 401 時立即清除登入狀態、保留原頁並將錯誤交還呼叫端', async () => {
    const harness = await RouterTestingHarness.create('/subnets?search=x');
    const navigate = spyOn(router, 'navigateByUrl').and.callThrough();
    const onError = jasmine.createSpy<(error: HttpErrorResponse) => void>('onError');
    http.get('/api/v1/subnets').subscribe({ error: onError });
    http.get('/api/v1/settings/campus').subscribe({ error: onError });
    for (const url of ['/api/v1/subnets', '/api/v1/settings/campus']) {
      httpTesting.expectOne(url).flush(null, { status: 401, statusText: 'Unauthorized' });
    }

    expect(auth.currentUser()).toBeNull();
    expect(onError.calls.allArgs().map(([error]) => error.status)).toEqual([401, 401]);
    expect(TestBed.inject(Dialog).closeAll).toHaveBeenCalledTimes(1);
    expect(navigate).toHaveBeenCalledTimes(1);
    await navigate.calls.mostRecent().returnValue;
    harness.detectChanges();
    expect(router.url).toBe('/login?returnUrl=%2Fsubnets%3Fsearch%3Dx');
  });

  for (const mode of ['local', 'org']) {
    it(`登入端點 ${mode} 回 401 時只把錯誤交還登入頁`, async () => {
      await RouterTestingHarness.create('/login?returnUrl=%2Fsubnets');
      const navigate = spyOn(router, 'navigateByUrl').and.callThrough();
      const onError = jasmine.createSpy('onError');
      const url = `/api/v1/auth/login/${mode}`;
      http.post(url, {}).subscribe({ error: onError });
      httpTesting.expectOne(url).flush(null, { status: 401, statusText: 'Unauthorized' });

      expect(onError).toHaveBeenCalled();
      expect(auth.isAuthenticated()).toBeTrue();
      expect(navigate).not.toHaveBeenCalled();
    });
  }

  it('登入後查詢設定精靈收到 401 時保留登入頁與原目的地', async () => {
    await RouterTestingHarness.create('/login?returnUrl=%2Fswitches');
    const navigate = spyOn(router, 'navigateByUrl').and.callThrough();
    TestBed.inject(AuthRedirectService).navigateAfterAuth(auth.currentUser()!, '/switches');
    httpTesting
      .expectOne('/api/v1/settings/wizard')
      .flush(null, { status: 401, statusText: 'Unauthorized' });

    expect(auth.currentUser()).toBeNull();
    expect(navigate).not.toHaveBeenCalled();
    expect(router.url).toBe('/login?returnUrl=%2Fswitches');
  });

  it('403 不應清除工作階段或導向登入頁', async () => {
    await RouterTestingHarness.create('/subnets');
    const navigate = spyOn(router, 'navigateByUrl').and.callThrough();
    const onError = jasmine.createSpy('onError');
    http.get('/api/v1/settings/campus').subscribe({ error: onError });
    httpTesting
      .expectOne('/api/v1/settings/campus')
      .flush(null, { status: 403, statusText: 'Forbidden' });

    expect(onError).toHaveBeenCalled();
    expect(auth.isAuthenticated()).toBeTrue();
    expect(navigate).not.toHaveBeenCalled();
  });
});
