import { NgModule } from '@angular/core';
import {
  IWorkAppStateService,
  WorkAppStateService,
} from './work-app-state.service';

// Provides the template UI-state service. The concrete ListService is no longer
// provided here — it is bound to the WORK_SERVICE contract token by
// provideWorkInternal() at app bootstrap (the app is the composition root).
@NgModule({
  providers: [
    {
      provide: IWorkAppStateService,
      useClass: WorkAppStateService,
    },
  ],
})
export class WorkCoreServicesModule {}
