import { Component, computed, inject, signal } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { FormsModule } from '@angular/forms';
import { RouterLink } from '@angular/router';
import { IonBadge } from '@ionic/angular/ion-badge';
import { IonButton } from '@ionic/angular/ion-button';
import { IonButtons } from '@ionic/angular/ion-buttons';
import { IonCard } from '@ionic/angular/ion-card';
import { IonContent } from '@ionic/angular/ion-content';
import { IonHeader } from '@ionic/angular/ion-header';
import { IonIcon } from '@ionic/angular/ion-icon';
import { IonInput } from '@ionic/angular/ion-input';
import { IonItem } from '@ionic/angular/ion-item';
import { IonItemDivider } from '@ionic/angular/ion-item-divider';
import { IonLabel } from '@ionic/angular/ion-label';
import { IonList } from '@ionic/angular/ion-list';
import { IonMenuButton } from '@ionic/angular/ion-menu-button';
import { IonSkeletonText } from '@ionic/angular/ion-skeleton-text';
import { IonSpinner } from '@ionic/angular/ion-spinner';
import { IonText } from '@ionic/angular/ion-text';
import { IonTitle } from '@ionic/angular/ion-title';
import { IonToolbar } from '@ionic/angular/ion-toolbar';
import { ToastController } from '@ionic/angular/toast-controller';
import { SneatUserService } from '@sneat/auth-core';
import { UserRequiredFieldsService } from '@sneat/auth-ui';
import { ISpaceContext } from '@sneat/space-models';
import { SpaceNavService, SpaceService } from '@sneat/space-services';
import {
  groupWorkSpaces,
  UserSpaceBriefLike,
  WorkSpaceRow,
} from './work-spaces';

const newRequestID = (): string =>
  globalThis.crypto?.randomUUID?.() ??
  `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;

// Authenticated landing page for Sneat Work: only the user's WORK spaces,
// grouped as "My companies" and "My teams". Family/personal spaces and club
// squads live in sneat.app / Sneat.club and are only counted here.
//
// One Firestore read: everything comes from the user record. Product badges
// (e.g. a company registered by GameTable) render from the space brief's
// `modules`, and "Team of X" from its `parentSpaceID`, when the backend has
// copied them onto the user's brief.
@Component({
  selector: 'work-home-page',
  imports: [
    FormsModule,
    RouterLink,
    IonHeader,
    IonToolbar,
    IonTitle,
    IonContent,
    IonButtons,
    IonButton,
    IonMenuButton,
    IonCard,
    IonItemDivider,
    IonList,
    IonItem,
    IonLabel,
    IonIcon,
    IonBadge,
    IonInput,
    IonSpinner,
    IonSkeletonText,
    IonText,
  ],
  // SpaceService and UserRequiredFieldsService are @Injectable() (not
  // providedIn:'root' before @sneat 0.9.1), so this root-level page provides
  // them.
  providers: [SpaceService, UserRequiredFieldsService],
  styles: `
    .badges {
      display: flex;
      flex-wrap: wrap;
      gap: 4px;
      margin-top: 4px;
    }
  `,
  template: `
    <ion-header>
      <ion-toolbar>
        <ion-buttons slot="start">
          <ion-menu-button />
        </ion-buttons>
        <ion-title>Sneat.work</ion-title>
      </ion-toolbar>
    </ion-header>
    <ion-content>
      @if (workSpaces(); as workSpaces) {
        @for (group of workSpaces.groups; track group.id) {
          <ion-card>
            <ion-item-divider color="light">
              <ion-label>{{ group.title }}</ion-label>
              @if (group.id === 'companies' && !showAdd()) {
                <ion-buttons slot="end">
                  <ion-button color="primary" (click)="startAdd()">
                    <ion-icon name="add" slot="start" />
                    <ion-label>Add</ion-label>
                  </ion-button>
                </ion-buttons>
              }
            </ion-item-divider>
            <ion-list lines="inset">
              @for (space of group.rows; track space.id; let last = $last) {
                <ion-item
                  tappable
                  [lines]="last ? 'none' : 'inset'"
                  [routerLink]="spaceUrl(space)"
                  (click)="open($event, space)"
                >
                  <ion-icon
                    slot="start"
                    [name]="
                      space.type === 'company'
                        ? 'business-outline'
                        : 'people-outline'
                    "
                  />
                  <ion-label class="ion-text-wrap">
                    {{ space.title }}
                    @if (space.parentTitle) {
                      <p>Team of {{ space.parentTitle }}</p>
                    }
                    @if (space.badges.length) {
                      <div class="badges">
                        @for (badge of space.badges; track badge.id) {
                          <ion-badge color="tertiary">{{
                            badge.label
                          }}</ion-badge>
                        }
                      </div>
                    }
                  </ion-label>
                  <ion-buttons slot="end">
                    <ion-button
                      color="medium"
                      title="Leave"
                      (click)="leave($event, space)"
                    >
                      <ion-icon name="close-outline" slot="icon-only" />
                    </ion-button>
                  </ion-buttons>
                </ion-item>
              } @empty {
                <ion-item lines="none">
                  <ion-label color="medium" class="ion-text-wrap">
                    @if (group.id === 'companies') {
                      No companies yet — add one to get started.
                    } @else {
                      No teams yet. Teams are created inside a company.
                    }
                  </ion-label>
                </ion-item>
              }
            </ion-list>
            @if (group.id === 'companies' && showAdd()) {
              <ion-item lines="none" [disabled]="adding()">
                <ion-input
                  #nameInput
                  placeholder="New company name"
                  [ngModel]="companyName()"
                  (ngModelChange)="companyName.set($event)"
                  (keyup.enter)="addCompany()"
                  (keyup.escape)="cancelAdd()"
                />
                <ion-buttons slot="end">
                  <ion-button
                    color="primary"
                    fill="solid"
                    [disabled]="!companyName().trim() || adding()"
                    (click)="addCompany()"
                  >
                    @if (adding()) {
                      <ion-spinner name="lines-small" />
                    } @else {
                      <ion-label>Create</ion-label>
                    }
                  </ion-button>
                  <ion-button
                    color="medium"
                    title="Cancel"
                    (click)="cancelAdd()"
                  >
                    <ion-icon name="close-outline" slot="icon-only" />
                  </ion-button>
                </ion-buttons>
              </ion-item>
            }
          </ion-card>
        }
        @if (workSpaces.otherSpacesCount) {
          <p class="ion-padding-horizontal">
            <ion-text color="medium">
              {{ workSpaces.otherSpacesCount }} other space{{
                workSpaces.otherSpacesCount === 1 ? '' : 's'
              }}
              (personal, family, clubs) not shown here — open them in
              <a href="https://sneat.app" target="_blank" rel="noopener"
                >Sneat.app</a
              >.
            </ion-text>
          </p>
        }
      } @else {
        <ion-card>
          <ion-item lines="none">
            <ion-skeleton-text animated style="width: 60%" />
          </ion-item>
        </ion-card>
      }
    </ion-content>
  `,
})
export class WorkHomePageComponent {
  private readonly userService = inject(SneatUserService);
  private readonly spaceService = inject(SpaceService);
  private readonly spaceNavService = inject(SpaceNavService);
  private readonly toastController = inject(ToastController);

  // The user record is the page's only Firestore read: every row, badge and
  // parent name comes from its `spaces` map. Never watch per-space records here.
  private readonly userState = toSignal(this.userService.userState);

  /** undefined until the user record loads (renders a skeleton). */
  protected readonly workSpaces = computed(() => {
    const record = this.userState()?.record;
    return record
      ? groupWorkSpaces(
          (record.spaces ?? {}) as Record<string, UserSpaceBriefLike>,
        )
      : undefined;
  });

  protected readonly showAdd = signal(false);
  protected readonly companyName = signal('');
  protected readonly adding = signal(false);

  protected spaceUrl(space: WorkSpaceRow): string {
    return `/space/${space.type}/${space.id}`;
  }

  private toContext(space: WorkSpaceRow): ISpaceContext {
    return {
      id: space.id,
      type: space.type,
      brief: { title: space.title, type: space.type },
    };
  }

  protected open(event: Event, space: WorkSpaceRow): void {
    event.preventDefault();
    event.stopPropagation();
    this.spaceNavService
      .navigateToSpace(this.toContext(space))
      .catch((err) => this.toast(`Failed to open ${space.title}`, err));
  }

  protected startAdd(): void {
    this.showAdd.set(true);
  }

  protected cancelAdd(): void {
    this.showAdd.set(false);
    this.companyName.set('');
  }

  protected addCompany(): void {
    const title = this.companyName().trim();
    if (!title || this.adding()) {
      return;
    }
    this.adding.set(true);
    this.spaceService
      .createSpace({ type: 'company', title, requestID: newRequestID() })
      .subscribe({
        next: (space) => {
          this.adding.set(false);
          this.cancelAdd();
          // After create → the new company's page.
          this.spaceNavService
            .navigateToSpace(space)
            .catch((err) => this.toast(`Failed to open ${title}`, err));
        },
        error: (err) => {
          this.adding.set(false);
          this.toast('Failed to create the company', err);
        },
      });
  }

  protected leave(event: Event, space: WorkSpaceRow): void {
    event.preventDefault();
    event.stopPropagation();
    if (!confirm(`Are you sure you want to leave "${space.title}"?`)) {
      return;
    }
    this.spaceService.leaveSpace({ spaceID: space.id }).subscribe({
      error: (err) => this.toast(`Failed to leave ${space.title}`, err),
    });
  }

  private toast(message: string, err: unknown): void {
    console.error(message, err);
    this.toastController
      .create({ message, color: 'danger', duration: 4000 })
      .then((t) => t.present())
      .catch(console.error);
  }
}
