import { expect, type Page } from '@playwright/test';

// 使用既有管理員工作階段，驗證帳號變更確實寫入後端。
export async function verifyAdminSettings(page: Page): Promise<void> {
  await page.goto('/settings');
  await page.getByRole('tab', { name: '管理員帳號' }).click();
  const settings = page.locator('app-admin-settings');
  const username = 'browser-secondary-manager';
  await settings.getByLabel('帳號', { exact: true }).fill(username);
  await settings.getByLabel('顯示名稱', { exact: true }).fill('管理流程測試');
  const password = settings.getByLabel('密碼', { exact: true });
  await password.fill('BrowserManagerPass#43');
  await settings.getByRole('button', { name: '建立管理員' }).click();
  await expect(password).toHaveValue('');
  await settings.getByRole('button', { name: '停用 ' + username, exact: true }).click();
  await page.getByRole('button', { name: '啟用 ' + username, exact: true }).waitFor();
  await page.reload();
  await page.getByRole('tab', { name: '管理員帳號' }).click();
  await expect(settings.getByRole('row').filter({ hasText: username })).toContainText('已停用');
}
