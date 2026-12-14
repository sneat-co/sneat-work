import { Component, computed, inject, signal } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { FormsModule } from '@angular/forms';
import { RouterLink } from '@angular/router';
import { IonBadge } from '@ionic/angular/ion-badge';
import { IonButton } from '@ionic/angular/ion-button';
import { IonButtons } from '@ionic/angular/ion-buttons';
import { IonCard } from '@ionic/angular/ion-card';
import { AlertController } from '@ionic/angular/alert-controller';
import { IonContent } from '@ionic/angular/ion-content';
import { IonHeader } from '@ionic/angular/ion-header';
import { IonIcon } from '@ionic/angular/ion-icon';
import { IonInput } from '@ionic/angular/ion-input';
import { IonItem } from '@ionic/angular/ion-item';
import { IonItemDivider } from '@ionic/angular/ion-item-divider';
import { IonLabel } from '@ionic/angular/ion-label';
import { IonList } from '@ionic/angular/ion-list';
import { IonMenuButton } from '@ionic/angular/ion-menu-button';
import { IonRouterLink } from '@ionic/angular/ion-router-link';
import { IonSkeletonText } from '@ionic/angular/ion-skeleton-text';
import { IonSpinner } from '@ionic/angular/ion-spinner';
import { IonText } from '@ionic/angular/ion-text';
import { IonTitle } from '@ionic/angular/ion-title';
import { IonToolbar } from '@ionic/angular/ion-toolbar';
import { ToastController } from '@ionic/angular/toast-controller';
import { SneatApiService } from '@sneat/api';
import { SneatUserService } from '@sneat/auth-core';
import {
  ICreateSpaceRequest,
  ICreateSpaceResponse,
  ILeaveSpaceRequest,
  ISpaceContext,
} from '@sneat/space-models';
import { SpaceNavService } from '@sneat/space-services';
import { map } from 'rxjs';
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
// squads live in Sneat App / Sneat.club and are only counted here.
//
// One Firestore read: everything comes from the user record. Product badges
// (e.g. a company registered by GameTable) render from the space brief's
// `modules`, and "Team of X" from its `parentSpaceID`, when the backend has
// copied them onto the user's brief.
//
// Do NOT inject @sneat/space-services' SpaceService here: its constructor
// subscribes to the user record and opens a Firestore watch on spaces/<id> for
// EVERY space the user has. Create/leave go straight to the HTTP API instead.
@Component({
  selector: 'work-home-page',
  imports: [
    FormsModule,
    RouterLink,
    IonRouterLink,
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
      <ion-toolbar color="light">
        <ion-buttons slot="start">
          <ion-menu-button />
        </ion-buttons>
        <ion-title>Sneat Work</ion-title>
        <ion-buttons slot="end">
          <ion-button routerLink="/my/plan">Plans</ion-button>
        </ion-buttons>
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
                  [routerLink]="['/space', space.type, space.id]"
                  [state]="{ space: spaceContexts().get(space.id) }"
                  routerDirection="root"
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
                  placeholder="New company name"
                  [ngModel]="companyName()"
                  (ngModelChange)="companyName.set($event ?? '')"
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
                >Sneat App</a
              >.
            </ion-text>
          </p>
        }
      } @else if (recordFailed()) {
        <ion-card>
          <ion-item lines="none">
            <ion-label color="danger" class="ion-text-wrap">
              Could not load your spaces.
            </ion-label>
            <ion-buttons slot="end">
              <ion-button
                data-testid="retry-user-record"
                fill="outline"
                (click)="retryUserRecord()"
              >
                <ion-icon name="refresh-outline" slot="start" />
                <ion-label>Retry</ion-label>
              </ion-button>
            </ion-buttons>
          </ion-item>
        </ion-card>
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
  private readonly sneatApiService = inject(SneatApiService);
  private readonly spaceNavService = inject(SpaceNavService);
  private readonly toastController = inject(ToastController);
  private readonly alertController = inject(AlertController);

  // The user record is the page's only Firestore read: every row, badge and
  // parent name comes from its `spaces` map. Never watch per-space records here.
  private readonly userState = toSignal(this.userService.userState);

  /**
   * undefined until the user record is ready (renders a skeleton). Readiness
   * matches @sneat/auth-core's isSneatAccountReady: while a new user's record
   * is being created, SneatUserService emits a placeholder record ({ title })
   * with status 'loading' (and keeps it on 'failed'), which has no spaces yet.
   */
  protected readonly workSpaces = computed(() => {
    const state = this.userState();
    return state?.userRecordStatus === 'ready' && state.record
      ? groupWorkSpaces(
          (state.record.spaces ?? {}) as Record<string, UserSpaceBriefLike>,
        )
      : undefined;
  });

  /** The user record failed to load or be created: show the error + Retry. */
  protected readonly recordFailed = computed(
    () => this.userState()?.userRecordStatus === 'failed',
  );

  /**
   * Router state per row (stable object identities, so routerLink inputs do
   * not change on every check): the space page starts from the brief instead
   * of waiting for its own read.
   */
  protected readonly spaceContexts = computed(() => {
    const contexts = new Map<string, ISpaceContext>();
    for (const group of this.workSpaces()?.groups ?? []) {
      for (const row of group.rows) {
        contexts.set(row.id, toSpaceContext(row));
      }
    }
    return contexts;
  });

  protected readonly showAdd = signal(false);
  protected readonly companyName = signal('');
  protected readonly adding = signal(false);

  protected retryUserRecord(): void {
    this.userService.retryUserRecordInitialization();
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
    const request: ICreateSpaceRequest = {
      type: 'company',
      title,
      requestID: newRequestID(),
    };
    this.sneatApiService
      .post<ICreateSpaceResponse>('spaces/create_space', request)
      .pipe(map((response) => spaceContextFromCreated(request, response)))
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
    // The button sits inside the row's link: keep the click from opening it.
    event.preventDefault();
    event.stopPropagation();
    this.alertController
      .create({
        header: 'Leave space?',
        message: `Are you sure you want to leave "${space.title}"?`,
        buttons: [
          { text: 'Cancel', role: 'cancel' },
          {
            text: 'Leave',
            role: 'destructive',
            handler: () => this.leaveConfirmed(space),
          },
        ],
      })
      .then((alert) => alert.present())
      .catch((err) => this.toast(`Failed to leave ${space.title}`, err));
  }

  private leaveConfirmed(space: WorkSpaceRow): void {
    const request: ILeaveSpaceRequest = { spaceID: space.id };
    // The row disappears when the user record drops the space.
    this.sneatApiService.post<void>('space/leave_space', request).subscribe({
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

function toSpaceContext(space: WorkSpaceRow): ISpaceContext {
  return {
    id: space.id,
    type: space.type,
    brief: { title: space.title, type: space.type },
  };
}

/**
 * The new space's context from the create_space response, as
 * @sneat/space-services' SpaceService.createSpace builds it (the response's
 * record wins; the request fills what the record lacks). Throws when the
 * response has no space ID, so the caller reports the failure and keeps the
 * form open instead of navigating to space/company/undefined.
 */
function spaceContextFromCreated(
  request: ICreateSpaceRequest,
  response: ICreateSpaceResponse | null | undefined,
): ISpaceContext {
  const id = response?.space?.id?.trim();
  if (!id) {
    throw new Error('create_space response is missing space.id');
  }
  const dbo = response?.space?.dbo;
  const type = dbo?.type ?? request.type;
  const title = dbo?.title ?? request.title ?? '';
  return {
    id,
    type,
    ...(dbo ? { dbo } : {}),
    brief: {
      title,
      type,
      ...(dbo?.parentSpaceID ? { parentSpaceID: dbo.parentSpaceID } : {}),
      ...(dbo?.roles ? { roles: dbo.roles } : {}),
    },
  };
}
