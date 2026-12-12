import { Routes } from '@angular/router';
import { ShellLayoutComponent } from './shared/components/shell-layout.component';
import { WorkbenchPage } from './features/workbench/workbench.page';
import { SubnetsPage } from './features/subnets/subnets.page';
import { SwitchesPage } from './features/switches/switches.page';
import { ConflictsPage } from './features/conflicts/conflicts.page';
import { NotificationsPage } from './features/notifications/notifications.page';
import { AuditPage } from './features/audit/audit.page';
import { SettingsPage } from './features/settings/settings.page';
import { LoginPage } from './features/auth/login.page';
import { ChangePasswordPage } from './features/auth/change-password.page';
import { adminGuard, authGuard, signedInGuard } from './core/auth.guard';

export const routes: Routes = [
  { path: 'login', component: LoginPage },
  { path: 'change-password', component: ChangePasswordPage, canActivate: [signedInGuard] },
  {
    path: '',
    component: ShellLayoutComponent,
    // 所有 Shell 內的頁面都需要有效工作階段；授權仍由後端 API 逐筆判斷
    canActivate: [authGuard],
    canActivateChild: [authGuard],
    children: [
      { path: '', component: WorkbenchPage },
      { path: 'subnets', component: SubnetsPage },
      { path: 'switches', component: SwitchesPage, canActivate: [adminGuard] },
      { path: 'conflicts', component: ConflictsPage },
      { path: 'notifications', component: NotificationsPage, canActivate: [adminGuard] },
      { path: 'audit', component: AuditPage, canActivate: [adminGuard] },
      { path: 'settings', component: SettingsPage, canActivate: [adminGuard] },
    ],
  },
  { path: '**', redirectTo: '' },
];
