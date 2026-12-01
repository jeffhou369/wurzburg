import { CampusTime } from './campus-time.service';

describe('園區日期時間', () => {
  it('使用當下園區設定，跨時區換日與夏令時間皆依 IANA 資料', () => {
    const service = new CampusTime();
    const date = '2026-07-01T02:00:00Z';
    service.zone.set('America/New_York');
    expect(service.format(date)).toContain('22:00:00');
    expect(service.format(date, true)).toContain('6/30');
    service.zone.set('Asia/Taipei');
    expect(service.format(date)).toContain('10:00:00');
    expect(service.format(null)).toBe('—');
  });
});
