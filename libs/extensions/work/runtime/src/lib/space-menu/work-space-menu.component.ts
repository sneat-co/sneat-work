import {
  ChangeDetectionStrategy,
  Component,
  computed,
  inject,
} from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { NavigationEnd, Router } from '@angular/router';
import { IonItem, IonList, MenuController } from '@ionic/angular';
import { AuthMenuItemComponent } from '@sneat/auth-ui';
import {
  SPACE_EXTENSION_NAV_ITEMS,
  SpaceBaseComponent,
  SpaceComponentBaseParams,
  SpaceExtensionLinksComponent,
  SpaceExtensionNavItem,
  SpaceSelectorComponent,
} from '@sneat/space-components';
import { ClassName } from '@sneat/ui';
import { filter, map } from 'rxjs';

/** The space page a URL opens: `/space/<type>/<id>/<page>/...` → `<page>`. */
export function spacePageOfUrl(url: string): string {
  const segments = url.split(/[?#]/)[0].split('/');
  const page = segments.length > 4 ? segments[4] : '';
  return menuPageOf[page] ?? page;
}

/**
 * Pages reached from a menu item that live outside its path (a list, a
 * contact, a happening, the standups history…): the menu marks that item on
 * them too. Paths as mounted by work-space.routes.ts.
 */
const menuPageOf: Readonly<Record<string, string>> = {
  list: 'lists', // listus: list/:listType/:listID (+ /add, /discover)
  contact: 'contacts', // contactus: contact/:contactID (+ /new-location)
  'new-contact': 'contacts',
  member: 'members', // contactus: member/:contactID
  'new-member': 'members',
  happening: 'calendar', // calendarius: happening/:happeningID
  'new-happening': 'calendar',
  'payment-offer': 'calendar', // calendarius: reached from a happening
  scrums: 'scrum', // dailyscrum: the standups history
};

/**
 * Sneat Work's space side menu: the app's setup of the shared Sneat space
 * menu parts, as sneat-app's SneatSpaceMenuComponent is sneat-app's.
 *
 * - The space selector (`sneat-space-selector`) heads it. It is app chrome,
 *   not a module item, so it stays here and not in the item list.
 * - The module items are rendered by the shared, presentational
 *   `sneat-space-extension-links` (@sneat/space-components): it shows the
 *   items for the space's type, marks the current page and draws no bottom
 *   line under the last item.
 * - The items are the host's catalog, provided with
 *   provideSpaceExtensionNavItems() on the space route (the app is the
 *   composition root: it mounts the pages the items open). They are sorted
 *   here by their displayed title, so the order holds whatever the catalog's
 *   order or a label's later wording.
 */
@Component({
  selector: 'work-space-menu',
  templateUrl: './work-space-menu.component.html',
  imports: [
    IonList,
    IonItem,
    AuthMenuItemComponent,
    SpaceExtensionLinksComponent,
    SpaceSelectorComponent,
  ],
  providers: [
    { provide: ClassName, useValue: 'WorkSpaceMenuComponent' },
    SpaceComponentBaseParams,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class WorkSpaceMenuComponent extends SpaceBaseComponent {
  private readonly menuCtrl = inject(MenuController);
  private readonly router = inject(Router);

  protected readonly $items: readonly SpaceExtensionNavItem[] =
    sortNavItemsByTitle(inject(SPACE_EXTENSION_NAV_ITEMS, { optional: true }));

  protected readonly $disabled = computed(
    () => !this.$spaceID() || this.$spaceNotFound(),
  );

  protected readonly $currentPage = toSignal(
    this.router.events.pipe(
      filter((event) => event instanceof NavigationEnd),
      map((event) => spacePageOfUrl(event.urlAfterRedirects)),
    ),
    { initialValue: spacePageOfUrl(this.router.url) },
  );

  protected closeMenu(): void {
    this.menuCtrl.close().catch(this.errorLogger.logError);
  }
}

/** The items in the order the menu shows them: by displayed title, A to Z. */
export function sortNavItemsByTitle(
  items: readonly SpaceExtensionNavItem[] | null | undefined,
): readonly SpaceExtensionNavItem[] {
  return [...(items ?? [])].sort((a, b) =>
    a.title.localeCompare(b.title, 'en', { sensitivity: 'base' }),
  );
}
