import {
  AfterViewInit,
  ChangeDetectionStrategy,
  Component,
  signal,
  viewChild,
  inject,
  input
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import {
  IonButton,
  IonCol,
  IonContent,
  IonFooter,
  IonGrid,
  IonHeader,
  IonInput,
  IonItem,
  IonLabel,
  IonList,
  IonRadio,
  IonRadioGroup,
  IonRow,
  IonTitle,
  IonToolbar,
  ModalController,
} from '@ionic/angular';
import { IListInfo, ListType } from '@sneat/extension-work-contract';
import { ErrorLogger, IErrorLogger } from '@sneat/core';

@Component({
  selector: 'work-new-list-popover',
  templateUrl: 'new-list-dialog.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    IonHeader,
    IonContent,
    IonList,
    IonItem,
    IonInput,
    FormsModule,
    IonTitle,
    IonToolbar,
    IonRadioGroup,
    IonRadio,
    IonLabel,
    IonFooter,
    IonGrid,
    IonRow,
    IonCol,
    IonButton,
  ],
})
export class NewListDialogComponent implements AfterViewInit {
  private readonly modalCtrl = inject(ModalController);
  private readonly errorLogger = inject<IErrorLogger>(ErrorLogger);

  protected readonly listNameInput = viewChild<IonInput>('listNameInput');

  public readonly listName = signal('');
  public readonly visibility = signal<'personal' | 'family'>('personal');

  readonly title = input<string>();
  readonly listType = input<ListType>();
  readonly modal = input<ModalController>();

  ngAfterViewInit(): void /* Intentionally not ngOnInit */ {
    setTimeout(() => {
      void this.listNameInput()
        ?.setFocus?.()
        ?.catch(this.errorLogger.logError);
    }, 250);
  }

  createList(): void {
    const listType = this.listType();
    if (!listType) {
      this.errorLogger.logError('list type is not set');
      return;
    }
    const visibility = this.visibility();
    const listInfo: IListInfo = {
      space: {
        type: visibility,
        title: visibility.substr(0, 1).toUpperCase() + visibility.substr(1),
      },
      type: listType,
      title: this.listName(),
      emoji: '📝',
    };
    this.closeDialog(listInfo).catch(this.errorLogger.logError);
  }

  cancel(): void {
    this.closeDialog().catch(this.errorLogger.logError);
  }

  async closeDialog(listInfo?: IListInfo): Promise<void> {
    await this.modal()?.dismiss(listInfo, 'cancel');
  }
}
