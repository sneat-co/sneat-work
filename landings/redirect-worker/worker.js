// app.sneat.work -> https://sneat.work, permanently, for every path.
//
// Sneat Work is root-mounted on sneat.work (backstage ADR 0001; the founder's
// 2026-12-10 decision, being recorded as backstage ADR 0039). app.sneat.work served
// the app until then, so old bookmarks, invitation links and deep links
// (/space/team/x, /my, /login...) must land on the same path at the apex,
// query string included. The fragment never reaches the server; browsers carry
// it across a redirect themselves.
//
// This is a separate Worker (not code in the sneat-work deployment) so that
// sneat.work stays assets-only and is never billed per request. Only
// app.sneat.work requests invoke this script.

export const TARGET_ORIGIN = 'https://sneat.work';

export default {
  fetch(request) {
    const { pathname, search } = new URL(request.url);
    return Response.redirect(`${TARGET_ORIGIN}${pathname}${search}`, 301);
  },
};
