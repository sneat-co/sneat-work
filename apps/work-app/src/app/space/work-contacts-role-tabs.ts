import {
  ContactsRoleTabs,
  workContactsRoleTabs,
} from '@sneat/extension-contactus-ui';

// Work's Contacts tabs: All, Clients, Suppliers for company spaces; team spaces
// show none. The package's work set also has an Employees tab, but it counts
// role `employee` while Work members have role `member`, so it always showed
// 0. Derived (not copied) so the other tabs follow the package.
export const workSpaceContactsRoleTabs: ContactsRoleTabs = {
  company: workContactsRoleTabs.company?.filter((t) => t.id !== 'employee'),
};
