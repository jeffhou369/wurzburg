import { HttpClient, type HttpInterceptorFn } from '@angular/common/http';
import { DestroyRef, Injectable, inject, signal } from '@angular/core';
import { takeUntilDestroyed, toObservable } from '@angular/core/rxjs-interop';
import { NavigationEnd, Router } from '@angular/router';
import {
  EMPTY,
  type Observable,
  catchError,
  dematerialize,
  distinctUntilChanged,
  filter,
  map,
  materialize,
  merge,
  switchMap,
  takeUntil,
  tap,
} from 'rxjs';
import { AuthService } from './auth.service';
import { CAMPUS_SETTINGS_URL, CampusStateService } from './campus-state.service';

const SUBNETS_URL = '/api/v1/subnets';
const CONFLICTS_URL = '/api/v1/conflicts';
const STATS_URL = '/api/v1/dashboard/stats';

// 正式路由只有外殼底下有子頁；登入與改密碼頁不在外殼內。
function shellPage(router: Router): string | undefined {
  return router.routerState.snapshot.root.firstChild?.firstChild?.routeConfig?.path;
}

@Injectable({ providedIn: 'root' })
export class SidebarBadgesService {
  readonly pendingSubnetsCount = signal<number>(0);
  readonly openConflictsCount = signal<number>(0);
}

/** 正式應用程式在完成導覽後，只補讀目前頁面沒有提供的徽章。 */
@Injectable({ providedIn: 'root' })
export class SidebarNavigationSync {
  private readonly http = inject(HttpClient);
  private readonly router = inject(Router);
  private readonly badges = inject(SidebarBadgesService);
  private readonly auth = inject(AuthService);
  private readonly destroyRef = inject(DestroyRef);
  readonly userChanges = toObservable(this.auth.currentUser);

  start(): void {
    let lastUser = this.auth.currentUser();
    const syncUser = () => {
      const user = this.auth.currentUser();
      if (user !== lastUser) {
        lastUser = user;
        this.badges.pendingSubnetsCount.set(0);
        this.badges.openConflictsCount.set(0);
      }
      return user;
    };
    this.userChanges.pipe(takeUntilDestroyed(this.destroyRef)).subscribe(syncUser);

    this.router.events
      .pipe(
        filter((event) => event instanceof NavigationEnd),
        map(() => ({ page: shellPage(this.router), user: syncUser() })),
        distinctUntilChanged((a, b) => a.page === b.page && a.user === b.user),
        switchMap(({ page, user }) => {
          if (!user || user.requiresPasswordChange || page === undefined || page === '') {
            return EMPTY;
          }

          const reads: Observable<unknown>[] = [];
          if (page !== 'subnets') {
            reads.push(
              this.http
                .get<{ pending_count: number }>(SUBNETS_URL, { params: { state: 'pending' } })
                .pipe(
                  tap((res) => this.badges.pendingSubnetsCount.set(res.pending_count)),
                  catchError(() => EMPTY),
                ),
            );
          }
          if (page !== 'conflicts') {
            reads.push(
              this.http
                .get<{ open_count: number }>(CONFLICTS_URL, { params: { page_size: 1 } })
                .pipe(
                  tap((res) => this.badges.openConflictsCount.set(res.open_count)),
                  catchError(() => EMPTY),
                ),
            );
          }
          return merge(...reads);
        }),
        takeUntilDestroyed(this.destroyRef),
      )
      .subscribe();
  }
}

/** 防止已離開頁面的計數、以及前一個工作階段的園區設定或計數回覆寫入側欄。 */
export const sidebarStateInterceptor: HttpInterceptorFn = (request, next) => {
  const url = request.url.split('?')[0];
  const campus = url === CAMPUS_SETTINGS_URL;
  const reading = request.method === 'GET';
  const badge = reading && (url === SUBNETS_URL || url === CONFLICTS_URL || url === STATS_URL);
  if (!badge && !(campus && (reading || request.method === 'PUT'))) return next(request);

  const auth = inject(AuthService);
  const user = auth.currentUser();
  if (!user) return EMPTY;
  const router = inject(Router);
  const page = shellPage(router);
  const isCurrent = () => auth.currentUser() === user && (!badge || shellPage(router) === page);
  const userChanges = inject(SidebarNavigationSync).userChanges;
  const obsolete = merge(
    userChanges,
    router.events.pipe(filter((e) => e instanceof NavigationEnd)),
  ).pipe(filter(() => !isCurrent()));
  const response =
    campus && reading ? inject(CampusStateService).shareRead(() => next(request)) : next(request);
  return response.pipe(
    takeUntil(obsolete),
    takeUntilDestroyed(),
    // 訊號通知前也要拒絕過期回覆，包含可能把新使用者登出的 401。
    materialize(),
    filter(isCurrent),
    dematerialize(),
  );
};
