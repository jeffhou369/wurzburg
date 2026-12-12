import { HttpClient, HttpEvent } from '@angular/common/http';
import { Injectable, inject, signal } from '@angular/core';
import { Observable, filter, finalize, shareReplay, takeWhile, tap } from 'rxjs';
import type { components } from './api.types';
import { AuthService, type CurrentUser } from './auth.service';
import { CampusTime } from './campus-time.service';
import { SHELL_TEXT } from './i18n/shell.i18n';

export const CAMPUS_SETTINGS_URL = '/api/v1/settings/campus';
export type CampusSettings = components['schemas']['CampusSettings'];

/** 共享園區名稱與時區；舊的讀取結果不得覆蓋已儲存的設定。 */
@Injectable({ providedIn: 'root' })
export class CampusStateService {
  private readonly http = inject(HttpClient);
  private readonly auth = inject(AuthService);
  private readonly campusTime = inject(CampusTime);
  private revision = 0;
  private pendingRead?: {
    user: CurrentUser | null;
    revision: number;
    events: Observable<HttpEvent<unknown>>;
  };
  readonly campusName = signal<string>(SHELL_TEXT.appName);

  read(): Observable<CampusSettings> {
    const user = this.auth.currentUser();
    const revision = this.revision;
    return this.http.get<CampusSettings>(CAMPUS_SETTINGS_URL).pipe(
      filter(() => this.auth.currentUser() === user && this.revision === revision),
      tap((settings) => this.apply(settings)),
    );
  }

  /** 共用同一工作階段尚未結束的 GET，不快取已完成的回覆。 */
  shareRead(send: () => Observable<HttpEvent<unknown>>): Observable<HttpEvent<unknown>> {
    const user = this.auth.currentUser();
    const revision = this.revision;
    const pending = this.pendingRead;
    if (pending && pending.user === user && pending.revision === revision) {
      return pending.events;
    }
    const events: Observable<HttpEvent<unknown>> = send().pipe(
      takeWhile(() => this.revision === revision),
      finalize(() => {
        if (this.pendingRead?.events === events) this.pendingRead = undefined;
      }),
      shareReplay({ bufferSize: 1, refCount: true }),
    );
    this.pendingRead = { user, revision, events };
    return events;
  }

  applySaved(settings: CampusSettings): void {
    this.setCampusName(settings.campus_name);
    if (settings.timezone) this.campusTime.zone.set(settings.timezone);
  }

  /** 設定精靈儲存後也會經由此入口更新名稱。 */
  setCampusName(name?: string | null): void {
    this.revision++;
    this.updateName(name);
  }

  private apply(settings: CampusSettings): void {
    if (settings.timezone) this.campusTime.zone.set(settings.timezone);
    this.updateName(settings.campus_name);
  }

  private updateName(name?: string | null): void {
    const trimmed = name?.trim();
    if (!trimmed) return;
    this.campusName.set(trimmed);
    if (typeof document !== 'undefined') {
      document.title = SHELL_TEXT.documentTitle(trimmed);
    }
  }
}
