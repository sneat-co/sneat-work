import { Component } from '@angular/core';
import { RouterLink } from '@angular/router';
import { IonBackButton } from '@ionic/angular/ion-back-button';
import { IonButton } from '@ionic/angular/ion-button';
import { IonButtons } from '@ionic/angular/ion-buttons';
import { IonCard } from '@ionic/angular/ion-card';
import { IonCardContent } from '@ionic/angular/ion-card-content';
import { IonContent } from '@ionic/angular/ion-content';
import { IonHeader } from '@ionic/angular/ion-header';
import { IonItemDivider } from '@ionic/angular/ion-item-divider';
import { IonLabel } from '@ionic/angular/ion-label';
import { IonRouterLink } from '@ionic/angular/ion-router-link';
import { IonTitle } from '@ionic/angular/ion-title';
import { IonToolbar } from '@ionic/angular/ion-toolbar';
import {
  eur,
  FREE_ROLLOUT,
  FREE_TEAM_SUMMARY,
  LATER_MEMBERS,
  PRO_MONTHLY,
  PRO_YEARLY,
  PRO_YEARLY_SAVING_PERCENT,
} from '@sneat/work-plans';

// Plan comparison only. Until Paymentus can start and manage swork_pro on
// the payer's Personal Space, neither membership nor a return URL tells us
// which plan the user holds.
@Component({
  selector: 'work-personal-plan-page',
  imports: [
    RouterLink,
    IonRouterLink,
    IonBackButton,
    IonButton,
    IonButtons,
    IonCard,
    IonCardContent,
    IonContent,
    IonHeader,
    IonItemDivider,
    IonLabel,
    IonTitle,
    IonToolbar,
  ],
  template: `
    <ion-header>
      <ion-toolbar color="light">
        <ion-buttons slot="start">
          <ion-back-button defaultHref="/main" />
        </ion-buttons>
        <ion-title>Plans &amp; billing</ion-title>
      </ion-toolbar>
    </ion-header>
    <ion-content>
      <ion-card>
        <ion-item-divider color="light">
          <ion-label><h2>Free</h2></ion-label>
        </ion-item-divider>
        <ion-card-content>
          <p>
            <strong>{{ rollout }}</strong>
          </p>
          <p>{{ teamSummary }}</p>
          <p>{{ laterMembers }}</p>
          <p>
            You will also be able to read company and department spaces above
            your team and set up other spaces on your own for free.
          </p>
          <ion-button routerLink="/main" routerDirection="root" fill="outline">
            Open my spaces
          </ion-button>
        </ion-card-content>
      </ion-card>

      <ion-card>
        <ion-item-divider color="light">
          <ion-label><h2>Personal Pro</h2></ion-label>
        </ion-item-divider>
        <ion-card-content>
          <p>
            <strong>{{ monthly }} a month or {{ yearly }} a year</strong>
            (save {{ saving }}%). Prices include VAT.
          </p>
          <p>
            You'll pay for one subscription across all your teams and
            organisations. Pro members won't count towards the Free limit.
          </p>
          <p>
            <strong>Upgrades and billing changes are not available yet.</strong>
          </p>
          <a
            href="mailto:support@sneat.co?subject=Sneat%20Work%20Personal%20Pro"
          >
            Contact support about Personal Pro
          </a>
        </ion-card-content>
      </ion-card>
    </ion-content>
  `,
  styles: `
    ion-content::part(scroll) {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 21rem), 1fr));
      grid-auto-rows: max-content;
      max-width: 68rem;
      margin-inline: auto;
      align-content: start;
    }
    ion-card-content {
      color: var(--ion-text-color, var(--ion-color-dark));
      display: grid;
      gap: 0.75rem;
    }
    ion-button {
      justify-self: start;
    }
  `,
})
export class PersonalPlanPageComponent {
  protected readonly rollout = FREE_ROLLOUT;
  protected readonly teamSummary = FREE_TEAM_SUMMARY;
  protected readonly laterMembers = LATER_MEMBERS;
  protected readonly monthly = eur(PRO_MONTHLY);
  protected readonly yearly = eur(PRO_YEARLY);
  protected readonly saving = PRO_YEARLY_SAVING_PERCENT;
}
