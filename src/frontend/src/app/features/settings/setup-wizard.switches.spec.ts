import { DialogRef } from '@angular/cdk/dialog';
import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { SetupWizardDialogComponent } from './setup-wizard.dialog';

describe('設定精靈步驟 4 的交換器請求契約', () => {
  const collection = '/api/v1/switches';
  const readPath = `${collection}/7/vrfs/42/test-read`;
  const switchResponse = { id: 7, vrf_configs: [{ id: 42 }] };
  const base = { name: 'Core-01', mgmt_ip: '192.0.2.15', platform: 'ios-xe' };
  let fixture: ComponentFixture<SetupWizardDialogComponent>;
  let http: HttpTestingController;

  async function renderForm(): Promise<void> {
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
  }

  function setField(id: string, value: string, event = 'input'): void {
    const root: HTMLElement = fixture.nativeElement;
    const field = root.querySelector<HTMLInputElement | HTMLSelectElement>(`#${id}`)!;
    field.value = value;
    field.dispatchEvent(new Event(event));
  }

  beforeEach(async () => {
    await TestBed.configureTestingModule({
      imports: [SetupWizardDialogComponent],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: DialogRef, useValue: { close: jasmine.createSpy('close') } },
      ],
    }).compileComponents();
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(SetupWizardDialogComponent);
    fixture.detectChanges();
    http.expectOne('/api/v1/settings/wizard').flush({ completed: false, current_step: 4 });
    const campus = { campus_name: '測試園區', timezone: 'Asia/Taipei' };
    http.expectOne('/api/v1/settings/campus').flush(campus);
    await renderForm();
    setField('wzSwName', base.name);
    setField('wzSwIP', base.mgmt_ip);
  });

  afterEach(() => http.verify());

  it('以正式欄位與大寫協定建立 v3；編輯後更新同一台，密碼留白不送出', async () => {
    setField('wzSnmpVer', 'v3', 'change');
    await renderForm();
    setField('wzV3User', 'poll-user');
    setField('wzAuthProto', 'SHA', 'change');
    setField('wzPrivProto', 'AES128', 'change');
    setField('wzAuthPass', 'WizardContractAuth#42');
    setField('wzPrivPass', 'WizardContractPriv#42');

    fixture.componentInstance.testReadSwitch();
    const create = http.expectOne({ method: 'POST', url: collection });
    expect(create.request.body).toEqual({
      ...base,
      snmp_version: 'v3',
      v3_username: 'poll-user',
      v3_auth_protocol: 'SHA',
      v3_priv_protocol: 'AES128',
      v3_auth_pass: 'WizardContractAuth#42',
      v3_priv_pass: 'WizardContractPriv#42',
    });
    http.expectNone(readPath);
    create.flush(switchResponse);
    http.expectOne({ method: 'POST', url: readPath }).flush({ success: true });

    setField('wzV3User', 'poll-user-next');
    setField('wzAuthProto', 'MD5', 'change');
    setField('wzPrivProto', 'DES', 'change');
    setField('wzAuthPass', '');
    setField('wzPrivPass', '');
    fixture.componentInstance.testReadSwitch();
    const update = http.expectOne({ method: 'PUT', url: `${collection}/7` });
    expect(update.request.body).toEqual({
      ...base,
      snmp_version: 'v3',
      v3_username: 'poll-user-next',
      v3_auth_protocol: 'MD5',
      v3_priv_protocol: 'DES',
    });
    http.expectNone(readPath);
    update.flush(switchResponse);
    http.expectOne({ method: 'POST', url: readPath }).flush({ success: true });
  });

  it('切回 v2c 後，建立與編輯都不送出仍留在表單的 v3 欄位', async () => {
    setField('wzSnmpVer', 'v3', 'change');
    await renderForm();
    setField('wzV3User', 'unused-user');
    setField('wzAuthPass', 'UnusedWizardAuth#42');
    setField('wzPrivPass', 'UnusedWizardPriv#42');
    setField('wzSnmpVer', 'v2c', 'change');
    await renderForm();
    setField('wzCommunity', 'WizardCommunity#42');

    fixture.componentInstance.testReadSwitch();
    const create = http.expectOne({ method: 'POST', url: collection });
    expect(create.request.body).toEqual({
      ...base,
      snmp_version: 'v2c',
      snmp_community: 'WizardCommunity#42',
    });
    create.flush(switchResponse);
    http.expectOne({ method: 'POST', url: readPath }).flush({ success: true });

    setField('wzCommunity', '');
    fixture.componentInstance.testReadSwitch();
    const update = http.expectOne({ method: 'PUT', url: `${collection}/7` });
    expect(update.request.body).toEqual({ ...base, snmp_version: 'v2c' });
    update.flush(switchResponse);
    http.expectOne({ method: 'POST', url: readPath }).flush({ success: true });
  });
});
