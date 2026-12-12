import { Injectable, signal } from '@angular/core';
import { SHELL_TEXT } from './i18n/shell.i18n';

/**
 * 共享園區顯示名稱狀態：供外殼側欄、園區設定與初始設定精靈即時同步，
 * 更新園區名稱時無需重新載入整頁即可同步刷新側欄標題與分頁標題。
 */
@Injectable({ providedIn: 'root' })
export class CampusStateService {
  readonly campusName = signal<string>(SHELL_TEXT.appName);

  setCampusName(name?: string | null): void {
    const trimmed = name?.trim();
    if (!trimmed) return;
    this.campusName.set(trimmed);
    if (typeof document !== 'undefined') {
      document.title = SHELL_TEXT.documentTitle(trimmed);
    }
  }
}
