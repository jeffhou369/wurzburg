import { Injectable, signal } from '@angular/core';

@Injectable({ providedIn: 'root' })
export class CampusTime {
  readonly zone = signal('Asia/Taipei');

  format(value?: string | null, dateOnly = false): string {
    if (!value) return '—';
    const date = new Date(value);
    if (!Number.isFinite(date.getTime())) return '—';
    const timeZone = this.zone();
    return dateOnly
      ? date.toLocaleDateString('zh-TW', { timeZone })
      : date.toLocaleString('zh-TW', { timeZone, hour12: false });
  }
}
