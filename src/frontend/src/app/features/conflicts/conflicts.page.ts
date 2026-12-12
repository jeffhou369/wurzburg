import { CampusTime } from '../../core/campus-time.service';
import { Component, OnInit, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { HttpClient } from '@angular/common/http';
import { EmptyStateComponent } from '../../shared/components/empty-state.component';
import { SheetContainerComponent } from '../../shared/components/sheet-container.component';
import { ToastService } from '../../shared/components/toast.service';
import { SidebarBadgesService } from '../../core/sidebar-badges.service';
import { AuthService } from '../../core/auth.service';
import type { components } from '../../core/api.types';
import { CONFLICTS_TEXT } from './conflicts.i18n';

type ConflictSummary = components['schemas']['ConflictSummary'];
type ConflictDetail = components['schemas']['ConflictDetail'];

@Component({
  selector: 'app-conflicts-page',
  standalone: true,
  imports: [FormsModule, EmptyStateComponent, SheetContainerComponent],
  template: `
    <header class="page-header">
      <div>
        <h1 class="page-title">{{ text.title }}</h1>
        <p class="page-subtitle">{{ text.subtitle }}</p>
      </div>
    </header>

    @if (items().length === 0) {
      <app-empty-state [title]="text.empty.title" [description]="text.empty.description" />
    } @else {
      <div class="card table-card">
        <div class="table-wrap" role="region" [attr.aria-label]="text.listLabel" tabindex="0">
          <table class="data-table">
            <thead>
              <tr>
                <th scope="col">{{ text.columns.status }}</th>
                <th scope="col">{{ text.columns.ipAddress }}</th>
                <th scope="col">{{ text.columns.adoptedMac }}</th>
                <th scope="col">{{ text.columns.observedMacs }}</th>
                <th scope="col">{{ text.columns.owner }}</th>
                <th scope="col">{{ text.columns.lastDetected }}</th>
              </tr>
            </thead>
            <tbody>
              @for (c of items(); track c.id) {
                <tr class="clickable-row" (click)="openDetail(c.id)">
                  <td>
                    <span class="status-pill" [class]="statusClass[c.status]">
                      <span class="status-dot"></span>
                      <span>{{ text.status[c.status] }}</span>
                    </span>
                  </td>
                  <td class="font-mono">
                    <button
                      type="button"
                      class="btn btn-ghost btn-sm font-mono"
                      [attr.aria-description]="text.openDetail(c.ip_address)"
                      (click)="$event.stopPropagation(); openDetail(c.id)"
                    >
                      {{ c.ip_address }}
                    </button>
                  </td>
                  <td class="font-mono">{{ c.adopted_mac }}</td>
                  <td class="font-mono">{{ c.conflict_macs.join(', ') }}</td>
                  <td>{{ c.owner_username || text.unregistered }}</td>
                  <td class="font-mono">{{ formatTime(c.last_detected_at) }}</td>
                </tr>
              }
            </tbody>
          </table>
        </div>
      </div>
    }

    @if (pagination(); as pg) {
      @if (pg.total_pages > 1) {
        <nav class="toolbar" [attr.aria-label]="text.pages">
          <button
            type="button"
            class="btn btn-secondary"
            [disabled]="pg.page <= 1"
            (click)="loadConflicts(pg.page - 1)"
          >
            {{ text.previous }}
          </button>
          <span>{{ pg.page }} / {{ pg.total_pages }}</span>
          <button
            type="button"
            class="btn btn-secondary"
            [disabled]="pg.page >= pg.total_pages"
            (click)="loadConflicts(pg.page + 1)"
          >
            {{ text.next }}
          </button>
        </nav>
      }
    }
    <app-sheet-container
      [open]="selected() !== null"
      [title]="text.sheet.title"
      (closed)="selected.set(null)"
    >
      @if (selected(); as d) {
        <div class="detail-stack">
          <dl class="info-box">
            <div>
              <dt>{{ text.columns.ipAddress }}</dt>
              <dd class="font-mono">{{ d.ip_address }}</dd>
            </div>
            <div>
              <dt>{{ text.columns.status }}</dt>
              <dd>
                <span class="status-pill" [class]="statusClass[d.status]">
                  <span class="status-dot"></span>
                  <span>{{ text.status[d.status] }}</span>
                </span>
              </dd>
            </div>
            <div>
              <dt>{{ text.columns.adoptedMac }}</dt>
              <dd class="font-mono">{{ d.adopted_mac || text.sheet.noValue }}</dd>
            </div>
            <div>
              <dt>{{ text.columns.observedMacs }}</dt>
              <dd class="font-mono">{{ d.conflict_macs.join(', ') || text.sheet.noValue }}</dd>
            </div>
            <div>
              <dt>{{ text.columns.owner }}</dt>
              <dd>
                {{ d.owner_username || (d.has_owner ? text.sheet.noValue : text.unregistered) }}
              </dd>
            </div>
            <div>
              <dt>{{ text.sheet.firstDetected }}</dt>
              <dd class="font-mono">{{ formatTime(d.first_detected_at) }}</dd>
            </div>
            <div>
              <dt>{{ text.columns.lastDetected }}</dt>
              <dd class="font-mono">{{ formatTime(d.last_detected_at) }}</dd>
            </div>
            <div>
              <dt>{{ text.sheet.resolution }}</dt>
              <dd>{{ d.resolution ? text.resolution[d.resolution] : text.sheet.noValue }}</dd>
            </div>
            <div>
              <dt>{{ text.sheet.resolvedBy }}</dt>
              <dd>
                {{
                  d.resolved_by === 'system'
                    ? text.sheet.system
                    : d.resolved_by || text.sheet.noValue
                }}
              </dd>
            </div>
            <div>
              <dt>{{ text.sheet.resolvedAt }}</dt>
              <dd class="font-mono">{{ formatTime(d.resolved_at) }}</dd>
            </div>
            <div>
              <dt>{{ text.sheet.note }}</dt>
              <dd class="detail-note">{{ d.note || text.sheet.noValue }}</dd>
            </div>
          </dl>

          <div>
            <h3 class="sub-title">{{ text.sheet.sources }}</h3>
            @for (src of d.sources; track $index) {
              <div class="source-row">
                <div class="font-mono">{{ src.mac_address }}</div>
                <div class="muted-text">
                  {{ src.switch_name }} · {{ src.vrf_name }} ·
                  <span class="font-mono">{{ src.if_name }}</span>
                  <div>
                    {{ text.firstSeen }}
                    <span class="font-mono">{{ formatTime(src.first_seen_at) }}</span> ·
                    {{ text.lastSeen }}
                    <span class="font-mono">{{ formatTime(src.last_seen_at) }}</span>
                  </div>
                </div>
              </div>
            } @empty {
              <p class="muted-text">{{ text.sheet.noSources }}</p>
            }
          </div>

          @if (auth.isAdmin() && d.status !== 'resolved') {
            <form class="resolve-form" (ngSubmit)="submitResolution(d.id)">
              <h3 id="conflict-resolution-heading" class="sub-title">{{ text.resolve.title }}</h3>
              <div class="radio-stack" role="group" aria-labelledby="conflict-resolution-heading">
                @if (d.has_owner) {
                  <label class="radio-item">
                    <input
                      type="radio"
                      name="resolution"
                      value="adopt_new_keep_reg"
                      [(ngModel)]="resolveForm.resolution"
                    />
                    <span>{{ text.resolve.adoptNewKeepReg }}</span>
                  </label>
                  <label class="radio-item">
                    <input
                      type="radio"
                      name="resolution"
                      value="adopt_new_release_reg"
                      [(ngModel)]="resolveForm.resolution"
                    />
                    <span>{{ text.resolve.adoptNewReleaseReg }}</span>
                  </label>
                } @else {
                  <label class="radio-item">
                    <input
                      type="radio"
                      name="resolution"
                      value="adopt_new_keep_reg"
                      [(ngModel)]="resolveForm.resolution"
                    />
                    <span>{{ text.resolve.adoptNew }}</span>
                  </label>
                }
                <label class="radio-item">
                  <input
                    type="radio"
                    name="resolution"
                    value="keep_adopted"
                    [(ngModel)]="resolveForm.resolution"
                  />
                  <span>{{ text.resolve.keepAdopted }}</span>
                </label>
              </div>

              @if (resolveForm.resolution !== 'keep_adopted') {
                <div class="field-group">
                  <label for="adoptedMacSelect">{{ text.resolve.pickMac }}</label>
                  <select
                    id="adoptedMacSelect"
                    name="adoptedMac"
                    class="form-select font-mono"
                    [(ngModel)]="resolveForm.adopted_mac"
                  >
                    @for (m of d.conflict_macs; track m) {
                      <option [value]="m">{{ m }}</option>
                    }
                  </select>
                </div>
              }

              <div class="field-group">
                <label for="resolveNote">{{ text.resolve.note }}</label>
                <textarea
                  id="resolveNote"
                  name="resolveNote"
                  class="form-textarea"
                  rows="2"
                  [(ngModel)]="resolveForm.note"
                ></textarea>
              </div>

              <button type="submit" class="btn btn-primary">{{ text.resolve.submit }}</button>
            </form>
          }
        </div>
      }
    </app-sheet-container>
  `,
  styles: [
    `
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
      .table-card {
        padding: 0;
        overflow: hidden;
      }
      .data-table th,
      .data-table .status-pill {
        white-space: nowrap;
      }
      .table-wrap {
        overflow-x: auto;
        &:focus-visible {
          outline: 2px solid var(--color-border-focus);
          outline-offset: -2px;
        }
      }
      .data-table {
        width: 100%;
        border-collapse: collapse;
        font-size: var(--font-size-meta);
        th {
          background-color: var(--color-surface-subtle);
          padding: 10px 14px;
          text-align: left;
        }
        td {
          padding: 12px 14px;
          border-bottom: 1px solid var(--color-border-subtle);
        }
      }
      .clickable-row {
        cursor: pointer;
        &:hover {
          background-color: var(--color-surface-hover);
        }
      }
      .detail-stack {
        display: flex;
        flex-direction: column;
        gap: 20px;
      }
      .info-box {
        background-color: var(--color-surface-subtle);
        margin: 0;
        padding: 12px;
        border-radius: var(--radius-md);
        display: flex;
        flex-direction: column;
        gap: 6px;
        font-size: var(--font-size-meta);
        > div {
          display: flex;
          flex-wrap: wrap;
          align-items: baseline;
          gap: 2px 8px;
        }
        dt {
          font-weight: 600;
        }
        dd {
          margin: 0;
          min-width: 0;
          overflow-wrap: anywhere;
        }
      }
      .detail-note {
        white-space: pre-wrap;
      }
      .sub-title {
        margin: 0 0 10px 0;
        font-size: var(--font-size-meta);
        font-weight: 600;
      }
      .source-row {
        padding: 8px 0;
        border-bottom: 1px solid var(--color-border-subtle);
        overflow-wrap: anywhere;
      }
      .resolve-form {
        display: flex;
        flex-direction: column;
        gap: 14px;
        border-top: 1px solid var(--color-border-default);
        padding-top: 16px;
      }
      .radio-stack {
        display: flex;
        flex-direction: column;
        gap: 8px;
      }
      .radio-item {
        display: flex;
        align-items: center;
        gap: 8px;
        font-size: var(--font-size-meta);
        cursor: pointer;
      }
      .field-group {
        display: flex;
        flex-direction: column;
        gap: 6px;
      }
      .muted-text {
        color: var(--color-text-muted);
        font-size: var(--font-size-caption);
      }
    `,
  ],
})
export class ConflictsPage implements OnInit {
  private readonly campusTime = inject(CampusTime);
  private readonly http = inject(HttpClient);
  private readonly toast = inject(ToastService);
  protected readonly badges = inject(SidebarBadgesService);
  protected readonly auth = inject(AuthService);
  protected readonly text = CONFLICTS_TEXT;
  protected readonly statusClass: Record<ConflictSummary['status'], string> = {
    open: 'status-conflict',
    in_progress: 'status-unregistered',
    resolved: 'status-online',
  };

  protected readonly items = signal<ConflictSummary[]>([]);
  protected readonly selected = signal<ConflictDetail | null>(null);

  protected resolveForm = {
    resolution: 'adopt_new_keep_reg',
    adopted_mac: '',
    note: '',
  };

  ngOnInit(): void {
    this.loadConflicts();
  }

  protected readonly pagination = signal<components['schemas']['PaginationMeta'] | null>(null);
  private requestId = 0;
  loadConflicts(page = this.pagination()?.page ?? 1): void {
    const request = ++this.requestId;
    this.http
      .get<{
        open_count: number;
        items: ConflictSummary[];
        pagination: components['schemas']['PaginationMeta'];
      }>('/api/v1/conflicts', { params: { page } })
      .subscribe({
        next: (res) => {
          if (request !== this.requestId) return;
          this.pagination.set(res.pagination);
          this.items.set(res.items ?? []);
          this.badges.openConflictsCount.set(res.open_count);
        },
        error: () => {},
      });
  }

  openDetail(id: number): void {
    this.http.get<ConflictDetail>(`/api/v1/conflicts/${id}`).subscribe({
      next: (res) => {
        this.selected.set(res);
        const other =
          res.conflict_macs.find((m) => m !== res.adopted_mac) ?? res.conflict_macs[0] ?? '';
        this.resolveForm = {
          resolution: 'adopt_new_keep_reg',
          adopted_mac: other,
          note: '',
        };
      },
      error: () => {},
    });
  }

  submitResolution(id: number): void {
    const { resolution, adopted_mac, note } = this.resolveForm;
    const payload =
      resolution === 'keep_adopted' ? { resolution, note } : { resolution, adopted_mac, note };
    this.http
      .post<ConflictDetail>(`/api/v1/conflicts/${id}/resolve`, payload, {
        headers: { 'X-Requested-With': 'XMLHttpRequest' },
      })
      .subscribe({
        next: () => {
          this.selected.set(null);
          this.loadConflicts();
          this.toast.show(this.text.resolve.applied, 'success');
        },
        error: (err) => this.toast.show(this.text.resolve.failed, 'danger', err?.error?.message),
      });
  }

  formatTime(iso?: string | null): string {
    return this.campusTime.format(iso);
  }
}
