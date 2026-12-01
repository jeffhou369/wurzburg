import { TestBed } from '@angular/core/testing';
import { provideHttpClient } from '@angular/common/http';
import { provideHttpClientTesting, HttpTestingController } from '@angular/common/http/testing';
import { SwitchesPage } from './switches.page';
import type { components } from '../../core/api.types';

describe('交換器讀取設定', () => {
  const vrf: components['schemas']['VRFReadConfig'] = {
    id: 4,
    switch_id: 2,
    vrf_name: 'CORP',
    snmp_context: 'ctx',
    is_default: false,
    enabled: true,
    last_status: 'success',
    has_credential: true,
  };
  const sw: components['schemas']['Switch'] = {
    id: 2,
    name: '核心',
    mgmt_ip: '192.0.2.1',
    platform: 'ios-xe',
    snmp_version: 'v3',
    snmp_port: 1161,
    timeout_ms: 4400,
    enabled: true,
    role_label: '測試',
    notes: '保留',
    vrf_configs: [vrf],
  };
  it('啟停只送 enabled，編輯保留原本的埠與逾時', () => {
    TestBed.configureTestingModule({
      imports: [SwitchesPage],
      providers: [provideHttpClient(), provideHttpClientTesting()],
    });
    const fixture = TestBed.createComponent(SwitchesPage);
    const page = fixture.componentInstance;
    const http = TestBed.inject(HttpTestingController);
    page.toggleSwitchEnabled(sw);
    const toggle = http.expectOne('/api/v1/switches/2');
    expect(toggle.request.body).toEqual({ enabled: false });
    toggle.flush({});
    http.expectOne('/api/v1/switches').flush({ items: [sw] });
    page.openAddSwitch(sw);
    page.saveNewSwitch();
    const edit = http.expectOne('/api/v1/switches/2');
    expect(edit.request.method).toBe('PUT');
    expect(edit.request.body).toEqual(
      jasmine.objectContaining({
        snmp_port: 1161,
        timeout_ms: 4400,
        notes: '保留',
        v3_auth_pass: '',
      }),
    );
    edit.flush({});
    http.expectOne('/api/v1/switches').flush({ items: [sw] });
    page.openAddVRF(sw, vrf);
    page.saveNewVRF();
    const change = http.expectOne('/api/v1/switches/2/vrfs/4');
    expect(change.request.method).toBe('PUT');
    expect(change.request.body).toEqual({
      vrf_name: 'CORP',
      snmp_context: 'ctx',
      snmp_community: '',
    });
    change.flush({});
    http.expectOne('/api/v1/switches').flush({ items: [sw] });
    page.toggleVrf(sw, vrf);
    const stop = http.expectOne('/api/v1/switches/2/vrfs/4');
    expect(stop.request.body).toEqual({ enabled: false });
    stop.flush({});
    http.expectOne('/api/v1/switches').flush({ items: [] });
    http.verify();
  });
});
