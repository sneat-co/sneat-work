import { WORK_SERVICE } from '@sneat/extension-work-contract';
import { ListService } from './services';
import { provideWorkInternal } from './provide-work-internal';

describe('provideWorkInternal', () => {
  it('provides ListService and binds it to WORK_SERVICE', () => {
    const providers = provideWorkInternal();
    expect(providers).toContain(ListService);
    expect(providers).toContainEqual({
      provide: WORK_SERVICE,
      useExisting: ListService,
    });
  });
});
