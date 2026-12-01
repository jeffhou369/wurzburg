import { Component, OnInit, inject, signal } from '@angular/core';
import { FormsModule, NgForm } from '@angular/forms';
import { HttpClient } from '@angular/common/http';
import type { components } from '../../core/api.types';
import { ADMIN_TEXT } from './settings.i18n';

type AdminAccount = components['schemas']['AdminAccount'];

@Component({
  selector: 'app-admin-settings',
  standalone: true,
  imports: [FormsModule],
  template: `
    <h2>{{ text.title }}</h2>
    @if (error()) {
      <p role="alert">{{ error() }}</p>
    }
    <form #adminForm="ngForm" ngNativeValidate (ngSubmit)="create(adminForm)" class="admin-form">
      <label
        >{{ text.account
        }}<input
          class="form-input"
          name="username"
          [(ngModel)]="form.username"
          required
          autocomplete="off"
      /></label>
      <label
        >{{ text.name
        }}<input class="form-input" name="display_name" [(ngModel)]="form.display_name" required
      /></label>
      <label
        >{{ text.password
        }}<input
          class="form-input"
          name="password"
          type="password"
          [(ngModel)]="form.password"
          required
          autocomplete="new-password"
      /></label>
      <button class="btn btn-primary" type="submit" [disabled]="busy()">{{ text.create }}</button>
    </form>
    <p role="status">{{ message() }}</p>
    @if (loadError()) {
      <p role="alert">{{ text.loadFailed }}</p>
      <button class="btn btn-secondary" type="button" (click)="load()">{{ text.retry }}</button>
    } @else {
      <div class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th scope="col">{{ text.account }}</th>
              <th scope="col">{{ text.name }}</th>
              <th scope="col">{{ text.status }}</th>
              <th scope="col">{{ text.action }}</th>
            </tr>
          </thead>
          <tbody>
            @for (admin of admins(); track admin.id) {
              <tr>
                <td>{{ admin.username }}</td>
                <td>{{ admin.display_name }}</td>
                <td>{{ admin.enabled ? text.enabled : text.disabled }}</td>
                <td>
                  <button
                    class="btn btn-secondary"
                    type="button"
                    [disabled]="busy()"
                    (click)="toggle(admin)"
                    [attr.aria-label]="
                      (admin.enabled ? text.disable : text.enable) + ' ' + admin.username
                    "
                  >
                    {{ admin.enabled ? text.disable : text.enable }}
                  </button>
                </td>
              </tr>
            }
          </tbody>
        </table>
      </div>
    }
  `,
  styles: [
    `
      .admin-form {
        display: flex;
        flex-wrap: wrap;
        align-items: end;
        gap: 1rem;
      }
      label {
        display: grid;
        gap: 0.35rem;
        min-width: 0;
      }
      .table-wrap {
        overflow: auto;
      }
    `,
  ],
})
export class AdminSettingsComponent implements OnInit {
  private readonly http = inject(HttpClient);
  protected readonly text = ADMIN_TEXT;
  readonly admins = signal<AdminAccount[]>([]);
  readonly busy = signal(false);
  readonly loadError = signal(false);
  readonly error = signal('');
  readonly message = signal('');
  form = { username: '', display_name: '', password: '' };
  private readonly options = { headers: { 'X-Requested-With': 'XMLHttpRequest' } };

  ngOnInit(): void {
    this.load();
  }

  load(): void {
    this.busy.set(true);
    this.http.get<{ items: AdminAccount[] }>('/api/v1/admins').subscribe({
      next: ({ items }) => {
        this.admins.set(items);
        this.loadError.set(false);
        this.busy.set(false);
      },
      error: () => {
        this.loadError.set(true);
        this.busy.set(false);
      },
    });
  }

  create(adminForm: NgForm): void {
    if (this.busy()) return;
    this.error.set('');
    this.message.set('');
    this.busy.set(true);
    this.http.post('/api/v1/admins', { ...this.form }, this.options).subscribe({
      next: () => {
        this.form = { username: '', display_name: '', password: '' };
        adminForm.resetForm(this.form);
        this.message.set(this.text.created);
        this.load();
      },
      error: (err) => {
        this.error.set(err.error?.message ?? this.text.saveFailed);
        this.busy.set(false);
      },
    });
  }

  toggle(admin: AdminAccount): void {
    if (this.busy()) return;
    this.error.set('');
    this.message.set('');
    this.busy.set(true);
    this.http
      .post('/api/v1/admins/' + admin.id + '/toggle', { enabled: !admin.enabled }, this.options)
      .subscribe({
        next: () => {
          this.message.set(this.text.updated);
          this.load();
        },
        error: (err) => {
          this.error.set(err.error?.message ?? this.text.saveFailed);
          this.busy.set(false);
        },
      });
  }
}
