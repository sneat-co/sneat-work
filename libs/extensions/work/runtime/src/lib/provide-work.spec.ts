import { WORK_SERVICE } from '@sneat/extension-work-contract';
import { ListService } from './services';
import { provideWork } from './provide-work';

describe('provideWork', () => {
  it('provides ListService and binds it to WORK_SERVICE', () => {
    const providers = provideWork();
    expect(providers).toContain(ListService);
    expect(providers).toContainEqual({
      provide: WORK_SERVICE,
      useExisting: ListService,
    });
  });
});
