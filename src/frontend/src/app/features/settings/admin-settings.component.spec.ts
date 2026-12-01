import { TestBed } from '@angular/core/testing';
import { provideHttpClient } from '@angular/common/http';
import { provideHttpClientTesting, HttpTestingController } from '@angular/common/http/testing';
import { AdminSettingsComponent } from './admin-settings.component';

describe('管理員設定', () => {
  it('由表單建立帳號、清除密碼、顯示停用結果及最後一位的錯誤', async () => {
    TestBed.configureTestingModule({
      imports: [AdminSettingsComponent],
      providers: [provideHttpClient(), provideHttpClientTesting()],
    });
    const fixture = TestBed.createComponent(AdminSettingsComponent);
    const http = TestBed.inject(HttpTestingController);
    const host = fixture.nativeElement as HTMLElement;
    const root = { id: 1, username: 'first', display_name: '第一位', enabled: true };
    const second = { id: 2, username: 'second', display_name: '第二位', enabled: true };
    fixture.detectChanges();
    http.expectOne('/api/v1/admins').flush({ items: [root] });
    fixture.detectChanges();
    await fixture.whenStable();
    const type = (name: string, value: string) => {
      const input = host.querySelector<HTMLInputElement>('input[name="' + name + '"]')!;
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    type('username', 'second');
    type('display_name', '第二位');
    type('password', 'FixturePassword43');
    host.querySelector('form')!.dispatchEvent(new Event('submit'));
    const create = http.expectOne({ url: '/api/v1/admins', method: 'POST' });
    expect(create.request.body).toEqual({
      username: 'second',
      display_name: '第二位',
      password: 'FixturePassword43',
    });
    create.flush({ message: '已建立' });
    http.expectOne('/api/v1/admins').flush({ items: [root, second] });
    fixture.detectChanges();
    await fixture.whenStable();
    expect(host.querySelector<HTMLInputElement>('[name=password]')!.value).toBe('');
    host.querySelector<HTMLButtonElement>('[aria-label="停用 second"]')!.click();
    const toggle = http.expectOne('/api/v1/admins/2/toggle');
    expect(toggle.request.body.enabled).toBeFalse();
    toggle.flush({ message: '已停用' });
    http.expectOne('/api/v1/admins').flush({ items: [root, { ...second, enabled: false }] });
    fixture.detectChanges();
    expect(host.textContent).toContain('已停用');
    host.querySelector<HTMLButtonElement>('[aria-label="停用 first"]')!.click();
    http
      .expectOne('/api/v1/admins/1/toggle')
      .flush(
        { message: '無法停用最後一位啟用中的系統管理員' },
        { status: 409, statusText: 'Conflict' },
      );
    fixture.detectChanges();
    expect(host.querySelector('[role=alert]')?.textContent).toContain('最後一位');
    http.verify();
  });
});
