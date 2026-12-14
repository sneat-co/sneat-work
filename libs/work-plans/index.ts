// Display terms shared with the public pricing page while the generated
// Paymentus pricing contract is pending (sneat-co/backstage#898). Never use
// these values to charge a customer or infer an entitlement.
// The first Free members in join order can work in their active space.
// Pro members and reading a parent space never count towards this cap.
export const FREE_TEAM_CAP = 9;
export const PRO_MONTHLY = 11;
export const PRO_YEARLY = 99;
export const PRO_YEARLY_SAVING_PERCENT = Math.round(
  (1 - PRO_YEARLY / (PRO_MONTHLY * 12)) * 100,
);

export const CURRENCY = 'EUR';
export const CURRENCY_SYMBOL = '€';
export const eur = (amount: number): string =>
  `${CURRENCY_SYMBOL}${Number.isInteger(amount) ? amount : amount.toFixed(2)}`;
