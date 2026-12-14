// Display terms shared with the public pricing page while the generated
// Paymentus pricing contract is pending (sneat-co/backstage#898). Never use
// these values to charge a customer or infer an entitlement.
// Planned limit on Free participation, in join order, in the active space.
// Pro members and reading a parent space never count towards this cap.
export const FREE_TEAM_CAP = 9;
export const FREE_ROLLOUT =
  'The planned Free limits are not in effect. They will start only when Personal Pro is available.';
export const FREE_TEAM_SUMMARY = `Under the planned rules, the first ${FREE_TEAM_CAP} Free members to join will be able to post standups, take part in retros and edit lists and tasks in one team.`;
export const LATER_MEMBERS = `If you're number ${FREE_TEAM_CAP + 1} or later, you'll still be able to join and read. You'll need Pro to post or edit until a Free place opens up.`;

export const PRO_MONTHLY = 11;
export const PRO_YEARLY = 99;
export const PRO_YEARLY_SAVING_PERCENT = Math.round(
  (1 - PRO_YEARLY / (PRO_MONTHLY * 12)) * 100,
);

export const CURRENCY = 'EUR';
export const CURRENCY_SYMBOL = '€';
export const eur = (amount: number): string =>
  `${CURRENCY_SYMBOL}${Number.isInteger(amount) ? amount : amount.toFixed(2)}`;
