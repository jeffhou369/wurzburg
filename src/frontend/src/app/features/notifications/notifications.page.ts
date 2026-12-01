import { CampusTime } from '../../core/campus-time.service';
import { Component, OnInit, inject, signal } from '@angular/core';
import { HttpClient, HttpParams } from '@angular/common/http';
import { FormsModule } from '@angular/forms';
import { LucideRotateCcw } from '@lucide/angular';
import { EmptyStateComponent } from '../../shared/components/empty-state.component';
import { StatusPillComponent } from '../../shared/components/status-pill.component';
import { ToastService } from '../../shared/components/toast.service';
import type { components } from '../../core/api.types';
import { SHELL_TEXT } from '../../core/i18n/shell.i18n';
import { NOTIFICATIONS_TEXT } from './notifications.i18n';

type NotificationLog = components['schemas']['NotificationLog'];
type NotificationState = components['schemas']['NotificationState'];
type PaginationMeta = components['schemas']['PaginationMeta'];

@Component({
  selector: 'app-notifications-page',
  standalone: true,
  imports: [FormsModule, EmptyStateComponent, StatusPillComponent, LucideRotateCcw],
  template: `
    <header class="page-header">
      <div>
        <h1 class="page-title">{{ text.title }}</h1>
        <p class="page-subtitle">{{ text.subtitle }}</p>
      </div>
    </header>

    <div class="sub-tabs" role="tablist">
      <button
        type="button"
        role="tab"
        class="tab-pill"
        [class.active]="activeTab() === 'logs'"
        (click)="switchTab('logs')"
      >
        {{ text.tabs.logs }}
      </button>
      <button
        type="button"
        role="tab"
        class="tab-pill"
        [class.active]="activeTab() === 'states'"
        (click)="switchTab('states')"
      >
        {{ text.tabs.states }}
      </button>
    </div>

    @if (activeTab() === 'logs') {
      <div class="toolbar">
        <div class="filter-group">
          <label for="statusFilter">{{ text.logs.statusFilter }}</label>
          <select
            id="statusFilter"
            class="form-input filter-select"
            [(ngModel)]="statusFilter"
            (ngModelChange)="onStatusChange()"
          >
            <option value="">{{ text.logs.statusOptions.all }}</option>
            <option value="sent">{{ text.logs.statusOptions.sent }}</option>
            <option value="failed">{{ text.logs.statusOptions.failed }}</option>
            <option value="pending">{{ text.logs.statusOptions.pending }}</option>
          </select>
        </div>
      </div>

      @if (loadingLogs()) {
        <div class="card">
          <p class="muted-text">{{ text.logs.loading }}</p>
        </div>
      } @else if (logsError()) {
        <p role="alert">
          {{ text.loadFailed }}
          <button class="btn btn-secondary" (click)="loadLogs(1)">{{ text.retry }}</button>
        </p>
      } @else if (logs().length === 0) {
        <app-empty-state
          [title]="text.logs.empty.title"
          [description]="text.logs.empty.description"
        />
      } @else {
        <div class="card table-card">
          <div
            class="table-wrap"
            tabindex="0"
            role="region"
            [attr.aria-label]="text.logs.tableRegion"
          >
            <table class="data-table logs-table" [attr.aria-label]="text.tabs.logs">
              <colgroup>
                <col class="status-col" />
                <col class="type-col" />
                <col class="recipient-col" />
                <col class="subject-col" />
                <col class="attempts-col" />
                <col class="error-col" />
                <col class="time-col" />
              </colgroup>
              <thead>
                <tr>
                  <th scope="col">{{ text.logs.columns.status }}</th>
                  <th scope="col">{{ text.logs.columns.type }}</th>
                  <th scope="col">{{ text.logs.columns.recipient }}</th>
                  <th scope="col">{{ text.logs.columns.subject }}</th>
                  <th scope="col" class="attempts-cell">{{ text.logs.columns.attempts }}</th>
                  <th scope="col">{{ text.logs.columns.lastError }}</th>
                  <th scope="col">{{ text.logs.columns.time }}</th>
                </tr>
              </thead>
              <tbody>
                @for (item of logs(); track item.id) {
                  <tr>
                    <td class="status-cell">
                      @if (item.status === 'sent') {
                        <app-status-pill [label]="text.logs.status.sent" variant="online" />
                      } @else if (item.status === 'failed') {
                        <app-status-pill [label]="text.logs.status.failed" variant="conflict" />
                      } @else {
                        <app-status-pill [label]="text.logs.status.pending" variant="offline" />
                      }
                    </td>
                    <td class="type-cell">{{ formatNotifType(item.notif_type) }}</td>
                    <td class="recipient-cell wrap-cell">{{ item.recipient }}</td>
                    <td class="subject-cell wrap-cell">{{ item.subject }}</td>
                    <td class="font-mono attempts-cell">{{ item.attempt_count }}</td>
                    <td class="error-cell wrap-cell">
                      @if (item.last_error) {
                        <span class="error-text">{{ item.last_error }}</span>
                      } @else {
                        <span class="muted-text">—</span>
                      }
                    </td>
                    <td class="font-mono time-cell">
                      {{ formatTime(item.sent_at ?? item.created_at) }}
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          </div>

          @if (logPagination(); as pg) {
            <div class="pagination-bar">
              <span>{{ text.pageSummary(pg.page, pg.total_pages || 1, pg.total_items) }}</span>
              <div class="pagination-btns">
                <button
                  type="button"
                  class="btn btn-secondary btn-sm"
                  [disabled]="pg.page <= 1"
                  (click)="loadLogs(pg.page - 1)"
                >
                  {{ pager.previous }}
                </button>
                <button
                  type="button"
                  class="btn btn-secondary btn-sm"
                  [disabled]="pg.page >= pg.total_pages"
                  (click)="loadLogs(pg.page + 1)"
                >
                  {{ pager.next }}
                </button>
              </div>
            </div>
          }
        </div>
      }
    } @else {
      @if (loadingStates()) {
        <div class="card">
          <p class="muted-text">{{ text.states.loading }}</p>
        </div>
      } @else if (statesError()) {
        <p role="alert">
          {{ text.loadFailed }}
          <button class="btn btn-secondary" (click)="loadStates(1)">{{ text.retry }}</button>
        </p>
      } @else if (states().length === 0) {
        <app-empty-state
          [title]="text.states.empty.title"
          [description]="text.states.empty.description"
        />
      } @else {
        <div class="card table-card">
          <div
            class="table-wrap"
            tabindex="0"
            role="region"
            [attr.aria-label]="text.states.tableRegion"
          >
            <table class="data-table states-table" [attr.aria-label]="text.tabs.states">
              <thead>
                <tr>
                  <th scope="col">{{ text.states.columns.dedupKey }}</th>
                  <th scope="col">{{ text.states.columns.type }}</th>
                  <th scope="col">{{ text.states.columns.notifiedAt }}</th>
                  <th scope="col">{{ text.states.columns.updatedAt }}</th>
                  <th scope="col">{{ text.states.columns.actions }}</th>
                </tr>
              </thead>
              <tbody>
                @for (st of states(); track st.id) {
                  <tr>
                    <td class="font-mono wrap-cell">{{ st.dedup_key }}</td>
                    <td class="type-cell">{{ formatNotifType(st.notif_type) }}</td>
                    <td class="font-mono time-cell">
                      {{ st.is_notified ? formatTime(st.notified_at) : text.deliveryPending }}
                    </td>
                    <td class="font-mono time-cell">{{ formatTime(st.updated_at) }}</td>
                    <td class="actions-cell">
                      <button
                        type="button"
                        class="btn btn-secondary btn-sm"
                        [disabled]="resettingKey() === st.dedup_key"
                        (click)="resetState(st.dedup_key, st.is_notified ? 'reset' : 'retry')"
                      >
                        <svg lucideRotateCcw [size]="14"></svg>
                        {{
                          resettingKey() === st.dedup_key
                            ? text.states.resetting
                            : st.is_notified
                              ? text.states.reset
                              : text.states.retryDelivery
                        }}
                      </button>
                      @if (!st.is_notified) {
                        <button
                          class="btn btn-secondary btn-sm"
                          [disabled]="resettingKey() === st.dedup_key"
                          (click)="resetState(st.dedup_key, 'confirmed_sent')"
                        >
                          {{ text.states.confirmSent }}
                        </button>
                      }
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          </div>

          @if (statePagination(); as spg) {
            <div class="pagination-bar">
              <span>{{ text.pageSummary(spg.page, spg.total_pages || 1, spg.total_items) }}</span>
              <div class="pagination-btns">
                <button
                  type="button"
                  class="btn btn-secondary btn-sm"
                  [disabled]="spg.page <= 1"
                  (click)="loadStates(spg.page - 1)"
                >
                  {{ pager.previous }}
                </button>
                <button
                  type="button"
                  class="btn btn-secondary btn-sm"
                  [disabled]="spg.page >= spg.total_pages"
                  (click)="loadStates(spg.page + 1)"
                >
                  {{ pager.next }}
                </button>
              </div>
            </div>
          }
        </div>
      }
    }
  `,
  styles: [
    `
      :host {
        display: block;
        min-width: 0;
        max-width: 100%;
      }
      .page-header {
        margin-bottom: 20px;
      }
      .page-title {
        margin: 0 0 4px 0;
        font-size: var(--font-size-page-title);
        font-weight: 600;
      }
      .page-subtitle {
        margin: 0;
        color: var(--color-text-muted);
      }
      .sub-tabs {
        display: flex;
        gap: 8px;
        margin-bottom: 16px;
      }
      .tab-pill {
        background-color: var(--color-surface);
        border: 1px solid var(--color-border-default);
        border-radius: var(--radius-full);
        padding: 6px 14px;
        font-size: var(--font-size-meta);
        font-weight: 500;
        color: var(--color-text-secondary);
        cursor: pointer;

        &.active {
          background-color: var(--color-accent);
          color: var(--color-text-on-accent);
          border-color: var(--color-accent);
        }
      }
      .toolbar {
        display: flex;
        justify-content: flex-end;
        margin-bottom: 12px;
      }
      .filter-group {
        display: flex;
        align-items: center;
        gap: 8px;
        font-size: var(--font-size-meta);
      }
      .filter-select {
        width: auto;
        min-width: 180px;
      }
      .table-card {
        padding: 0;
        overflow: hidden;
      }
      .table-wrap {
        max-width: 100%;
        overflow-x: auto;

        &:focus-visible {
          outline: 2px solid var(--color-border-focus);
          outline-offset: -2px;
        }
      }
      .data-table {
        width: 100%;
        border-collapse: collapse;
        font-size: var(--font-size-body);

        th,
        td {
          padding: 12px;
          text-align: left;
          vertical-align: top;
          border-bottom: 1px solid var(--color-border-default);
        }
        th {
          background-color: var(--color-surface-subtle);
          color: var(--color-text-secondary);
          font-weight: 600;
          white-space: nowrap;
        }
        tbody tr:last-child td {
          border-bottom: 0;
        }
      }
      .logs-table {
        min-width: 1240px;
        table-layout: fixed;

        .status-col {
          width: 8%;
        }
        .type-col {
          width: 9%;
        }
        .recipient-col {
          width: 19%;
        }
        .subject-col {
          width: 20%;
        }
        .attempts-col {
          width: 7%;
        }
        .error-col {
          width: 22%;
        }
        .time-col {
          width: 15%;
        }
      }
      .states-table {
        min-width: 960px;
        table-layout: auto;
      }
      .status-cell,
      .type-cell,
      .attempts-cell,
      .time-cell,
      .actions-cell {
        white-space: nowrap;
      }
      .data-table .attempts-cell {
        text-align: center;
      }
      .wrap-cell {
        overflow-wrap: anywhere;
        word-break: normal;
      }
      .error-text {
        color: var(--color-danger-text);
        font-size: var(--font-size-caption);
      }
      .muted-text {
        color: var(--color-text-muted);
      }
      .pagination-bar {
        display: flex;
        justify-content: space-between;
        align-items: center;
        padding: 12px 16px;
        border-top: 1px solid var(--color-border-default);
        font-size: var(--font-size-meta);
        color: var(--color-text-muted);
      }
      .pagination-btns {
        display: flex;
        gap: 8px;
      }
      .btn-sm {
        padding: 4px 10px;
        font-size: var(--font-size-caption);
        display: inline-flex;
        align-items: center;
        gap: 4px;
      }
    `,
  ],
})
export class NotificationsPage implements OnInit {
  private readonly campusTime = inject(CampusTime);
  private readonly http = inject(HttpClient);
  private readonly toast = inject(ToastService);
  protected readonly text = NOTIFICATIONS_TEXT;
  protected readonly pager = SHELL_TEXT.pagination;

  protected readonly activeTab = signal<'logs' | 'states'>('logs');
  private logsRequest = 0;
  protected readonly logsError = signal(false);
  protected readonly loadingLogs = signal(true);
  private statesRequest = 0;
  protected readonly statesError = signal(false);
  protected readonly loadingStates = signal(false);
  protected readonly logs = signal<NotificationLog[]>([]);
  protected readonly states = signal<NotificationState[]>([]);
  protected readonly logPagination = signal<PaginationMeta | null>(null);
  protected readonly statePagination = signal<PaginationMeta | null>(null);
  protected readonly resettingKey = signal<string | null>(null);

  protected statusFilter = '';

  ngOnInit(): void {
    this.loadLogs(1);
  }

  switchTab(tab: 'logs' | 'states'): void {
    this.activeTab.set(tab);
    if (tab === 'logs') {
      this.loadLogs(1);
    } else {
      this.loadStates(1);
    }
  }

  onStatusChange(): void {
    this.loadLogs(1);
  }

  loadLogs(page: number): void {
    const request = ++this.logsRequest;
    this.logsError.set(false);
    this.loadingLogs.set(true);
    let params = new HttpParams().set('page', page).set('page_size', 50);
    if (this.statusFilter) {
      params = params.set('status', this.statusFilter);
    }
    this.http
      .get<{ items: NotificationLog[]; pagination: PaginationMeta }>('/api/v1/notifications/logs', {
        params,
      })
      .subscribe({
        next: (res) => {
          if (request !== this.logsRequest) return;
          this.logs.set(res.items ?? []);
          this.logPagination.set(res.pagination);
          this.loadingLogs.set(false);
        },
        error: () => {
          if (request !== this.logsRequest) return;
          this.logsError.set(true);
          this.loadingLogs.set(false);
        },
      });
  }

  loadStates(page: number): void {
    const request = ++this.statesRequest;
    this.statesError.set(false);
    this.loadingStates.set(true);
    const params = new HttpParams().set('page', page).set('page_size', 50);
    this.http
      .get<{
        items: NotificationState[];
        pagination: PaginationMeta;
      }>('/api/v1/notifications/states', { params })
      .subscribe({
        next: (res) => {
          if (request !== this.statesRequest) return;
          if (page > Math.max(1, res.pagination.total_pages)) {
            this.loadStates(Math.max(1, res.pagination.total_pages));
            return;
          }
          this.states.set(res.items ?? []);
          this.statePagination.set(res.pagination);
          this.loadingStates.set(false);
        },
        error: () => {
          if (request !== this.statesRequest) return;
          this.statesError.set(true);
          this.loadingStates.set(false);
        },
      });
  }

  resetState(dedupKey: string, action: 'reset' | 'retry' | 'confirmed_sent' = 'reset'): void {
    this.resettingKey.set(dedupKey);
    const encoded = encodeURIComponent(dedupKey);
    this.http
      .post(
        `/api/v1/notifications/states/${encoded}/reset`,
        { action },
        { headers: { 'X-Requested-With': 'XMLHttpRequest' } },
      )
      .subscribe({
        next: () => {
          this.resettingKey.set(null);
          this.toast.show(
            action === 'confirmed_sent' ? this.text.states.confirmSent : this.text.states.resetDone,
            'success',
            action === 'confirmed_sent' ? dedupKey : this.text.states.resetDoneDetail(dedupKey),
          );
          this.loadStates(this.statePagination()?.page ?? 1);
        },
        error: (err) => {
          this.resettingKey.set(null);
          this.toast.show(
            this.text.states.resetFailed,
            'danger',
            err?.error?.message ?? this.text.states.resetFailedHint,
          );
        },
      });
  }

  formatNotifType(t: string): string {
    return this.text.types[t] ?? t;
  }

  formatTime(val?: string | null): string {
    return this.campusTime.format(val);
  }
}
