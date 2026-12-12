import { Dialog } from '@angular/cdk/dialog';
import { HttpErrorResponse, HttpInterceptorFn } from '@angular/common/http';
import { Injector, inject } from '@angular/core';
import { Router } from '@angular/router';
import { tap } from 'rxjs';
import { AuthService } from './auth.service';
import { returnUrlTree } from './safe-return-url';

export const sessionInterceptor: HttpInterceptorFn = (request, next) => {
  const auth = inject(AuthService);
  const router = inject(Router);
  const injector = inject(Injector);

  return next(request).pipe(
    tap({
      error: (error: unknown) => {
        if (!(error instanceof HttpErrorResponse) || error.status !== 401) return;

        // 帳密不符由登入頁顯示提示，不代表既有工作階段已結束。
        if (
          request.url === '/api/v1/auth/login/local' ||
          request.url === '/api/v1/auth/login/org'
        ) {
          return;
        }

        // 初次還原工作階段時由守衛保留目的地；同時收到多個 401 也只需導向一次。
        if (!auth.isAuthenticated()) return;
        auth.currentUser.set(null);

        // 明確登出時不保留原頁；已在登入頁則不重載，避免清掉表單與提示。
        if (
          request.url === '/api/v1/auth/logout' ||
          router.isActive('/login', {
            paths: 'exact',
            queryParams: 'ignored',
            fragment: 'ignored',
            matrixParams: 'ignored',
          })
        ) {
          return;
        }

        const login = returnUrlTree(router, '/login', router.url, { omitHome: true });
        // 關閉舊頁面的對話框，避免它們留在登入頁上方。
        injector.get(Dialog).closeAll();
        void router.navigateByUrl(login, { replaceUrl: true });
      },
    }),
  );
};
